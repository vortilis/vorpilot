/**
 * useHealthNodes.ts — Node and pod health via ClusterCacheStore.
 *
 * Subscribes to WatchResources(nodes, pods) using standard cache pipeline:
 *   watchResources → handleGenericCellsEvent → ClusterCacheStore slots
 *
 * Pattern: contextStore.ts namespace subscription (same architecture).
 * Reconnection: 1s delay, cancelBulkSync on stream end.
 * All event types (BULK_SYNC, METRICS_UPDATE, HEARTBEAT, etc.) handled by
 * handleGenericCellsEvent — no manual event dispatch needed.
 *
 * Outputs:
 *   nodeSummary:      { ready, total }
 *   podSummary:       { running, pending, failed, crashLooping, pendingPods, podsCapacity }
 *   nodeNames:        string[] — passed to useHealthStats for polling
 *   nodeCapacityMap:  Map<nodeName, { cpuNanoCores, memoryBytes }> — for CPU/RAM %
 *   connectionHealth: 'live' | 'reconnecting' | 'error' | null — from cache slot state (null = not yet connected)
 *   deniedKinds:      string[] — 'Nodes' / 'Pods' the user may not read (RBAC); not reconnected
 */
import { computed, ref, onUnmounted, type Ref, type ComputedRef } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useClusterCacheStore } from '@/stores/clusterCache'
import { hasTerminalError } from '@/stores/clusterCache-types'
import { handleGenericCellsEvent } from '@/config/resourceEventHandlers'
import { slotAccessDenied } from '@/composables/useResourceAccessState'
import { countPodsByPhase } from '../lib/healthAggregation'
import type { RawPodData, NodeSummary, PodSummary } from '../lib/healthTypes'
import { parseCpuValue, parseMemValue } from '@/lib/k8sResourceParsers'
import type { ResourceRow, ResourceEvent } from '@/services/adapters/types'

const NODES_SLOT_KEY = 'core/v1/nodes/cluster'
const PODS_SLOT_KEY = 'core/v1/pods/ns:*'
const RECONNECT_DELAY_MS = 1_000

