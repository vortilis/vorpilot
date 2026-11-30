/**
 * useResourceDetailLive.ts — Live resource data for detail view via watchResources.
 *
 * Replaces the one-shot getManifest() call in ResourceDetailPage.
 * Uses watchResources with fieldSelector (metadata.name=X) and includeObject=true
 * to deliver a live ParsedResource ref that updates on every MODIFIED event.
 * Also captures per-container metrics from METRICS_UPDATE (Pod only).
 *
 * Subscription isolation is transparent — WailsAdapter generates a per-subscription
 * channel (scout:resources:{uuid}), GrpcWebAdapter uses independent HTTP/2 streams.
 * Domain guards (name filter, retryable ERROR) are retained regardless of adapter.
 *
 * Generation counter prevents stale callbacks on rapid navigation.
 * Auto-reconnects on stream end with 2s delay (same pattern as useDetailEvents).
 * Lifecycle: watch on params (restarts on navigation), onUnmounted (final cleanup).
 *
 * NOTE: useResourceDetail.ts is NOT modified — other consumers (SetEnvDialog, etc.)
 * continue to use the unary getManifest path.
 */
import { ref, watch, onUnmounted, toValue, type MaybeRefOrGetter, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { useClusterSubscriptionGate } from './useClusterSubscriptionGate'
import type { WatchResourcesRequest } from '@/services/adapters/types'
import type { ParsedResource } from '@/composables/useResourceDetail'

// =============================================================================
// Types
// =============================================================================

export interface UseResourceDetailLiveOptions {
  clusterId: MaybeRefOrGetter<string>
  namespace: MaybeRefOrGetter<string | undefined>
  resourceType: MaybeRefOrGetter<string>
  // Named 'resourceName' (not 'name' as in useResourceDetail) to:
  // 1. Avoid ambiguity with Vue component name or route param name
  // 2. Match the naming in useDetailSubscriptions options (resourceName)
  // 3. Clearly distinguish this API from useResourceDetail's options
  resourceName: MaybeRefOrGetter<string>
  /** false keeps the stream closed (default true): the page cannot name the
   *  object it shows (e.g. a Secret or ConfigMap without its namespace). */
  enabled?: MaybeRefOrGetter<boolean>
}

// No 'idle' state — composable auto-starts via watch({ immediate: true }),
// so status begins as 'loading' immediately. Unlike useResourceDetail which
// has 'idle' before the first manual fetch() call.
export type ResourceDetailLiveStatus = 'loading' | 'success' | 'error'

export interface UseResourceDetailLiveReturn {
  resource: Ref<ParsedResource | null>
  /** Per-container usage metrics (populated for Pods on METRICS_UPDATE) */
  containerMetrics: Ref<Map<string, { cpu?: string; memory?: string }>>
  status: Ref<ResourceDetailLiveStatus>
  error: Ref<string | null>
  /** Force reconnect — stops + restarts stream (Refresh button) */
  reconnect: () => void
}

// =============================================================================
// Composable
// =============================================================================

export function useResourceDetailLive(options: UseResourceDetailLiveOptions): UseResourceDetailLiveReturn {
  const adapter = useScoutClient()
  const discovery = useDiscoveryStore()
  // Gate the live-detail watch on cluster readiness (mid-session re-auth while a
  // detail view is open would otherwise hit the 70s timer). Allow-by-default gate.
  const { canSubscribe } = useClusterSubscriptionGate(() => toValue(options.clusterId))

  const resource = ref<ParsedResource | null>(null)
  const containerMetrics = ref<Map<string, { cpu?: string; memory?: string }>>(new Map())
  const status = ref<ResourceDetailLiveStatus>('loading')
  const error = ref<string | null>(null)

  let stopStream: (() => void) | null = null
  let subscriptionGen = 0

  function start() {
    stopStream?.()
    stopStream = null

    // Don't open a watch against a not-ready (signing-in) cluster. The stream
    // above is already torn down; the canSubscribe watch re-runs start() on the HEALTHY transition.
    // Before the cluster gate: a page that cannot name its object drops what it
    // showed even while the cluster is not ready.
    if (toValue(options.enabled ?? true) === false) {
      stop()
      return
    }
    if (!canSubscribe.value) return

    // Clear metrics and error on restart. Keep resource.value as-is (stale data)
    // so GenericDetail stays mounted during reconnect — prevents cascade unmount
    // of embedded subscriptions (useEmbeddedPods, useEmbeddedEndpoints).
    // Fresh data from the new stream's ADDED event will replace stale data.
    // On in-place navigation (Pod A → Deployment B via route param change), the
    // watch() calls start() directly (not stop()), so stale Pod A data is briefly
    // visible until the new stream's ADDED event arrives. This is acceptable —
    // the alternative (nulling resource here) causes GenericDetail unmount cascade.
    // Full navigation (back to list → into different detail) unmounts the component,
    // triggering stop() which properly nulls resource.value.
    containerMetrics.value = new Map()
    error.value = null

    const resourceName = toValue(options.resourceName)
    if (!resourceName) {
      // Guard: don't subscribe with empty name (e.g., during route transition).
      status.value = 'loading'  // stays loading — will resolve when name appears
      return
    }

    const gen = ++subscriptionGen
    status.value = 'loading'

    const request: WatchResourcesRequest = {
      clusterId: toValue(options.clusterId),
      namespace: toValue(options.namespace) ?? '',
      resourceType: toValue(options.resourceType),
      fieldSelector: `metadata.name=${resourceName}`,
      // includeObject defaults to true in WatchResourcesRequest, but set explicitly
      // for readability — this composable depends on event.object being populated.
      includeObject: true,
    }

    stopStream = adapter.watchResources(
      request,
      (event) => {
        if (gen !== subscriptionGen) return

        if (event.eventType === 'SUBSCRIPTION_CLOSED') {
          return
        }

        if (event.eventType === 'DELETED') {
          resource.value = null
          // Keep status as 'success' — resource existed, now gone (not an error)
          return
        }

        // METRICS_UPDATE: update per-container metrics map only
        // Scout sends METRICS_UPDATE for ALL pods in namespace — filter by name
        if (event.eventType === 'METRICS_UPDATE') {
          if (event.resourceName !== resourceName) return
          if (!event.metrics?.containers?.length) return

          const newMap = new Map<string, { cpu?: string; memory?: string }>()
          for (const c of event.metrics.containers) {
            newMap.set(c.name, { cpu: c.cpu, memory: c.memory })
          }
          containerMetrics.value = newMap
          return
        }

        // ERROR events — only set error state for non-retryable errors.
        // Retryable errors (K8s watch expired, reconnecting) are transient — Scout recovers
        // automatically via RECONNECTED + BULK_SYNC. Setting status='error' for retryable
        // errors unmounts GenericDetail and kills all child subscriptions unnecessarily.
        if (event.eventType === 'ERROR') {
          if (event.errorInfo?.isRetryable) {
            console.warn(`[useResourceDetailLive] Retryable error (ignored): ${event.errorInfo.message}`)
            return
          }
          error.value = event.errorInfo?.message ?? 'Subscription error'
          status.value = 'error'
          return
        }

        if (event.eventType !== 'ADDED' && event.eventType !== 'MODIFIED') return
        if (!event.object) return  // Guard: no object payload

        // Filter by resource name — Scout BULK_SYNC sends all matching resources in namespace,
        // not just the one matching fieldSelector. Without this guard, ADDED/MODIFIED events
        // for other resources of the same type would overwrite resource.value.
        if (event.resourceName && event.resourceName !== resourceName) return

        // Parse object — event.object is Record<string, unknown> from proto Struct
        const obj = event.object as Record<string, unknown>
        if (!obj.metadata) return  // No metadata = malformed object, skip

        // Some informer implementations strip kind/apiVersion from watch events.
        // Fallback: resolve kind via DiscoveryStore (plural name → ApiResource.kind).
        // Discovery is guaranteed to be loaded by the time detail view opens.
        if (!obj.kind) {
          const apiRes = discovery.getResource(toValue(options.resourceType))
          obj.kind = apiRes?.kind ?? ''
          obj.apiVersion = obj.apiVersion ?? (apiRes ? `${apiRes.group ? apiRes.group + '/' : ''}${apiRes.version}` : 'v1')
        }

        resource.value = obj as unknown as ParsedResource
        status.value = 'success'
        error.value = null

        // Merge metrics if present on ADDED/MODIFIED (Scout can enrich immediately)
        if (event.metrics?.containers?.length) {
          const newMap = new Map<string, { cpu?: string; memory?: string }>()
          for (const c of event.metrics.containers) {
            newMap.set(c.name, { cpu: c.cpu, memory: c.memory })
          }
          containerMetrics.value = newMap
        }
      },
      (reason: 'error' | 'closed') => {
        if (gen !== subscriptionGen) return
        // Both 'error' (network failure) and 'closed' (server-side close) trigger reconnect.
        // Future improvement: for 'error' with 403/RBAC, reconnect is futile — could add
        // backoff or stop after N retries. Current behavior matches useDetailEvents pattern.
        console.warn(`[useResourceDetailLive] Stream ended: ${reason}, reconnecting...`)
        setTimeout(() => {
          if (gen === subscriptionGen) start()
        }, 2000)
      }
    )
  }

  function stop() {
    subscriptionGen++
    stopStream?.()
    stopStream = null
    resource.value = null
    containerMetrics.value = new Map()
    status.value = 'loading'
    error.value = null
  }

  // Restart subscription on navigation (clusterId / namespace / resourceType / resourceName change)
  watch(
    [
      () => toValue(options.clusterId),
      () => toValue(options.namespace),
      () => toValue(options.resourceType),
      () => toValue(options.resourceName),
      () => toValue(options.enabled ?? true),
      canSubscribe, // restart on the subscribable-state transition
    ],
    () => start(),
    { immediate: true, flush: 'sync' }  // flush: 'sync' matches useResourceDetail for instant reaction on navigation
  )

  onUnmounted(() => stop())

  /** Force reconnect — stops current stream, restarts subscription.
   *  Used by Refresh button for manual data reload (e.g., after kubectl change). */
  function reconnect() {
    start()
  }

  return { resource, containerMetrics, status, error, reconnect }
}
