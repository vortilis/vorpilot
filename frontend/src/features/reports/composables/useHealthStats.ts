/**
 * useHealthStats.ts — Composable for Cluster Dashboard usage: the cluster's
 * metrics store first (GetClusterUsage), kubelet (GetNodeStats) for
 * the rest.
 *
 * Each cycle asks GetClusterUsage once; nodes the store fully covers become
 * synthetic results (lib/usageFromStore.ts) and the remaining nodes are polled
 * with GetNodeStats (concurrency limit MAX_CONCURRENT_STATS=6). The store's
 * PVCs replace those of the kubelet results. Without a usable store — or when
 * GetClusterUsage fails or is unknown to an older Scout — every node is
 * polled from kubelet as before.
 * Aggregates: CPU/RAM cluster totals, PVC usage (deduped), node disk usage.
 * Per-node cache retains last-known-good data for unreachable nodes (marked isStale).
 * Failed nodes are automatically retried with exponential backoff via retryQueue.
 * Lifecycle managed by orchestrator (useClusterDashboard). No KeepAlive.
 */
import { ref, watch, onUnmounted, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import {
  deduplicatePvcs, extractNodeDiskUsage, aggregateClusterResources,
  pollWithConcurrencyLimit, calculatePollInterval,
  summarizeNodeDisks,
} from '../lib/healthAggregation'
import {
  MAX_CONCURRENT_STATS,
  type PollingProgress, type PvcUsage, type NodeDiskUsage, type ResourceUsage,
  type DiskSummary,
} from '../lib/healthTypes'
import { createRetryQueue } from '../lib/retryQueue'
import { planFromUsage, type UsageSourceInfo } from '../lib/usageFromStore'
import { isPermissionDenied } from '../lib/kubeletAccess'
import type { ClusterUsageResponse, NodeStatsResponse } from '@/services/adapters/types'

export function useHealthStats(
  clusterId: Ref<string>,
  nodeNames: Ref<string[]>,
  nodeCapacityMap: Ref<Map<string, { cpuNanoCores: number; memoryBytes: number }>>,
  nodeRequestsMap: Ref<Map<string, { cpuNanoCores: number; memoryBytes: number }>>
) {
  const adapter = useScoutClient()

  const cpuTotal = ref<ResourceUsage>({ usage: 0, capacity: 0, requests: 0, usagePercent: 0 })
  const ramTotal = ref<ResourceUsage>({ usage: 0, capacity: 0, requests: 0, usagePercent: 0 })
  const pvcList = ref<PvcUsage[]>([])
  const diskList = ref<NodeDiskUsage[]>([])
  const diskSummary = ref<DiskSummary>({ total: 0, peakPercent: 0 })
  const pollingProgress = ref<PollingProgress>({
    state: 'idle',
    completed: 0,
    total: 0,
    failedNodes: [],
    lastUpdated: null,
  })

  // Where this cycle's numbers came from (store / mixed / kubelet / hidden), for the header.
  const usageSource = ref<UsageSourceInfo>({ kind: 'kubelet', kubeletNodeCount: 0 })

  // Per-node stats cache — retains last-known-good data for nodes that fail to respond.
  // Pruned when nodes disappear from nodeNames. NOT reactive — aggregation writes to reactive refs.
  // Holds kubelet results and the synthetic results of store-covered nodes alike.
  const nodeStatsCache = new Map<string, NodeStatsResponse>()
  // The store's PVCs as one entry (lib/usageFromStore.ts), or null: PVCs come from kubelet results.
  let pvcCarrier: NodeStatsResponse | null = null
  // False once GetNodeStats was refused (PermissionDenied: a viewer may list nodes without
  // reaching kubelet). Until polling restarts nothing is polled from kubelet and refusals are
  // not retried; the store's partial data is shown instead.
  let kubeletReachable = true
  // The last GetClusterUsage answer of this cycle, to re-plan at once after a refusal.
  let lastUsage: ClusterUsageResponse | null = null

  /**
   * Re-aggregate cluster data from full cache.
   * Called after every successful batch (main cycle or retry round).
   * Stale marking: disks — by failed node name; PVCs — by absence from non-failed cache entries.
   *
   * PVC freshness is determined from ALL cached entries that are NOT in the failed set,
   * not just from the successResults of the current batch. This ensures that during retry rounds,
   * PVCs from nodes that succeeded in the original main cycle are still considered fresh.
   */
  function reAggregate(failed: string[]) {
    const allCachedResults = Array.from(nodeStatsCache.values())
    const resources = aggregateClusterResources(allCachedResults, nodeCapacityMap.value, nodeRequestsMap.value)
    cpuTotal.value = resources.cpu
    ramTotal.value = resources.ram
    // Zero-noise: default minUsagePercent=STORAGE_WARN_THRESHOLD (70%).
    // Only PVCs/disks at ≥70% usage are shown — healthy storage is not displayed.
    pvcList.value = deduplicatePvcs(pvcCarrier ? [pvcCarrier] : allCachedResults)
    diskList.value = extractNodeDiskUsage(allCachedResults)
    diskSummary.value = summarizeNodeDisks(allCachedResults)   // peak PRE-filter; independent of the ≥70% list

    // Disk stale marking — by failed node name
    const failedSet = new Set(failed)
    for (const disk of diskList.value) {
      if (failedSet.has(disk.nodeName)) disk.isStale = true
    }
    // The store's PVCs are this cycle's: nothing to mark stale.
    if (pvcCarrier) return

    // PVC stale marking — build freshPvcKeys from ALL non-failed cached entries.
    // This correctly handles retry rounds: PVCs from nodes that succeeded in the
    // main cycle (but are not being retried) remain fresh.
    const freshPvcKeys = new Set<string>()
    for (const nodeStats of allCachedResults) {
      if (failedSet.has(nodeStats.nodeName)) continue
      for (const pod of nodeStats.pods) {
        for (const vol of pod.volumes) {
          if (vol.pvcName && vol.pvcNamespace) {
            freshPvcKeys.add(`${vol.pvcNamespace}/${vol.pvcName}`)
          }
        }
      }
    }
    for (const pvc of pvcList.value) {
      if (!freshPvcKeys.has(`${pvc.namespace}/${pvc.name}`)) pvc.isStale = true
    }
  }

  const retryQueue = createRetryQueue({
    pollFn: (nodeName, _signal) => adapter.getNodeStats!(clusterId.value, nodeName),
    onResults: (successResults, stillFailed) => {
      // Update cache with retry successes
      for (const stats of successResults) {
        nodeStatsCache.set(stats.nodeName, stats)
      }

      reAggregate(stillFailed)

      pollingProgress.value = {
        ...pollingProgress.value,
        state: stillFailed.length > 0 ? 'retrying' : 'done',
        failedNodes: stillFailed,
        retryingNodes: stillFailed.length > 0 ? stillFailed : undefined,
        lastUpdated: new Date(),
      }
    },
  })

  let pollTimer: ReturnType<typeof setTimeout> | null = null
  let currentAbortController: AbortController | null = null
  let isPollingInProgress = false
  let isPollingActive = false
  // SWR: the cluster this composable last blanked for. A restart against the SAME cluster keeps
  // the visible CPU/RAM/Storage until fresh data lands (see startPolling).
  let lastPolledClusterId: string | null = null

  /**
   * The cluster's usage from its metrics store, or null when it cannot help this cycle:
   * an adapter without it, an older Scout (Unimplemented), a refused or unreachable call.
   * The kubelet path then decides for itself, as it did before the store existed.
   */
  async function fetchClusterUsage(): Promise<ClusterUsageResponse | null> {
    if (!adapter.getClusterUsage) return null
    try {
      return await adapter.getClusterUsage(clusterId.value)
    } catch {
      return null
    }
  }

  function pruneCache(activeNodes: Set<string>) {
    for (const key of nodeStatsCache.keys()) {
      if (!activeNodes.has(key)) nodeStatsCache.delete(key)
    }
  }

  /** Puts a plan's store-covered nodes and PVC source in place. */
  function applyPlan(plan: ReturnType<typeof planFromUsage>) {
    usageSource.value = plan.source
    pvcCarrier = plan.pvcCarrier
    for (const stats of plan.covered) {
      nodeStatsCache.set(stats.nodeName, stats)
    }
  }

  async function runPollingCycle() {
    if (!isPollingActive) return
    const allNodes = nodeNames.value
    if (!adapter.getNodeStats && !adapter.getClusterUsage) return
    if (isPollingInProgress) return  // Safety net — shouldn't trigger with setTimeout chain

    const cycleStart = Date.now()
    isPollingInProgress = true

    // Create abort controller before try so signal is accessible in finally
    retryQueue.cancel()  // Full reset — abort pending retry, clear state
    currentAbortController?.abort()
    currentAbortController = new AbortController()
    const signal = currentAbortController.signal

    try {
      // 'polling' at once (the indicator shows the cycle started); the total is narrowed to
      // the kubelet nodes once the store answered.
      pollingProgress.value = {
        state: 'polling',
        completed: 0,
        total: allNodes.length,
        failedNodes: [],
        lastUpdated: pollingProgress.value.lastUpdated,
      }
      const usage = await fetchClusterUsage()
      if (signal.aborted) return
      lastUsage = usage
      const plan = planFromUsage(usage, allNodes, kubeletReachable)
      applyPlan(plan)
      // Without GetNodeStats nothing is read from kubelet; a caller who may not list nodes
      // (plan: hidden) reads none either.
      const nodes = adapter.getNodeStats ? plan.kubeletNodes : []
      if (nodes.length === 0) {
        pruneCache(new Set(allNodes))
        reAggregate([])
        pollingProgress.value = { state: 'done', completed: 0, total: 0, failedNodes: [], lastUpdated: new Date() }
        return
      }

      pollingProgress.value = {
        state: 'polling',
        completed: 0,
        total: nodes.length,
        failedNodes: [],
        lastUpdated: pollingProgress.value.lastUpdated,
      }

      // The batch stops dispatching at the first refusal: a caller who may not
      // reach kubelet sends at most MAX_CONCURRENT_STATS refused requests, not one per node.
      // Its own controller, so the cycle (and its results) is not discarded; the cycle's
      // abort still stops it.
      const batch = new AbortController()
      const stopBatch = () => batch.abort()
      signal.addEventListener('abort', stopBatch, { once: true })
      let refusedEarly = false
      const { results, failed, aborted } = await pollWithConcurrencyLimit<NodeStatsResponse>(
        nodes,
        // adapter.getNodeStats! called as method to preserve `this` binding.
        // Non-null assertion safe: guarded by `!adapter.getNodeStats` check above.
        // Note: signal is available but getNodeStats doesn't accept AbortSignal.
        // Abort only prevents new items from dispatching; in-flight gRPC calls complete normally.
        (nodeName, _sig) => adapter.getNodeStats!(clusterId.value, nodeName).catch((err: unknown) => {
          if (isPermissionDenied(err)) {
            refusedEarly = true
            batch.abort()
          }
          throw err
        }),
        {
          maxConcurrent: MAX_CONCURRENT_STATS,
          signal: batch.signal,
          // onProgress fires per-item (after each node completes)
          onProgress: (completed, total) => {
            if (!signal.aborted) {
              pollingProgress.value = { ...pollingProgress.value, completed, total }
            }
          },
        }
      )

      signal.removeEventListener('abort', stopBatch)
      // Aborted by stopPolling/cluster switch — discard stale results
      if (signal.aborted) return

      const successResults = results
        .filter((r): r is PromiseFulfilledResult<NodeStatsResponse> => r.status === 'fulfilled')
        .map(r => r.value)

      // A refusal is not retried: the caller may not reach kubelet, so stop
      // polling it and show what the store has for every node instead.
      const refused = new Set(nodes.filter((_, i) => results[i]?.status === 'rejected'
        && isPermissionDenied((results[i] as PromiseRejectedResult).reason)))
      if (refused.size > 0) {
        kubeletReachable = false
        failed.splice(0, failed.length, ...failed.filter(node => !refused.has(node)))
        applyPlan(planFromUsage(lastUsage, allNodes, false))
      }

      // On abort, nodes not yet polled have no result — treat them as failed for stale marking.
      // This ensures stale indicators appear during prolonged network outages (where each
      // cycle is aborted by the next interval before completing).
      // A batch stopped by a refusal is not an outage: its undispatched nodes are not failures.
      if (aborted && !refusedEarly) {
        const processedNodes = new Set([...successResults.map(r => r.nodeName), ...failed])
        for (const node of nodes) {
          if (!processedNodes.has(node)) failed.push(node)
        }
      }

      // Update cache with successful results
      for (const stats of successResults) {
        nodeStatsCache.set(stats.nodeName, stats)
      }

      // Prune cache: remove nodes no longer in nodeNames (store-covered ones stay)
      pruneCache(new Set(allNodes))

      reAggregate(failed)

      // Set 'retrying' directly when failed > 0, no transient 'error' state.
      if (failed.length > 0) {
        pollingProgress.value = {
          state: 'retrying',
          completed: nodes.length,
          total: nodes.length,
          failedNodes: failed,
          retryingNodes: failed,
          lastUpdated: new Date(),
        }
        retryQueue.enqueue(failed)
      } else {
        pollingProgress.value = {
          state: 'done',
          completed: nodes.length,
          total: nodes.length,
          failedNodes: [],
          lastUpdated: new Date(),
        }
      }
    } finally {
      isPollingInProgress = false
      // Don't schedule next cycle if aborted (stopPolling/cluster switch)
      if (!signal.aborted) {
        scheduleNextCycle(Date.now() - cycleStart)
      }
    }
  }

  function scheduleNextCycle(cycleDurationMs: number) {
    if (!isPollingActive) return
    const interval = calculatePollInterval(cycleDurationMs)
    pollTimer = setTimeout(runPollingCycle, interval)
  }

  /**
   * Non-destructive immediate re-poll. On a green ClusterUpdate
   * after sign-in-expiry resume, the orchestrator calls this to discard the
   * active per-node GetNodeStats backoff and re-poll at once, WITHOUT blanking
   * the visible CPU/RAM (contrast startPolling, which zeroes the cache).
   *
   * Backoff reset is delegated to runPollingCycle's existing retryQueue.cancel()
   * (line 126); overlap is prevented by its isPollingInProgress guard (line 120).
   * No-op while polling is inactive.
   */
  function kick() {
    if (!isPollingActive) return
    if (pollTimer !== null) {
      clearTimeout(pollTimer)
      pollTimer = null
    }
    runPollingCycle()
  }

  function startPolling() {
    stopPolling()
    // A restart (refresh, node change, cluster switch) checks kubelet access again, once.
    kubeletReachable = true
    // SWR — blank ONLY on an actual cluster change, so cluster A's numbers never bleed into
    // cluster B. A same-cluster re-subscribe (subscription-gate flap, node add/remove, manual
    // refresh) keeps the last-known-good CPU/RAM/Storage visible until the next reAggregate
    // replaces it — no flicker on every restart. Mirrors clusterCache's shadow-buffer and the
    // non-destructive kick(). nodeStatsCache is retained too; runPollingCycle prunes any
    // nodes that actually left.
    if (clusterId.value !== lastPolledClusterId) {
      nodeStatsCache.clear()
      pvcCarrier = null
      usageSource.value = { kind: 'kubelet', kubeletNodeCount: 0 }
      cpuTotal.value = { usage: 0, capacity: 0, requests: 0, usagePercent: 0 }
      ramTotal.value = { usage: 0, capacity: 0, requests: 0, usagePercent: 0 }
      pvcList.value = []
      diskList.value = []
      diskSummary.value = { total: 0, peakPercent: 0 }
      pollingProgress.value = { state: 'idle', completed: 0, total: 0, failedNodes: [], lastUpdated: null }
      lastPolledClusterId = clusterId.value
    }
    isPollingActive = true
    runPollingCycle()
  }

  function stopPolling() {
    isPollingActive = false
    isPollingInProgress = false  // Force-reset: aborted cycle shouldn't block new start
    if (pollTimer !== null) {
      clearTimeout(pollTimer)
      pollTimer = null
    }
    currentAbortController?.abort()
    currentAbortController = null
    retryQueue.dispose()
  }

  // Restart polling when nodeNames change (node added/removed).
  // Prune cache: remove nodes that left the cluster.
  watch(nodeNames, (newNodes) => {
    const nodeSet = new Set(newNodes)
    for (const key of nodeStatsCache.keys()) {
      if (!nodeSet.has(key)) nodeStatsCache.delete(key)
    }
    if (isPollingActive) startPolling()
  })

  // Recompute CPU/RAM when node capacity/requests land (independent of the poll cycle).
  // On a fresh cluster the first GetNodeStats poll (usage) completes BEFORE the nodes-watch
  // metrics enricher delivers cpu/memory allocatable (synthetic MODIFIED, ~500ms debounce), so
  // that cycle's reAggregate sees capacity=0 → the CPU/RAM gauges render "no metrics" and stay
  // that way until the next poll (60s+) or a remount. This watch closes the reactivity gap:
  // when the capacity/requests maps change we re-derive CPU/RAM from the CACHED usage — no new
  // network poll. It also keeps them correct if node capacity shifts (autoscaling) between polls.
  // capacity/requests-only: pvc/disk aggregates depend on nodeStatsCache alone, unaffected here.
  function sameUsage(a: ResourceUsage, b: ResourceUsage): boolean {
    return a.usage === b.usage && a.capacity === b.capacity
      && a.requests === b.requests && a.usagePercent === b.usagePercent
  }
  watch([nodeCapacityMap, nodeRequestsMap], () => {
    if (nodeStatsCache.size === 0) return   // no usage yet — leave the gauges in their current state
    const resources = aggregateClusterResources(
      Array.from(nodeStatsCache.values()), nodeCapacityMap.value, nodeRequestsMap.value,
    )
    // Guard redundant reassigns: the maps are rebuilt on every cacheVersion bump (heartbeats),
    // so only propagate an actual value change to avoid needless gauge re-renders.
    if (!sameUsage(cpuTotal.value, resources.cpu)) cpuTotal.value = resources.cpu
    if (!sameUsage(ramTotal.value, resources.ram)) ramTotal.value = resources.ram
  })

  // Safety cleanup — orchestrator is the primary lifecycle manager
  onUnmounted(stopPolling)

  return {
    cpuTotal,
    ramTotal,
    pvcList,
    diskList,
    diskSummary,
    pollingProgress,
    usageSource,     // where the numbers came from
    startPolling,
    stopPolling,
    kick,            // non-destructive immediate re-poll
  }
}
