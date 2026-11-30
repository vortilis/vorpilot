/**
 * Cluster Cache Store - Dynamic Resource Cache with SWR Pattern
 *
 * Architecture:
 * - Dynamic slots: Map<slotKey, ResourceSlot> with canonical keys
 * - Stale-while-revalidate: show cached data instantly, resubscribe in background
 * - Two-phase cleanup: close subscriptions first (60s), delete data later (300s)
 * - LRU eviction at cluster and slot levels
 *
 * Slot Key Format (canonical keys from resourceKey.ts):
 * - K8s resources: "{group}/{version}/{resource}/{scope}"
 *   - scope: "ns:{namespace}" | "ns:*" | "cluster"
 *   - Examples: "core/v1/pods/ns:default", "apps/v1/deployments/ns:*"
 * - Internal resources: "_internal/v1/{type}/cluster"
 *   - Example: "_internal/v1/nodeMetrics/cluster"
 *
 * Features:
 * - Lazy slot creation via getResourceSlot()
 * - Per-slot subscription management: a consumer registers its stream with
 *   setSlotSubscription and, when it leaves the slot (unmount, another key or
 *   cluster — not a mere pause such as a closed gate), hands it back with
 *   releaseSlotSubscription — data kept 2 min, then dropped. One holder
 *   per slot key at a time: two live consumers of one key would let the first
 *   to leave drop the other's data, so concurrent consumers use distinct keys
 *   (the namespace selector has its own, see contextStore)
 * - Cluster-level and slot-level cleanup timers
 * - Stats API for debug purposes
 * - Table Cells API support via tableDefinition field
 * - Per-slot live update debounce (250ms quiet / 3s max wait)
 *
 * File structure:
 * - clusterCache-types.ts: types, config, helpers
 * - clusterCache-lifecycle.ts: debounce, cleanup, LRU, stats, active cluster
 * - clusterCache.ts (this file): store definition, slot CRUD, public API
 */
import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { ResourceIdentifier } from './discoveryStore'
import { buildSlotKeyFromGVR } from '@/lib/resourceKey'
import type { TableDefinition } from '@/services/adapters/types'

// Re-export all types for backward compatibility
export * from './clusterCache-types'

// Import types and helpers needed by store
import {
  type CacheEntry,
  type ResourceSlot,
  type BulkSyncProgress,
  DEFAULT_CONFIG,
  LARGE_SLOT_ITEMS,
  createEmptySlot,
  createEmptyEntry,
} from './clusterCache-types'

// Import lifecycle factory
import { createLifecycleMethods } from './clusterCache-lifecycle'

// =============================================================================
// Store Definition
// =============================================================================

