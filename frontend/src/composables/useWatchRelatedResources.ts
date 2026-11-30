/**
 * useWatchRelatedResources — Watch-subscription composable for related resources
 * in detail page sections (ReplicaSets, EndpointSlices, Pods-by-PVC, etc.).
 *
 * Uses Table Cells API (includeTableCells=true, includeObject=false) for minimal
 * traffic and server-formatted cell values. Supports fieldSelector (including Scout's
 * metadata.ownerReferences[] extension) and labelSelector for server-side filtering.
 *
 * Slot key convention: '_related/{resourceType}/{namespace}.{contextId}'
 * where contextId is derived from the selector to ensure unique subscriptions.
 *
 * Lifecycle: subscribes on mount, auto-reconnects on stream end (2s delay),
 * cleans up on unmount via forceRefreshSlot.
 *
 * Pattern adapted from useEmbeddedPods.ts — simplified for generic related resources
 * without pod-specific status computation, actions, or column management.
 */
import { ref, computed, watch, onMounted, onUnmounted } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useClusterCacheStore } from '@/stores/clusterCache'
import { handleGenericCellsEvent } from '@/config/resourceEventHandlers'
import { useClusterSubscriptionGate } from './useClusterSubscriptionGate'
import type { ResourceRow, TableDefinition } from '@/services/adapters/types'

// =============================================================================
// Types
// =============================================================================

export interface UseWatchRelatedOptions {
  clusterId: string
  namespace: string
  resourceType: string
  /** Scout fieldSelector (supports metadata.ownerReferences[] in Watch streams) */
  fieldSelector?: string
  /** K8s label selector */
  labelSelector?: string
  /** Unique context identifier for slot key (e.g., parent resource name).
   *  If omitted, derived from fieldSelector or labelSelector. */
  contextId?: string
}

// =============================================================================
// Slot Key
// =============================================================================

/**
 * Build unique slot key for related resource subscription.
 * Format: _related/{resourceType}/{namespace}.{contextId}
 */
function buildSlotKey(resourceType: string, namespace: string, contextId: string): string {
  return `_related/${resourceType}/${namespace}.${contextId}`
}

/** Derive contextId from selector strings when not provided explicitly. */
function deriveContextId(options: UseWatchRelatedOptions): string {
  if (options.contextId) return options.contextId
  // Use first value from selector as context (e.g., deployment name from ownerRef selector)
  const selector = options.fieldSelector || options.labelSelector || ''
  const firstValue = selector.split('=')[1]?.split(',')[0] ?? 'default'
  return firstValue
}

// =============================================================================
// Composable
// =============================================================================

export function useWatchRelatedResources(options: UseWatchRelatedOptions) {
  const cache = useClusterCacheStore()
  const adapter = useScoutClient()

  // Gate the related-resources watch on cluster readiness (mid-session re-auth).
  // clusterId is a static string here, but the gate still reacts via clustersStore.clusters.
  const { canSubscribe } = useClusterSubscriptionGate(() => options.clusterId)

  let stopStream: (() => void) | null = null
  let subscriptionGen = 0
  const currentSlotKey = ref<string | null>(null)
  const loading = ref(true)

  const contextId = deriveContextId(options)
  const slotKey = buildSlotKey(options.resourceType, options.namespace, contextId)

  function start() {
    stopStream?.()
    stopStream = null

    if (!options.clusterId) return
    // Don't open against a not-ready cluster; the canSubscribe watch re-runs start() on HEALTHY.
    if (!canSubscribe.value) return

    const gen = ++subscriptionGen
    currentSlotKey.value = slotKey
    loading.value = true

    // Ensure slot exists before subscription
    cache.getResourceSlot(options.clusterId, slotKey)

    // Register subscription BEFORE starting stream (avoids 'none' → 'active' flash)
    cache.setSlotSubscription(options.clusterId, slotKey, () => {
      stopStream?.()
      stopStream = null
    })

    stopStream = adapter.watchResources(
      {
        clusterId: options.clusterId,
        namespace: options.namespace,
        resourceType: options.resourceType,
        fieldSelector: options.fieldSelector,
        labelSelector: options.labelSelector,
        includeTableCells: true,
        includeObject: false,
      },
      (event) => {
        if (gen !== subscriptionGen) return
        handleGenericCellsEvent(options.clusterId, slotKey, event)
        // Mark loaded after first bulk sync completes
        if (event.eventType === 'BULK_SYNC_END') loading.value = false
      },
      (_reason) => {
        if (gen !== subscriptionGen) return
        stopStream = null
        // Auto-reconnect with 2s delay (same pattern as useEmbeddedPods)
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
    if (currentSlotKey.value && options.clusterId) {
      cache.forceRefreshSlot(options.clusterId, currentSlotKey.value)
    }
    currentSlotKey.value = null
  }

  // Reactive rows from cache — triggers on cacheVersion bump
  const rows = computed<ResourceRow[]>(() => {
    cache.cacheVersion
    const key = currentSlotKey.value
    if (!options.clusterId || !key) return []
    const slot = cache.getSlotIfExists(options.clusterId, key)
    return slot?.data ? [...slot.data] as ResourceRow[] : []
  })

  const connectionHealth = computed<'live' | 'reconnecting' | 'error' | null>(() => {
    cache.cacheVersion
    const key = currentSlotKey.value
    if (!options.clusterId || !key) return null
    const slot = cache.getSlotIfExists(options.clusterId, key)
    return slot?.connectionHealth ?? null
  })

  /** Table column definitions (available after TABLE_DEFINITION event) */
  const tableDefinition = computed<TableDefinition | null>(() => {
    cache.cacheVersion
    const key = currentSlotKey.value
    if (!options.clusterId || !key) return null
    const slot = cache.getSlotIfExists(options.clusterId, key)
    return slot?.tableDefinition ?? null
  })

  // No nav-param watch here (static clusterId + onMounted start), so react to the
  // subscribable-state transition explicitly — enter (UNVERIFIED→HEALTHY) starts, leave tears down.
  watch(canSubscribe, (open, wasOpen) => {
    if (open === wasOpen) return
    if (open) start()
    else stop()
  })

  onMounted(() => start())
  onUnmounted(() => stop())

  return { rows, loading, connectionHealth, tableDefinition }
}