export function useHealthNodes(clusterId: Ref<string> | ComputedRef<string>) {
  const client = useScoutClient()
  const cache = useClusterCacheStore()

  let nodesUnsub: (() => void) | null = null
  let podsUnsub: (() => void) | null = null
  // Slots this dashboard holds and the handles registered there. Kept
  // through a pause (gate closed: the dimmed dashboard keeps its data; restart
  // on the same cluster), handed back on release (unmount, cluster change).
  let held: { clusterId: string; slots: Array<[string, () => void]> } | null = null
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null
  let subscriptionGen = 0

  // — Derived state from cache slots —

  const nodeSummary = computed<NodeSummary>(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, NODES_SLOT_KEY)
    if (!slot?.data) return { ready: 0, total: 0 }
    const rows = slot.data as ResourceRow[]
    // Dynamic column lookup via tableDefinition (matches resourceEventHandlers.ts pattern).
    // Avoids hardcoded index — safe if Scout backend changes column order.
    const statusIdx = slot.tableDefinition?.columns.findIndex(c => c.name === 'STATUS') ?? -1
    let ready = 0
    for (const row of rows) {
      if (statusIdx >= 0 && row.cells?.[statusIdx] === 'Ready') ready++
    }
    return { ready, total: rows.length }
  })

  // Cluster pod ceiling — Σ Node.Status.Capacity["pods"] (Scout emits pods_capacity per node in
  // the same metrics map as cpu_allocatable). Node-object-sourced, so independent of metrics-server;
  // 0 when nodes haven't reported yet.
  const podsCapacity = computed<number>(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, NODES_SLOT_KEY)
    if (!slot?.data) return 0
    let total = 0
    for (const row of slot.data as ResourceRow[]) {
      const cap = row.structuredData?.metrics?.pods_capacity
      if (typeof cap === 'number') total += cap
    }
    return total
  })

  const podSummary = computed<PodSummary>(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, PODS_SLOT_KEY)
    if (!slot?.data) return { running: 0, pending: 0, failed: 0, crashLooping: [], pendingPods: [], podsCapacity: podsCapacity.value }
    const rawPods: RawPodData[] = (slot.data as ResourceRow[]).map(row => ({
      name: row.name,
      namespace: row.namespace ?? '',
      phase: row.structuredData?.status?.phase ?? 'Unknown',
      containerStatuses: (row.structuredData?.status?.containerStatuses ?? []).map(c => ({
        name: c.name,
        state: c.state,
        restartCount: c.restartCount,
      })),
    }))
    return { ...countPodsByPhase(rawPods), podsCapacity: podsCapacity.value }
  })

  // Stabilized nodeNames — only emits new array reference when actual names change.
  // Without stabilization, every cacheVersion bump (HEARTBEAT, METRICS_UPDATE)
  // creates a new array reference via .map(), triggering watch(nodeNames) in
  // useHealthStats and restarting the polling cycle from scratch.
  const _stableNodeNames = ref<string[]>([])
  const _nodeNamesKey = ref('')
  const nodeNames = computed<string[]>(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, NODES_SLOT_KEY)
    if (!slot?.data) {
      if (_nodeNamesKey.value !== '') {
        _nodeNamesKey.value = ''
        _stableNodeNames.value = []
      }
      return _stableNodeNames.value
    }
    const names = (slot.data as ResourceRow[]).map(r => r.name)
    const key = names.join('\0')
    if (key !== _nodeNamesKey.value) {
      _nodeNamesKey.value = key
      _stableNodeNames.value = names
    }
    return _stableNodeNames.value
  })

  const nodeCapacityMap = computed(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, NODES_SLOT_KEY)
    if (!slot?.data) return new Map<string, { cpuNanoCores: number; memoryBytes: number }>()
    const result = new Map<string, { cpuNanoCores: number; memoryBytes: number }>()
    for (const row of slot.data as ResourceRow[]) {
      // Metrics from NodeMetricsEnricher (synthetic MODIFIED, debounce 500ms)
      const cpuStr = row.structuredData?.metrics?.cpu_allocatable
      const memStr = row.structuredData?.metrics?.memory_allocatable
      if (cpuStr !== undefined && memStr !== undefined) {
        const cpuMillis = parseCpuValue(String(cpuStr))
        const memBytes = parseMemValue(String(memStr))
        if (cpuMillis !== null && memBytes !== null) {
          // parseCpuValue returns millicores, convert to nanoCores (* 1_000_000)
          result.set(row.name, {
            cpuNanoCores: cpuMillis * 1_000_000,
            memoryBytes: memBytes,
          })
        }
      }
    }
    return result
  })

  const nodeRequestsMap = computed(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, NODES_SLOT_KEY)
    if (!slot?.data) return new Map<string, { cpuNanoCores: number; memoryBytes: number }>()
    const result = new Map<string, { cpuNanoCores: number; memoryBytes: number }>()
    for (const row of slot.data as ResourceRow[]) {
      const cpuStr = row.structuredData?.metrics?.cpu_requests
      const memStr = row.structuredData?.metrics?.memory_requests
      if (cpuStr !== undefined && memStr !== undefined) {
        const cpuMillis = parseCpuValue(String(cpuStr))
        const memBytes = parseMemValue(String(memStr))
        if (cpuMillis !== null && memBytes !== null) {
          result.set(row.name, {
            cpuNanoCores: cpuMillis * 1_000_000,
            memoryBytes: memBytes,
          })
        }
      }
    }
    return result
  })

  // Kinds the user may not read here (RBAC refusal). A refusal is not
  // a connection problem: those slots are left out of connectionHealth.
  const deniedKinds = computed<string[]>(() => {
    cache.cacheVersion
    const denied: string[] = []
    if (slotAccessDenied(cache.getSlotIfExists(clusterId.value, NODES_SLOT_KEY))) denied.push('Nodes')
    if (slotAccessDenied(cache.getSlotIfExists(clusterId.value, PODS_SLOT_KEY))) denied.push('Pods')
    return denied
  })

  // ConnectionHealth includes null for initial state (slots not yet created / no subscription).
  // null = not yet connected, 'live' = streams active, 'reconnecting' = stream lost, 'error' = fatal.
  const connectionHealth = computed<'live' | 'reconnecting' | 'error' | null>(() => {
    cache.cacheVersion
    const nodesSlot = cache.getSlotIfExists(clusterId.value, NODES_SLOT_KEY)
    const podsSlot = cache.getSlotIfExists(clusterId.value, PODS_SLOT_KEY)
    const nh = slotAccessDenied(nodesSlot) ? null : nodesSlot?.connectionHealth ?? null
    const ph = slotAccessDenied(podsSlot) ? null : podsSlot?.connectionHealth ?? null
    // Both null = not yet connected
    if (nh === null && ph === null) return null
    // Worst of both slots
    if (nh === 'error' || ph === 'error') return 'error'
    if (nh === 'reconnecting' || ph === 'reconnecting') return 'reconnecting'
    // At least one slot has non-null health and no error/reconnecting
    return 'live'
  })

  // — Subscription management (contextStore pattern) —

  // capturedId: use the clusterId captured at subscription time, not the ref.
  // Matches contextStore.ts pattern — prevents cancelBulkSync on wrong cluster
  // if server-side stream end coincides with cluster switch.
  function handleStreamEnd(capturedId: string, slotKey: string, _reason: 'error' | 'closed') {
    // Cancel in-progress bulk sync — BULK_SYNC_END won't arrive
    cache.cancelBulkSync(capturedId, slotKey)
    // A non-retryable refusal (RBAC) stays until Refresh — reconnecting would
    // only be refused again (contextStore pattern)
    if (hasTerminalError(cache.getSlotIfExists(capturedId, slotKey))) return
    scheduleReconnect(capturedId)
  }

  function scheduleReconnect(capturedId: string) {
    if (reconnectTimer) return // already scheduled
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null
      // Only reconnect if still on the same cluster (contextStore pattern)
      if (clusterId.value === capturedId) start()
    }, RECONNECT_DELAY_MS)
  }

  function start() {
    const id = clusterId.value
    if (!id) return
    // Same cluster: a pause — the new handles replace the held ones below
    stop(held?.clusterId !== id)

    const gen = ++subscriptionGen

    // Nodes subscription
    cache.getResourceSlot(id, NODES_SLOT_KEY)
    nodesUnsub = client.watchResources(
      { clusterId: id, resourceType: 'nodes', namespace: '', includeTableCells: true, includeObject: false },
      (event: ResourceEvent) => {
        if (gen !== subscriptionGen) return
        handleGenericCellsEvent(id, NODES_SLOT_KEY, event)
      },
      (reason) => handleStreamEnd(id, NODES_SLOT_KEY, reason)
    )
    cache.setSlotSubscription(id, NODES_SLOT_KEY, nodesUnsub)

    // Pods subscription
    cache.getResourceSlot(id, PODS_SLOT_KEY)
    podsUnsub = client.watchResources(
      { clusterId: id, resourceType: 'pods', namespace: '', includeTableCells: true, includeObject: false },
      (event: ResourceEvent) => {
        if (gen !== subscriptionGen) return
        handleGenericCellsEvent(id, PODS_SLOT_KEY, event)
      },
      (reason) => handleStreamEnd(id, PODS_SLOT_KEY, reason)
    )
    cache.setSlotSubscription(id, PODS_SLOT_KEY, podsUnsub)
    held = { clusterId: id, slots: [[NODES_SLOT_KEY, nodesUnsub], [PODS_SLOT_KEY, podsUnsub]] }
  }

  /**
   * Close the streams. `release` (default — unmount, cluster change) also
   * hands the slots back to the cache; they are the nodes / pods list
   * slots too, and one left 'active' with a dead handle is never evicted. A
   * pause (release=false: gate closed, restart) keeps them and their data.
   */
  function stop(release = true) {
    subscriptionGen++ // invalidate stale callbacks
    if (reconnectTimer) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }
    nodesUnsub?.()
    podsUnsub?.()
    nodesUnsub = null
    podsUnsub = null
    if (release && held) {
      for (const [key, handle] of held.slots) cache.releaseSlotSubscription(held.clusterId, key, handle)
      held = null
    }
  }

  /**
   * Gate closed and nothing started: hold the slots that already have data
   * with placeholder handles, so the cached data stays while the dimmed
   * dashboard shows it — e.g. a pods slot the list just
   * released. start() replaces the placeholders; stop() releases them.
   */
  function hold() {
    const id = clusterId.value
    if (!id || held?.clusterId === id) return
    stop() // slots still held on another cluster go back
    const slots: Array<[string, () => void]> = []
    for (const key of [NODES_SLOT_KEY, PODS_SLOT_KEY]) {
      if (!cache.getSlotIfExists(id, key)) continue
      const placeholder = () => {}
      cache.setSlotSubscription(id, key, placeholder)
      slots.push([key, placeholder])
    }
    if (slots.length) held = { clusterId: id, slots }
  }

  onUnmounted(() => stop())

  return {
    nodeSummary,
    podSummary,
    nodeNames,
    nodeCapacityMap,
    nodeRequestsMap,
    connectionHealth,
    deniedKinds,
    start,
    stop,
    hold,
  }
}
