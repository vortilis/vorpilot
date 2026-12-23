/**
 * useNodeMetrics.ts — Live per-node enricher metrics for the detail view.
 *
 * Opens a scoped watchResources subscription for a SINGLE node
 * (fieldSelector metadata.name=X, includeTableCells:true, includeObject:false)
 * and exposes the enricher-computed metrics map from structuredData.metrics:
 * flat cpu_requests / memory_requests / cpu_limits / memory_limits / cpu_allocatable /
 * memory_allocatable (pre-summed by Scout, identical to what Cluster Dashboard uses), plus
 * the nested per-resource maps requests / limits / allocatable (all resource
 * types). This composable only owns the subscription + raw map; cell formatting lives in
 * nodeCapacityRows.ts (formatNodeAllocationCell / buildCapacityRows).
 *
 * Why a dedicated subscription (not the shared useResourceDetailLive): that one
 * runs includeObject:true WITHOUT cells and reads only event.object, so it never
 * carries structuredData.metrics. This composable mirrors the "section owns its
 * subscription" pattern (EmbeddedPodsSection/useEmbeddedPods) and the watch
 * lifecycle of useResourceDetailLive.
 *
 * Lifecycle invariants (leak / orphan / cross-node staleness safety):
 * - metrics reset to null on start()/stop() — a node A→B navigation must NOT show
 *   node A's numbers while node B's first (metrics-less) ADDED is in flight.
 * - the "don't clobber with an empty MODIFIED" rule applies ONLY within one
 *   generation (same node) — the cross-node reset above is what start() handles.
 * - resourceName filter is MANDATORY: BULK_SYNC delivers every node in the
 *   (cluster-scoped) subscription, not just the fieldSelector match.
 * - reconnect timer is cleared on stop(); non-retryable ERROR stops reconnecting.
 * - onClockSkew forces a resubscribe after App-Nap-class hibernation (the Wails
 *   reaper would have cancelled the backend goroutine), matching useDetailEvents.
 * - explicit stop() → adapter cleanup → StopWatchResources/abort; subId + heartbeat
 *   + reaper are handled by the transport layer, so no backend orphan remains.
 */
import { ref, watch, onUnmounted, toValue, type MaybeRefOrGetter, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useClusterSubscriptionGate } from './useClusterSubscriptionGate'
import { useSubscriptionLifecycle } from './useSubscriptionLifecycle'
import { isAccessDenied } from './useResourceAccessState'
import type { WatchResourcesRequest } from '@/services/adapters/types'

/**
 * Enricher metrics map — flat values are raw K8s quantity strings or numbers; the
 * nested keys (requests / limits / allocatable) are per-resource Record<string,string>.
 * Coerce flat values via String() before parsing; index nested maps by resource name.
 */
export type NodeMetricsMap = Record<string, string | number | unknown[] | Record<string, string>>

export interface UseNodeMetricsOptions {
  clusterId: MaybeRefOrGetter<string>
  nodeName: MaybeRefOrGetter<string>
}

export interface UseNodeMetricsReturn {
  /** Latest enricher metrics for the node, or null until the first enrichment arrives. */
  metrics: Ref<NodeMetricsMap | null>
  /**
   * The user may not list nodes (RBAC, PERMISSION_DENIED — e.g. a Desktop
   * user with permissions in only some namespaces): no requests / limits / usage.
   */
  accessDenied: Ref<boolean>
}

const RECONNECT_DELAY_MS = 2000

