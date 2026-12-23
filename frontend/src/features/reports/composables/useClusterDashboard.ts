/**
 * useClusterDashboard.ts — Orchestrator composable for the Overview tab of
 * Cluster Dashboard.
 *
 * Wires together useHealthNodes, useHealthStats, useHealthEvents, useHealthNetwork.
 * Sole lifecycle manager: start on mounted, stop on unmounted. No KeepAlive.
 * Passes nodeNames/nodeCapacityMap from useHealthNodes to useHealthStats (reactive).
 *
 * restartAll(): tears down all subscriptions/polling, clears private caches
 * (eventBuffer, nodeStatsCache), and re-subscribes. Shared clusterCache slots
 * are NOT cleared — parallel table views remain intact.
 */
import { ref, computed, watch, onMounted, onUnmounted, type Ref, type ComputedRef } from 'vue'
import { useHealthNodes } from './useHealthNodes'
import { useHealthStats } from './useHealthStats'
import { useHealthEvents } from './useHealthEvents'
import { useHealthNetwork } from './useHealthNetwork'
import { useClusterSubscriptionGate } from '@/composables/useClusterSubscriptionGate'
import { useClustersStore } from '@/stores/clustersStore'

export function useClusterDashboard(clusterId: Ref<string> | ComputedRef<string>) {
  const {
    nodeSummary, podSummary, nodeNames, nodeCapacityMap, nodeRequestsMap,
    connectionHealth: nodesConnectionHealth,
    deniedKinds: nodesDeniedKinds,
    start: startNodes, stop: stopNodes, hold: holdNodes,
  } = useHealthNodes(clusterId)

  const {
    cpuTotal, ramTotal, pvcList, diskList, diskSummary, pollingProgress, usageSource,
    startPolling, stopPolling, kick,
  } = useHealthStats(clusterId, nodeNames, nodeCapacityMap, nodeRequestsMap)

  // Event time filter — default 30 minutes. null = no limit.
  const eventSinceMinutes = ref<number | null>(30)
  // Hide stale events (firstTimestamp > 1 hour) — default: on.
  const hideStaleEvents = ref(true)

  const {
    eventGroups,
    start: startEvents, stop: stopEvents,
  } = useHealthEvents(clusterId, eventSinceMinutes, hideStaleEvents)

  const {
    networkIssues,
    serviceSummary,
    ingressIssues,
    networkPolicies,
    connectionHealth: networkConnectionHealth,
    deniedKinds: networkDeniedKinds,
    start: startNetwork, stop: stopNetwork, hold: holdNetwork,
  } = useHealthNetwork(clusterId)

  // The parts of the report the user may not read (RBAC refusal)
  const deniedKinds = computed(() => [...nodesDeniedKinds.value, ...networkDeniedKinds.value])

  // Gate every dashboard subscription (nodes/stats/events/network) on cluster readiness —
  // they all open streams against the cluster, so starting them on an UNVERIFIED (signing-in)
  // cluster hits scout FailedPrecondition. Allow-by-default gate. `unreachable` is the
  // authoritative control-plane-down signal folded into connectionHealth below.
  const { canSubscribe, unreachable, degraded, degradedSummary } = useClusterSubscriptionGate(clusterId)

  // Worst-of: authoritative cluster-status (unreachable) dominates the per-slot nodes+network
  // health, which can't see a silent VPN cut. Events composable has no connectionHealth.
  // A remote cluster in DEGRADED is amber above the per-slot states; nothing is stopped.
  const connectionHealth = computed<'live' | 'reconnecting' | 'error' | 'unreachable' | 'degraded' | null>(() => {
    if (unreachable.value) return 'unreachable'
    if (degraded.value) return 'degraded'
    const healths = [nodesConnectionHealth.value, networkConnectionHealth.value]
    if (healths.every(h => h === null)) return null
    if (healths.some(h => h === 'error')) return 'error'
    if (healths.some(h => h === 'reconnecting')) return 'reconnecting'
    return 'live'
  })

  function startAll() {
    startNodes()
    startPolling()
    startEvents()
    startNetwork()
  }

  /**
   * Stop every stream and poller. `release` (default — unmount, cluster
   * change) also hands the cache slots back; a pause (gate closed,
   * restart) keeps them, so the dimmed dashboard keeps showing its data.
   */
  function stopAll(release = true) {
    stopNodes(release)
    stopPolling()
    stopEvents()
    stopNetwork(release)
  }

  /**
   * Gate closed and nothing running: keep the cached slots the dimmed
   * dashboard shows — the slot-holding parts claim
   * whatever is cached without opening a stream.
   */
  function holdAll() {
    holdNodes()
    holdNetwork()
  }

  /** Tear down everything and restart. Safe for shared clusterCache slots. */
  function restartAll() {
    stopAll(false)
    startAll()
  }

  // Green-pulse trigger. On a green ClusterUpdate for THIS cluster,
  // discard the active node-stats backoff and re-poll at once — but only while the
  // dashboard is actually in the retry/backoff state ('retrying'). 'retrying' is the
  // observable "Retrying N nodes" condition (components/health/HealthTopBar.vue
  // progressText computed); steady-state HEALTHY heartbeats land here too but are
  // filtered to a no-op. Scoped to our own clusterId; clustersStore.probing is NOT
  // used (it is empty in the validator-race window). Orthogonal to the canSubscribe
  // gate watch below: on the CLEAN UNHEALTHY→HEALTHY path startAll() runs a fresh
  // cycle ('polling', not 'retrying'), so this kick is a no-op there — it covers only
  // the validator-race window the gate watch cannot see.
  const clustersStore = useClustersStore()
  const stopGreenPulse = clustersStore.subscribeGreenPulse((context) => {
    if (context !== clusterId.value) return
    if (pollingProgress.value.state === 'retrying') kick()
  })

  // Lifecycle — sole manager, no KeepAlive.
  // Note: child composables also have onUnmounted safety cleanup (idempotent).
  onMounted(() => { if (canSubscribe.value) startAll(); else holdAll() })
  onUnmounted(() => {
    stopAll()
    stopGreenPulse()   // never leak the green-pulse subscription
  })

  // Restart on cluster change AND on the subscribable-state transition: enter
  // (UNVERIFIED→HEALTHY after sign-in) starts the dashboard; leave (re-auth) tears it down.
  // A gate change on the same cluster only pauses: the slots and their
  // data stay with the dimmed dashboard ("data may be stale").
  watch([clusterId, canSubscribe], ([id, open], [oldId, oldOpen]) => {
    if (id === oldId && open === oldOpen) return
    stopAll(id !== oldId)
    if (id && open) startAll()
    else if (id) holdAll()
  })

  return {
    // Node/Pod
    nodeSummary,
    podSummary,
    // Connection status (worst-of-two: nodes + network streams).
    // null = not yet connected, 'live' = healthy, 'reconnecting' = stream lost, 'error' = fatal.
    connectionHealth,
    // "Degraded · <reason>" while a remote cluster is DEGRADED
    degradedSummary,
    // Kinds the user may not read; their panels stay empty
    deniedKinds,
    // Stats
    cpuTotal,
    ramTotal,
    pvcList,
    diskList,
    diskSummary,
    pollingProgress,
    usageSource,          // metrics store / kubelet
    // Events
    eventGroups,
    eventSinceMinutes,
    hideStaleEvents,
    // Network (v2: services + ingresses + network policies)
    networkIssues,
    serviceSummary,
    ingressIssues,
    networkPolicies,
    // Actions
    restartAll,
  }
}