export const useClusterCacheStore = defineStore('clusterCache', () => {
  // Internal cache - not reactive, accessed via cacheVersion ref
  const cache = new Map<string, CacheEntry>()

  // Active cluster ID
  const activeClusterId = ref<string | null>(null)

  // Version counter to trigger reactivity when cache changes
  const cacheVersion = ref(0)

  // Config (can be modified at runtime)
  const config = { ...DEFAULT_CONFIG }

  // Slots already logged as large (LARGE_SLOT_ITEMS) — once per slot; weak, so
  // a dropped slot leaves nothing behind
  const largeSlotsWarned = new WeakSet<ResourceSlot>()

  // Create lifecycle methods bound to store state
  const {
    scheduleSlotCacheVersionBump,
    forceRefreshSlot,
    forceRefreshCluster,
    releaseSlotSubscription,
    cancelReleasedSlotDrop,
    getSlotSummary,
    evictLeastUsedSlots,
    closeClusterSubscriptions,
    cancelCleanups,
    removeCluster,
    setActiveCluster,
    getStats,
    clearAll,
    resetForIdentity,
  } = createLifecycleMethods({ cache, cacheVersion, activeClusterId, config })

  // =========================================================================
  // Basic Cluster Operations
  // =========================================================================

  /**
   * Get cache entry for cluster (does not create if missing)
   */
  function getCluster(clusterId: string): CacheEntry | undefined {
    const entry = cache.get(clusterId)
    if (entry) {
      entry.lastAccessedAt = new Date()
    }
    return entry
  }

  /**
   * Check if cluster exists in cache
   */
  function hasCluster(clusterId: string): boolean {
    return cache.has(clusterId)
  }

  /**
   * Get or create cache entry for cluster
   */
  function getOrCreateCluster(clusterId: string, clusterName: string): CacheEntry {
    let entry = cache.get(clusterId)
    if (!entry) {
      entry = createEmptyEntry(clusterId, clusterName)
      cache.set(clusterId, entry)
      cacheVersion.value++
      console.log(`[ClusterCache] Created cache entry for ${clusterName} (${clusterId})`)
    }
    entry.lastAccessedAt = new Date()
    return entry
  }

  // =========================================================================
  // ResourceSlot Operations
  // =========================================================================

  /**
   * Get or create ResourceSlot for a resource type within a cluster
   *
   * This is the main entry point for composables to access resource data.
   * Creates slot lazily if it doesn't exist.
   */
  function getResourceSlot(clusterId: string, resourceType: string): ResourceSlot {
    const entry = getOrCreateCluster(clusterId, clusterId)

    if (!entry.resources.has(resourceType)) {
      const slot = createEmptySlot()
      entry.resources.set(resourceType, slot)
      cacheVersion.value++
      console.log(`[ClusterCache] Created slot for ${clusterId}/${resourceType}`)

      // LRU eviction if too many slots — never the slot being created
      evictLeastUsedSlots(entry, resourceType)
    }

    const slot = entry.resources.get(resourceType)!
    slot.lastAccessedAt = new Date()
    return slot
  }

  /**
   * Get slot if it exists (does not create)
   */
  function getSlotIfExists(clusterId: string, resourceType: string): ResourceSlot | undefined {
    const entry = cache.get(clusterId)
    if (!entry) return undefined
    return entry.resources.get(resourceType)
  }

  /**
   * True when some slot of the cluster is served from the user's readable
   * namespaces (scope NAMESPACES) — the user's permissions are limited there.
   * Read-only: does not touch the LRU.
   */
  function hasNamespaceScopedSlot(clusterId: string): boolean {
    const entry = cache.get(clusterId)
    if (!entry) return false
    for (const slot of entry.resources.values()) {
      if (slot.scope?.kind === 'NAMESPACES') return true
    }
    return false
  }

  /**
   * Update slot data using an updater function
   *
   * Data is mutated immediately via updater(). Reactivity (cacheVersion++)
   * is debounced per-slot: 250ms quiet period, 3s max wait under sustained load.
   * During bulk sync, cacheVersion is NOT incremented (handled at BULK_SYNC_END).
   *
   * NOTE: Array mutations (findIndex, splice) run synchronously per call.
   * Only cacheVersion is debounced. A deferred mutation path is the option if
   * burst performance becomes an issue.
   *
   * Example: updateSlotData('cluster-1', 'pods', (data) => { data.push(newPod) })
   */
  function updateSlotData(
    clusterId: string,
    resourceType: string,
    updater: (data: unknown[]) => void
  ): void {
    const slot = getSlotIfExists(clusterId, resourceType)
    if (!slot) {
      console.warn(`[ClusterCache] updateSlotData: slot not found for ${clusterId}/${resourceType}`)
      return
    }

    updater(slot.data)
    slot.lastUpdate = new Date()
    slot.lastAccessedAt = new Date()

    // Skip cacheVersion++ during bulk sync — single update at markSlotSyncCompleted()
    // In live mode: debounce per-slot (250ms quiet / 3s max wait)
    if (!slot.isBulkSyncing) {
      scheduleSlotCacheVersionBump(slot)
    }
  }

  /**
   * Set subscription for a slot
   */
  function setSlotSubscription(
    clusterId: string,
    resourceType: string,
    unsubscribe: () => void
  ): void {
    const slot = getResourceSlot(clusterId, resourceType)
    cancelReleasedSlotDrop(slot) // subscribed again within the retention window
    slot.unsubscribe = unsubscribe
    slot.subscriptionStatus = 'active'
    slot.subscriptionClosedAt = null
    // Reset stale connection state — new subscription starts fresh.
    // Without this, 'reconnecting' persists forever after reconnect because
    // Scout treats re-subscriptions as new (not recovery) and won't send RECONNECTED.
    slot.connectionHealth = null
    slot.lastError = null
    slot.reconnectingSince = null
    slot.lastAccessedAt = new Date()
    cacheVersion.value++
    console.log(`[ClusterCache] Set subscription for ${clusterId}/${resourceType}`)
  }

  /**
   * Bump cacheVersion to trigger Vue reactivity.
   * Used by event handlers when connectionHealth changes.
   */
  function bumpCacheVersion(): void {
    cacheVersion.value++
  }

  /**
   * Mark slot sync as completed (after BULK_SYNC_END)
   *
   * Reconciles shadow buffer with existing data:
   * First pass: iterate old data — update existing items or remove stale ones
   * Second pass: append new items from buffer (not present in old data)
   * Result: single atomic slot.data replacement + single cacheVersion++
   */
  function markSlotSyncCompleted(clusterId: string, resourceType: string): void {
    const slot = getSlotIfExists(clusterId, resourceType)
    if (!slot) return

    // Reconcile buffer with existing data
    if (slot.bulkSyncBuffer) {
      const buffer = slot.bulkSyncBuffer
      const oldData = slot.data as Array<{ uid: string }>
      const newData: unknown[] = []

      // First pass: Iterate existing data — update or remove
      for (const item of oldData) {
        const updated = buffer.get(item.uid)
        if (updated !== undefined) {
          newData.push(updated)
          buffer.delete(item.uid)
        }
        // else: item not in sync → removed (skip)
      }

      // Second pass: Append remaining buffer items (new resources)
      for (const item of buffer.values()) {
        newData.push(item)
      }

      slot.data = newData
    }

    slot.bulkSyncBuffer = null
    slot.syncCompleted = true
    slot.isBulkSyncing = false
    slot.bulkSyncProgress = null
    slot.lastUpdate = new Date()
    slot.lastAccessedAt = new Date()
    cacheVersion.value++
    console.log(`[ClusterCache] Sync completed for ${clusterId}/${resourceType}`)

    if (slot.data.length > LARGE_SLOT_ITEMS && !largeSlotsWarned.has(slot)) {
      largeSlotsWarned.add(slot)
      console.warn(`[ClusterCache] ${clusterId}/${resourceType} holds ${slot.data.length} objects (> ${LARGE_SLOT_ITEMS})`)
    }
  }

  /**
   * Cancel bulk sync when subscription is cancelled before completion
   *
   * Called from unsubscribe() to prevent "zombie" bulk sync state where
   * isBulkSyncing=true persists indefinitely because BULK_SYNC_END never arrived.
   */
  function cancelBulkSync(clusterId: string, resourceType: string): void {
    const slot = getSlotIfExists(clusterId, resourceType)
    if (!slot?.isBulkSyncing) return

    console.log(`[ClusterCache] Cancelling bulk sync for ${clusterId}/${resourceType}`)
    slot.isBulkSyncing = false
    slot.bulkSyncProgress = null
    slot.bulkSyncBuffer = null
    // FIX #9: If slot already has data from a previous completed sync,
    // mark syncCompleted=true so the UI shows cached data (status='streaming' or 'cached')
    // instead of staying in 'updating' or 'loading' state indefinitely.
    // slot.data contains data from the PREVIOUS sync (new data was in bulkSyncBuffer).
    // This is correct SWR behavior: show stale data rather than infinite spinner.
    if (slot.data.length > 0) {
      slot.syncCompleted = true
    }
    cacheVersion.value++
  }

  /**
   * Start bulk sync with shadow buffer — old data remains visible in UI
   *
   * Called on BULK_SYNC_START. Creates a Map buffer to accumulate new data
   * while keeping slot.data unchanged for the UI. Reconciliation happens
   * at BULK_SYNC_END in markSlotSyncCompleted().
   */
  function startBulkSync(
    clusterId: string,
    resourceType: string,
    totalObjects: number,
    resourceTypeDisplay: string
  ): void {
    const slot = getSlotIfExists(clusterId, resourceType)
    if (!slot) {
      console.warn(`[ClusterCache] startBulkSync: slot not found for ${clusterId}/${resourceType}`)
      return
    }

    slot.bulkSyncBuffer = new Map()
    slot.isBulkSyncing = true
    slot.syncCompleted = false
    slot.lastAccessedAt = new Date()

    slot.bulkSyncProgress = {
      totalObjects,
      loadedObjects: 0,
      startedAt: new Date(),
      resourceType: resourceTypeDisplay || resourceType,
    }

    cacheVersion.value++
    console.log(`[ClusterCache] Starting bulk sync for ${clusterId}/${resourceType}`)
  }

  /**
   * Add item to bulk sync buffer
   *
   * Called for each ADDED event during bulk sync. Accumulates in buffer
   * without touching slot.data or triggering cacheVersion++.
   */
  function addBulkSyncItem(
    clusterId: string,
    resourceType: string,
    uid: string,
    item: unknown
  ): void {
    const slot = getSlotIfExists(clusterId, resourceType)
    if (!slot?.bulkSyncBuffer) return

    slot.bulkSyncBuffer.set(uid, item)
    if (slot.bulkSyncProgress) {
      slot.bulkSyncProgress.loadedObjects++
    }
  }

  /**
   * Remove item from bulk sync buffer
   *
   * Called for DELETED events during bulk sync. Removes from buffer
   * so the item won't appear after reconciliation.
   */
  function removeBulkSyncItem(
    clusterId: string,
    resourceType: string,
    uid: string
  ): void {
    const slot = getSlotIfExists(clusterId, resourceType)
    if (!slot?.bulkSyncBuffer) return

    slot.bulkSyncBuffer.delete(uid)
  }

  /**
   * Get all active bulk syncs across all clusters
   *
   * Used by StatusBar to show sync progress indicators.
   */
  function getActiveBulkSyncs(): Array<{ clusterId: string; slotKey: string; progress: BulkSyncProgress }> {
    const result: Array<{ clusterId: string; slotKey: string; progress: BulkSyncProgress }> = []

    for (const [clusterId, entry] of cache) {
      for (const [slotKey, slot] of entry.resources) {
        if (slot.isBulkSyncing && slot.bulkSyncProgress) {
          result.push({
            clusterId,
            slotKey,
            progress: slot.bulkSyncProgress,
          })
        }
      }
    }

    return result
  }

  /**
   * Set table definition for a slot (TABLE_DEFINITION event)
   *
   * Used by generic views to store column definitions from server.
   */
  function setSlotTableDefinition(
    clusterId: string,
    resourceType: string,
    tableDefinition: TableDefinition
  ): void {
    const slot = getSlotIfExists(clusterId, resourceType)
    if (!slot) {
      console.warn(`[ClusterCache] setSlotTableDefinition: slot not found for ${clusterId}/${resourceType}`)
      return
    }

    slot.tableDefinition = tableDefinition
    slot.lastAccessedAt = new Date()
    cacheVersion.value++
    console.log(`[ClusterCache] Set table definition for ${clusterId}/${resourceType} (${tableDefinition.columns.length} columns)`)
  }

  /**
   * Get table definition for a slot
   */
  function getSlotTableDefinition(
    clusterId: string,
    resourceType: string
  ): TableDefinition | null {
    const slot = getSlotIfExists(clusterId, resourceType)
    return slot?.tableDefinition ?? null
  }

  // =========================================================================
  // GVR Helper Methods (canonical key builders)
  // =========================================================================

  /**
   * Get resource slot using GVR and namespace context
   *
   * Builds canonical key from GVR and namespace, then delegates to getResourceSlot.
   *
   * @param clusterId - Cluster ID
   * @param gvr - Group/Version/Resource from Discovery API
   * @param namespace - Namespace filter (null for all namespaces)
   * @param isNamespaced - Whether resource is namespaced (from Discovery)
   */
  function getResourceSlotByGVR(
    clusterId: string,
    gvr: ResourceIdentifier,
    namespace: string | null,
    isNamespaced: boolean
  ): ResourceSlot {
    const slotKey = buildSlotKeyFromGVR(gvr, namespace, isNamespaced)
    return getResourceSlot(clusterId, slotKey)
  }

  /**
   * Build internal slot key for non-K8s resources
   *
   * Format: _internal/v1/{type}/cluster
   *
   * @param resourceType - Internal resource type (e.g., 'nodeMetrics')
   */
  function buildInternalSlotKey(resourceType: string): string {
    return `_internal/v1/${resourceType}/cluster`
  }

  // =========================================================================
  // Return Public API
  // =========================================================================

  return {
    // State
    activeClusterId,
    cacheVersion,
    config,

    // Cluster operations
    getCluster,
    hasCluster,
    getOrCreateCluster,
    setActiveCluster,
    removeCluster,

    // Reactivity
    bumpCacheVersion,

    // Slot operations
    getResourceSlot,
    getSlotIfExists,
    hasNamespaceScopedSlot,
    updateSlotData,
    setSlotSubscription,
    releaseSlotSubscription,
    markSlotSyncCompleted,
    startBulkSync,
    addBulkSyncItem,
    removeBulkSyncItem,
    cancelBulkSync,
    getActiveBulkSyncs,
    setSlotTableDefinition,
    getSlotTableDefinition,

    // Force refresh
    forceRefreshSlot,
    forceRefreshCluster,

    // Cleanup
    closeClusterSubscriptions,
    cancelCleanups,
    clearAll,
    resetForIdentity,

    // Stats
    getStats,
    getSlotSummary,

    // GVR helpers
    getResourceSlotByGVR,
    buildInternalSlotKey,
  }
})

// HMR cleanup - clear cache and timers on hot reload
if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    console.log('[ClusterCache] HMR dispose - cleaning up')
    const store = useClusterCacheStore()
    store.clearAll()
  })
}