export function useNodeMetrics(options: UseNodeMetricsOptions): UseNodeMetricsReturn
export function useNodeMetrics(
  clusterId: MaybeRefOrGetter<string>,
  nodeName: MaybeRefOrGetter<string>,
): UseNodeMetricsReturn
export function useNodeMetrics(
  a: UseNodeMetricsOptions | MaybeRefOrGetter<string>,
  b?: MaybeRefOrGetter<string>,
): UseNodeMetricsReturn {
  // Support both call styles: useNodeMetrics({clusterId, nodeName}) and useNodeMetrics(clusterId, nodeName)
  const opts: UseNodeMetricsOptions =
    b !== undefined
      ? { clusterId: a as MaybeRefOrGetter<string>, nodeName: b }
      : (a as UseNodeMetricsOptions)

  const adapter = useScoutClient()
  const lifecycle = useSubscriptionLifecycle()
  // Gate the watch on cluster readiness (mid-session re-auth). Allow-by-default.
  const { canSubscribe } = useClusterSubscriptionGate(() => toValue(opts.clusterId))

  const metrics = ref<NodeMetricsMap | null>(null)
  const accessDenied = ref(false)

  let stopStream: (() => void) | null = null
  let stopSkewListener: (() => void) | null = null
  let subscriptionGen = 0
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null
  // Non-retryable ERROR (e.g. RBAC) — stop the 2s reconnect loop; leaves the last state.
  let fatal = false

  function clearReconnectTimer() {
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }
  }

  function start() {
    stopStream?.()
    stopStream = null
    clearReconnectTimer()

    // Reset metrics at every (re)start so a node A→B navigation never shows node A's
    // numbers under node B while B's first (metrics-less) ADDED is still in flight.
    metrics.value = null
    fatal = false
    accessDenied.value = false

    if (!canSubscribe.value) return

    const nodeName = toValue(opts.nodeName)
    if (!nodeName) return // no subscription with an empty name (route transition)

    // Attach the clock-skew listener lazily on first start (App Nap resubscribe).
    if (!stopSkewListener) {
      stopSkewListener = lifecycle.onClockSkew(() => start())
    }

    const gen = ++subscriptionGen

    const request: WatchResourcesRequest = {
      clusterId: toValue(opts.clusterId),
      namespace: '', // nodes are cluster-scoped
      resourceType: 'nodes',
      fieldSelector: `metadata.name=${nodeName}`,
      includeObject: false,
      includeTableCells: true,
    }

    stopStream = adapter.watchResources(
      request,
      (event) => {
        if (gen !== subscriptionGen) return

        // BULK_SYNC delivers every node in the cluster-scoped subscription — keep only ours.
        if (event.resourceName && event.resourceName !== nodeName) return

        if (event.eventType === 'DELETED') {
          metrics.value = null
          return
        }

        if (event.eventType === 'ERROR') {
          if (event.errorInfo?.isRetryable) return // transient — Scout recovers
          fatal = true // non-retryable (RBAC etc.) — stop reconnect churn, leave last state
          accessDenied.value = isAccessDenied(event.errorInfo)
          return
        }

        if (event.eventType !== 'ADDED' && event.eventType !== 'MODIFIED') return

        // Enricher pushes metrics via a synthetic MODIFIED ~500ms after the first ADDED.
        // Within one generation, don't clobber a known map with a metrics-less event.
        const m = event.structuredData?.metrics
        if (m) metrics.value = m
      },
      (reason) => {
        if (gen !== subscriptionGen) return
        stopStream = null
        if (fatal) return // non-retryable error — don't loop
        console.warn(`[useNodeMetrics] Stream ended: ${reason}, reconnecting...`)
        reconnectTimer = setTimeout(() => {
          reconnectTimer = null
          if (gen === subscriptionGen) start()
        }, RECONNECT_DELAY_MS)
      },
    )
  }

  function stop() {
    subscriptionGen++
    clearReconnectTimer()
    stopStream?.()
    stopStream = null
    metrics.value = null
    accessDenied.value = false
  }

  // Restart on navigation (cluster / node change) or subscribable-state transition.
  watch(
    [
      () => toValue(opts.clusterId),
      () => toValue(opts.nodeName),
      canSubscribe,
    ],
    () => start(),
    { immediate: true, flush: 'sync' },
  )

  onUnmounted(() => {
    stop()
    stopSkewListener?.()
    stopSkewListener = null
  })

  return { metrics, accessDenied }
}
