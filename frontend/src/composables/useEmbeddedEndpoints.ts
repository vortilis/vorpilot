/**
 * useEmbeddedEndpoints.ts — Live subscription to EndpointSlices for a Service.
 *
 * Watches endpointslices in the Service's namespace, filtered server-side by:
 *   labelSelector: 'kubernetes.io/service-name=<serviceName>'
 *
 * Returns raw K8s EndpointSlice objects in a reactive array.
 * Auto-reconnects on stream end with 2s delay (same pattern as useResourceDetailLive).
 * Does NOT use clusterCache — simpler than useEmbeddedPods (no table cells needed).
 *
 * Event handling:
 *   ADDED       — append to array (keyed by UID)
 *   MODIFIED    — replace in array by UID
 *   DELETED     — remove from array by UID
 *   BULK_SYNC_START — clear array (fresh sync incoming)
 *   BULK_SYNC_END   — no-op (array already populated by ADDED events)
 *   Other events    — ignored
 */
import { ref, computed, watch, onUnmounted, toValue, type MaybeRefOrGetter, type Ref, type ComputedRef } from 'vue'
import { useClusterSubscriptionGate } from './useClusterSubscriptionGate'
import { useScoutClient } from '@/services/scoutClient'

// =============================================================================
// Types
// =============================================================================

export interface UseEmbeddedEndpointsOptions {
  clusterId: MaybeRefOrGetter<string>
  namespace: MaybeRefOrGetter<string>
  serviceName: MaybeRefOrGetter<string>
}

export interface UseEmbeddedEndpointsReturn {
  /** Raw EndpointSlice objects from watch stream */
  endpointSlices: Ref<Record<string, unknown>[]>
  /** Whether the stream is currently active but no data received yet */
  isLoading: ComputedRef<boolean>
  /** Error message from stream failure, null when healthy */
  error: Ref<string | null>
}

// =============================================================================
// Helpers
// =============================================================================

/** Build label selector for EndpointSlices owned by a Service. */
export function buildEndpointSliceLabelSelector(serviceName: string): string {
  return `kubernetes.io/service-name=${serviceName}`
}

/** Extract UID from a raw K8s object for keyed array operations. */
function getObjectUid(obj: Record<string, unknown>): string | undefined {
  const metadata = obj.metadata as Record<string, unknown> | undefined
  return metadata?.uid as string | undefined
}

// =============================================================================
// Composable
// =============================================================================

export function useEmbeddedEndpoints(options: UseEmbeddedEndpointsOptions): UseEmbeddedEndpointsReturn {
  const adapter = useScoutClient()

  let stopStream: (() => void) | null = null
  let subscriptionGen = 0
  const endpointSlices = ref<Record<string, unknown>[]>([])
  const error = ref<string | null>(null)
  const isStreaming = ref(false)

  const clusterId = computed(() => toValue(options.clusterId))
  const namespace = computed(() => toValue(options.namespace))
  const serviceName = computed(() => toValue(options.serviceName))

  // Gate the endpointslices watch on cluster readiness (mid-session re-auth).
  const { canSubscribe } = useClusterSubscriptionGate(clusterId)

  function start() {
    stopStream?.()
    stopStream = null
    endpointSlices.value = []
    error.value = null

    const cid = clusterId.value
    const ns = namespace.value
    const svc = serviceName.value
    if (!cid || !ns || !svc) return
    // Don't open against a not-ready cluster; the canSubscribe watch re-runs start() on HEALTHY.
    if (!canSubscribe.value) return

    const gen = ++subscriptionGen
    isStreaming.value = true

    stopStream = adapter.watchResources(
      {
        clusterId: cid,
        namespace: ns,
        resourceType: 'endpointslices',
        labelSelector: buildEndpointSliceLabelSelector(svc),
        includeObject: true,
        includeTableCells: false,
      },
      (event) => {
        if (gen !== subscriptionGen) return
        const eventType = event.eventType
        const obj = event.object

        if (eventType === 'BULK_SYNC_START') {
          // Fresh sync — clear existing data, ADDED events will repopulate
          endpointSlices.value = []
          return
        }

        if (eventType === 'BULK_SYNC_END' || eventType === 'HEARTBEAT' ||
            eventType === 'TABLE_DEFINITION' || eventType === 'METRICS_UPDATE' ||
            eventType === 'RECONNECTED') {
          return
        }

        if (!obj) return
        const uid = getObjectUid(obj)
        if (!uid) return

        if (eventType === 'ADDED') {
          // Append if not already present (guard against duplicate ADDED after RECONNECTED)
          const idx = endpointSlices.value.findIndex(s => getObjectUid(s) === uid)
          if (idx === -1) {
            endpointSlices.value = [...endpointSlices.value, obj]
          } else {
            // Already exists — treat as MODIFIED
            const copy = [...endpointSlices.value]
            copy[idx] = obj
            endpointSlices.value = copy
          }
        } else if (eventType === 'MODIFIED') {
          const idx = endpointSlices.value.findIndex(s => getObjectUid(s) === uid)
          if (idx !== -1) {
            const copy = [...endpointSlices.value]
            copy[idx] = obj
            endpointSlices.value = copy
          } else {
            // Not found — treat as ADDED (can happen after reconnect)
            endpointSlices.value = [...endpointSlices.value, obj]
          }
        } else if (eventType === 'DELETED') {
          endpointSlices.value = endpointSlices.value.filter(s => getObjectUid(s) !== uid)
        }
      },
      (reason) => {
        if (gen !== subscriptionGen) return
        console.warn(`[useEmbeddedEndpoints] Stream ended: ${reason}, reconnecting...`)
        error.value = reason === 'error' ? 'Stream failed' : 'Stream closed by server'
        stopStream = null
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
    isStreaming.value = false
    endpointSlices.value = []
  }

  watch(
    [clusterId, namespace, serviceName, canSubscribe],
    () => {
      stop()
      start()
    },
    { immediate: true }
  )

  onUnmounted(() => {
    stop()
  })

  const isLoading = computed(() => isStreaming.value && endpointSlices.value.length === 0)

  return { endpointSlices, isLoading, error }
}
