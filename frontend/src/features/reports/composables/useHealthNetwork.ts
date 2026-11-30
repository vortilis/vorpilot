/**
 * useHealthNetwork.ts — Service, Ingress, and NetworkPolicy health via ClusterCacheStore.
 *
 * Three subscriptions (v2):
 *   services        → analyzeServiceEndpoints  → networkIssues
 *   ingresses       → analyzeIngressHealth     → ingressIssues
 *   networkpolicies → analyzeNetworkPolicies   → networkPolicies
 *
 * Pattern: identical to useHealthNodes.ts (parameterized handleStreamEnd, single gen).
 * Reconnection: 1s delay, cancelBulkSync on stream end.
 * connectionHealth: worst-of-three.
 *
 * Outputs:
 *   networkIssues:    ServiceNetworkIssue[]  — services with endpoint problems
 *   ingressIssues:    IngressHealthIssue[]   — ingresses with health problems
 *   networkPolicies:  NetworkPolicyInfo[]    — noteworthy network policies
 *   connectionHealth: 'live' | 'reconnecting' | 'error' | null
 *   deniedKinds:      string[] — kinds the user may not read (RBAC); not reconnected
 */
import { computed, onUnmounted, type Ref, type ComputedRef } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useClusterCacheStore } from '@/stores/clusterCache'
import { hasTerminalError } from '@/stores/clusterCache-types'
import { handleGenericCellsEvent } from '@/config/resourceEventHandlers'
import { slotAccessDenied } from '@/composables/useResourceAccessState'
import { analyzeServiceEndpoints, analyzeIngressHealth, analyzeNetworkPolicies, summarizeServiceHealth } from '../lib/healthAggregation'
import type { ServiceNetworkIssue, IngressHealthIssue, NetworkPolicyInfo, ServiceSummary } from '../lib/healthTypes'
import type { ResourceRow, ResourceEvent } from '@/services/adapters/types'

const SERVICES_SLOT_KEY = 'core/v1/services/ns:*'
const INGRESSES_SLOT_KEY = 'networking.k8s.io/v1/ingresses/ns:*'
const NETPOL_SLOT_KEY = 'networking.k8s.io/v1/networkpolicies/ns:*'
const RECONNECT_DELAY_MS = 1_000

export function useHealthNetwork(clusterId: Ref<string> | ComputedRef<string>) {
  const client = useScoutClient()
  const cache = useClusterCacheStore()

  let servicesUnsub: (() => void) | null = null
  let ingressesUnsub: (() => void) | null = null
  let netpolUnsub: (() => void) | null = null
  // Slots this dashboard holds and the handles registered there. Kept
  // through a pause (gate closed: the dimmed dashboard keeps its data; restart
  // on the same cluster), handed back on release (unmount, cluster change).
  let held: { clusterId: string; slots: Array<[string, () => void]> } | null = null
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null
  let subscriptionGen = 0

  // — Derived state from cache slots —

  const networkIssues = computed<ServiceNetworkIssue[]>(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, SERVICES_SLOT_KEY)
    if (!slot?.data) return []
    return analyzeServiceEndpoints(slot.data as ResourceRow[])
  })

  // serviceSummary reads the SAME services slot as networkIssues, so the header ring
  // and the issue badge derive from one source and can never diverge.
  const serviceSummary = computed<ServiceSummary>(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, SERVICES_SLOT_KEY)
    if (!slot?.data) return { monitoredTotal: 0, monitoredHealthy: 0, allTotal: 0 }
    return summarizeServiceHealth(slot.data as ResourceRow[])
  })

  const ingressIssues = computed<IngressHealthIssue[]>(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, INGRESSES_SLOT_KEY)
    if (!slot?.data) return []
    return analyzeIngressHealth(slot.data as ResourceRow[])
  })

  const networkPolicies = computed<NetworkPolicyInfo[]>(() => {
    cache.cacheVersion
    const slot = cache.getSlotIfExists(clusterId.value, NETPOL_SLOT_KEY)
    if (!slot?.data) return []
    return analyzeNetworkPolicies(slot.data as ResourceRow[])
  })

  const SLOTS: Array<[string, string]> = [
    [SERVICES_SLOT_KEY, 'Services'],
    [INGRESSES_SLOT_KEY, 'Ingresses'],
    [NETPOL_SLOT_KEY, 'Network policies'],
  ]

  // Kinds the user may not read here (RBAC refusal) — not a
  // connection problem, so left out of connectionHealth.
  const deniedKinds = computed<string[]>(() => {
    cache.cacheVersion
    return SLOTS.filter(([key]) => slotAccessDenied(cache.getSlotIfExists(clusterId.value, key))).map(([, kind]) => kind)
  })

  // Worst-of-three: services + ingresses + networkpolicies
  const connectionHealth = computed<'live' | 'reconnecting' | 'error' | null>(() => {
    cache.cacheVersion
    const healths = SLOTS.map(([key]) => {
      const slot = cache.getSlotIfExists(clusterId.value, key)
      return slotAccessDenied(slot) ? null : slot?.connectionHealth ?? null
    })
    if (healths.every(h => h === null)) return null
    if (healths.some(h => h === 'error')) return 'error'
    if (healths.some(h => h === 'reconnecting')) return 'reconnecting'
    return 'live'
  })

  // — Subscription management (useHealthNodes pattern — parameterized slotKey) —

  function handleStreamEnd(capturedId: string, slotKey: string, _reason: 'error' | 'closed') {
    cache.cancelBulkSync(capturedId, slotKey)
    // A non-retryable refusal (RBAC) stays until Refresh (useHealthNodes)
    if (hasTerminalError(cache.getSlotIfExists(capturedId, slotKey))) return
    scheduleReconnect(capturedId)
  }

  function scheduleReconnect(capturedId: string) {
    if (reconnectTimer) return
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null
      if (clusterId.value === capturedId) start()
    }, RECONNECT_DELAY_MS)
  }

  function start() {
    const id = clusterId.value
    if (!id) return
    // Same cluster: a pause — the new handles replace the held ones below
    stop(held?.clusterId !== id)

    const gen = ++subscriptionGen

    // Services
    cache.getResourceSlot(id, SERVICES_SLOT_KEY)
    servicesUnsub = client.watchResources(
      { clusterId: id, resourceType: 'services', namespace: '', includeTableCells: true, includeObject: false },
      (event: ResourceEvent) => {
        if (gen !== subscriptionGen) return
        handleGenericCellsEvent(id, SERVICES_SLOT_KEY, event)
      },
      (reason) => handleStreamEnd(id, SERVICES_SLOT_KEY, reason)
    )
    cache.setSlotSubscription(id, SERVICES_SLOT_KEY, servicesUnsub)

    // Ingresses
    cache.getResourceSlot(id, INGRESSES_SLOT_KEY)
    ingressesUnsub = client.watchResources(
      { clusterId: id, resourceType: 'ingresses', namespace: '', includeTableCells: true, includeObject: false },
      (event: ResourceEvent) => {
        if (gen !== subscriptionGen) return
        handleGenericCellsEvent(id, INGRESSES_SLOT_KEY, event)
      },
      (reason) => handleStreamEnd(id, INGRESSES_SLOT_KEY, reason)
    )
    cache.setSlotSubscription(id, INGRESSES_SLOT_KEY, ingressesUnsub)

    // NetworkPolicies
    cache.getResourceSlot(id, NETPOL_SLOT_KEY)
    netpolUnsub = client.watchResources(
      { clusterId: id, resourceType: 'networkpolicies', namespace: '', includeTableCells: true, includeObject: false },
      (event: ResourceEvent) => {
        if (gen !== subscriptionGen) return
        handleGenericCellsEvent(id, NETPOL_SLOT_KEY, event)
      },
      (reason) => handleStreamEnd(id, NETPOL_SLOT_KEY, reason)
    )
    cache.setSlotSubscription(id, NETPOL_SLOT_KEY, netpolUnsub)
    held = {
      clusterId: id,
      slots: [[SERVICES_SLOT_KEY, servicesUnsub], [INGRESSES_SLOT_KEY, ingressesUnsub], [NETPOL_SLOT_KEY, netpolUnsub]],
    }
  }

  /**
   * Close the streams. `release` (default — unmount, cluster change) also
   * hands the slots back to the cache; they are the list slots too, and
   * one left 'active' with a dead handle is never evicted. A pause
   * (release=false: gate closed, restart) keeps them and their data.
   */
  function stop(release = true) {
    subscriptionGen++
    if (reconnectTimer) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }
    servicesUnsub?.()
    ingressesUnsub?.()
    netpolUnsub?.()
    servicesUnsub = null
    ingressesUnsub = null
    netpolUnsub = null
    if (release && held) {
      for (const [key, handle] of held.slots) cache.releaseSlotSubscription(held.clusterId, key, handle)
      held = null
    }
  }

  /**
   * Gate closed and nothing started: hold the slots that already have data
   * with placeholder handles, so the cached data stays while the dimmed
   * dashboard shows it. start() replaces the
   * placeholders; stop() releases them.
   */
  function hold() {
    const id = clusterId.value
    if (!id || held?.clusterId === id) return
    stop() // slots still held on another cluster go back
    const slots: Array<[string, () => void]> = []
    for (const key of [SERVICES_SLOT_KEY, INGRESSES_SLOT_KEY, NETPOL_SLOT_KEY]) {
      if (!cache.getSlotIfExists(id, key)) continue
      const placeholder = () => {}
      cache.setSlotSubscription(id, key, placeholder)
      slots.push([key, placeholder])
    }
    if (slots.length) held = { clusterId: id, slots }
  }

  onUnmounted(() => stop())

  return {
    networkIssues,
    serviceSummary,
    ingressIssues,
    networkPolicies,
    connectionHealth,
    deniedKinds,
    start,
    stop,
    hold,
  }
}
