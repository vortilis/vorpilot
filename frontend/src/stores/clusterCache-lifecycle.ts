/**
 * clusterCache-lifecycle.ts — Lifecycle management for Cluster Cache Store.
 *
 * Contains debounce, force refresh, slot release (a consumer hands its slot
 * back; data kept releasedSlotRetentionTTL, then dropped), LRU
 * eviction, two-phase cleanup, active cluster management, and stats/clearAll
 * operations.
 *
 * All functions are created via createLifecycleMethods() factory that
 * receives CacheContext — same closure-based state access as the original store.
 */
import type { Ref } from 'vue'
import type {
  CacheConfig,
  CacheEntry,
  ResourceSlot,
  SlotStats,
  ClusterStats,
  CacheStats,
} from './clusterCache-types'
import {
  estimateMemorySize,
  formatBytes,
  formatRelativeTime,
} from './clusterCache-types'

// =============================================================================
// Cache Context (shared state passed from store)
// =============================================================================

export interface CacheContext {
  cache: Map<string, CacheEntry>
  cacheVersion: Ref<number>
  activeClusterId: Ref<string | null>
  config: CacheConfig
}

// =============================================================================
// Lifecycle Methods Factory
// =============================================================================

/**
 * Create all lifecycle methods bound to the given cache context.
 *
 * Internal cross-calls (e.g., removeCluster → cancelCleanups) work via
 * closure — same mechanism as the original single-file store.
 */
export function createLifecycleMethods(ctx: CacheContext) {
  const { cache, cacheVersion, activeClusterId, config } = ctx

  // =========================================================================
  // Live Update Debounce (per-slot)
  // =========================================================================

  /**
   * Clear pending debounce/maxWait timers for a slot
   */
  function clearSlotTimers(slot: ResourceSlot): void {
    if (slot.versionDebounceTimer !== null) {
      clearTimeout(slot.versionDebounceTimer)
      slot.versionDebounceTimer = null
    }
    if (slot.versionMaxWaitTimer !== null) {
      clearTimeout(slot.versionMaxWaitTimer)
      slot.versionMaxWaitTimer = null
    }
  }

  /**
   * Flush pending cacheVersion bump for a slot — clears timers, increments version
   */
  function flushSlotCacheVersion(slot: ResourceSlot): void {
    clearSlotTimers(slot)
    cacheVersion.value++
  }

  /**
   * Schedule debounced cacheVersion bump for a slot
   *
   * Debounce: resets on each call, flushes after quiet period (250ms default)
   * Max wait: starts on first call, forces flush after max period (3s default)
   * Per-slot: each slot has independent timers — storm on one slot
   * doesn't delay updates for other slots
   */
  function scheduleSlotCacheVersionBump(slot: ResourceSlot): void {
    // Reset debounce timer on every call
    if (slot.versionDebounceTimer !== null) {
      clearTimeout(slot.versionDebounceTimer)
    }
    slot.versionDebounceTimer = setTimeout(
      () => flushSlotCacheVersion(slot),
      config.liveUpdateDebounceMs
    )

    // Start max wait timer only once (first event in burst)
    if (slot.versionMaxWaitTimer === null) {
      slot.versionMaxWaitTimer = setTimeout(
        () => flushSlotCacheVersion(slot),
        config.liveUpdateMaxWaitMs
      )
    }
  }

  // =========================================================================
  // Force Refresh Operations
  // =========================================================================

  /**
   * Force refresh a single slot - unsubscribe, clear data, ready for resubscribe
   */
  function forceRefreshSlot(clusterId: string, resourceType: string): void {
    const entry = cache.get(clusterId)
    if (!entry) return
    const slot = entry.resources.get(resourceType)
    if (!slot) return

    console.log(`[ClusterCache] Force refreshing slot ${clusterId}/${resourceType}`)

    // Unsubscribe if active
    if (slot.unsubscribe) {
      try {
        slot.unsubscribe()
      } catch (e) {
        console.warn(`[ClusterCache] Error unsubscribing ${clusterId}/${resourceType}:`, e)
      }
      slot.unsubscribe = null
    }

    // Clear pending debounce timers
    clearSlotTimers(slot)

    // Clear data and table definition
    slot.data = []
    slot.tableDefinition = null
    slot.syncCompleted = false
    slot.isBulkSyncing = false
    slot.bulkSyncBuffer = null
    slot.bulkSyncProgress = null
    slot.subscriptionStatus = 'none'
    slot.subscriptionClosedAt = null
    slot.connectionHealth = null
    slot.lastError = null
    slot.reconnectingSince = null
    slot.lastUpdate = null
    slot.lastAccessedAt = new Date()

    cacheVersion.value++
  }

  /**
   * Force refresh all slots for a cluster
   */
  function forceRefreshCluster(clusterId: string): void {
    const entry = cache.get(clusterId)
    if (!entry) return

    console.log(`[ClusterCache] Force refreshing all slots for ${clusterId}`)

    for (const resourceType of entry.resources.keys()) {
      forceRefreshSlot(clusterId, resourceType)
    }
  }

  // =========================================================================
  // Slot Release
  // =========================================================================

  function cancelReleasedSlotDrop(slot: ResourceSlot): void {
    if (slot.cleanupTimer !== null) {
      clearTimeout(slot.cleanupTimer)
      slot.cleanupTimer = null
    }
  }

  /**
   * A consumer has closed its own stream on this slot.
   *
   * Contract: `handle` is the very function the consumer registered with
   * setSlotSubscription; a slot that points at another handle (a newer
   * subscription, possibly of another consumer of the same key) is left
   * alone. The handle is NOT called — the consumer already closed the stream.
   *
   * Without this the slot stayed 'active' with a dead handle, so LRU eviction
   * (which only takes 'none' slots) never applied and every list opened in the
   * cluster kept its data until the cluster was left. The released slot keeps
   * its data for releasedSlotRetentionTTL, so a quick return renders at once
   * and the next subscription reconciles it; then the slot is dropped.
   */
  function releaseSlotSubscription(clusterId: string, resourceType: string, handle: () => void): void {
    const entry = cache.get(clusterId)
    const slot = entry?.resources.get(resourceType)
    if (!entry || !slot || slot.unsubscribe !== handle) return

    clearSlotTimers(slot)
    slot.unsubscribe = null
    slot.subscriptionStatus = 'none'
    slot.subscriptionClosedAt = new Date()
    slot.connectionHealth = null
    slot.lastError = null
    slot.reconnectingSince = null
    if (slot.isBulkSyncing) {
      slot.isBulkSyncing = false
      slot.bulkSyncProgress = null
      slot.bulkSyncBuffer = null
    }

    cancelReleasedSlotDrop(slot)
    slot.cleanupTimer = setTimeout(() => {
      slot.cleanupTimer = null
      // Subscribed again, or already evicted / replaced: nothing to drop
      if (slot.subscriptionStatus !== 'none' || entry.resources.get(resourceType) !== slot) return
      entry.resources.delete(resourceType)
      cacheVersion.value++
    }, config.releasedSlotRetentionTTL)

    cacheVersion.value++
    evictLeastUsedSlots(entry)
  }

  // =========================================================================
  // LRU Eviction
  // =========================================================================

  /**
   * Evict least recently used released ('none') slots if over limit. Active
   * slots belong to a mounted consumer and are never evicted, so the limit is
   * soft when more than maxSlotsPerCluster are active at once.
   *
   * @param keep - a slot that must survive: getResourceSlot passes the one it
   *   just created (still 'none'), which otherwise evicted itself when every
   *   other slot was active and the caller then crashed on the missing slot.
   */
  function evictLeastUsedSlots(entry: CacheEntry, keep?: string): void {
    if (entry.resources.size <= config.maxSlotsPerCluster) return

    // Sort slots by lastAccessedAt, oldest first
    const slots = Array.from(entry.resources.entries())
      .filter(([key, slot]) => slot.subscriptionStatus === 'none' && key !== keep) // Only evict inactive slots
      .sort((a, b) => a[1].lastAccessedAt.getTime() - b[1].lastAccessedAt.getTime())

    // Evict until under limit
    while (entry.resources.size > config.maxSlotsPerCluster && slots.length > 0) {
      const [resourceType, slot] = slots.shift()!

      // Safety: don't evict slots with active subscriptions
      if (slot.subscriptionStatus === 'active') continue

      console.log(`[ClusterCache] LRU evicting slot ${entry.clusterId}/${resourceType}`)
      cancelReleasedSlotDrop(slot)
      clearSlotTimers(slot)
      entry.resources.delete(resourceType)
      cacheVersion.value++
    }
  }

  /**
   * Evict least recently used cluster if over limit
   */
  function evictLeastUsedCluster(): void {
    if (cache.size <= config.maxCachedClusters) return

    let oldest: string | null = null
    let oldestTime = Infinity

    for (const [clusterId, entry] of cache) {
      // Don't evict active cluster
      if (clusterId === activeClusterId.value) continue

      if (entry.lastAccessedAt.getTime() < oldestTime) {
        oldestTime = entry.lastAccessedAt.getTime()
        oldest = clusterId
      }
    }

    if (oldest) {
      console.log(`[ClusterCache] LRU evicting cluster ${oldest}`)
      removeCluster(oldest)
    }
  }

  // =========================================================================
  // Two-Phase Cleanup
  // =========================================================================

  /**
   * Schedule subscription cleanup for a cluster (first of two phases)
   */
  function scheduleSubscriptionsClose(clusterId: string): void {
    const entry = cache.get(clusterId)
    if (!entry) return

    // Cancel existing timer
    if (entry.subscriptionCleanupTimer) {
      clearTimeout(entry.subscriptionCleanupTimer)
    }

    console.log(`[ClusterCache] Scheduling subscription close for ${entry.clusterName} in ${config.subscriptionIdleTTL}ms`)

    entry.subscriptionCleanupTimer = setTimeout(() => {
      closeClusterSubscriptions(clusterId)
      scheduleCacheRemoval(clusterId)
    }, config.subscriptionIdleTTL)
  }

  /**
   * Close all subscriptions for a cluster (keeps data!)
   */
  function closeClusterSubscriptions(clusterId: string): void {
    const entry = cache.get(clusterId)
    if (!entry) return

    const now = new Date()

    console.log(`[ClusterCache] Closing all subscriptions for ${entry.clusterName}`)

    for (const [resourceType, slot] of entry.resources) {
      clearSlotTimers(slot)
      if (slot.unsubscribe) {
        try {
          slot.unsubscribe()
        } catch (e) {
          console.warn(`[ClusterCache] Error unsubscribing ${clusterId}/${resourceType}:`, e)
        }
        slot.unsubscribe = null
        slot.subscriptionStatus = 'none'
        slot.subscriptionClosedAt = now
        slot.connectionHealth = null
        slot.lastError = null
        slot.reconnectingSince = null
        console.log(`[ClusterCache] Closed subscription for ${clusterId}/${resourceType}`)
      }
      // Cancel any in-progress bulk sync (defensive: may have isBulkSyncing without unsubscribe)
      if (slot.isBulkSyncing) {
        slot.isBulkSyncing = false
        slot.bulkSyncProgress = null
        slot.bulkSyncBuffer = null
      }
    }

    entry.subscriptionCleanupTimer = null
    cacheVersion.value++
  }

  /**
   * Schedule cache removal for a cluster (second of two phases)
   */
  function scheduleCacheRemoval(clusterId: string): void {
    const entry = cache.get(clusterId)
    if (!entry) return

    // Cancel existing timer
    if (entry.cacheCleanupTimer) {
      clearTimeout(entry.cacheCleanupTimer)
    }

    console.log(`[ClusterCache] Scheduling cache removal for ${entry.clusterName} in ${config.cacheRetentionTTL}ms`)

    entry.cacheCleanupTimer = setTimeout(() => {
      removeCluster(clusterId)
    }, config.cacheRetentionTTL)
  }

  /**
   * Cancel all pending cleanups for a cluster
   */
  function cancelCleanups(clusterId: string): void {
    const entry = cache.get(clusterId)
    if (!entry) return

    if (entry.subscriptionCleanupTimer) {
      clearTimeout(entry.subscriptionCleanupTimer)
      entry.subscriptionCleanupTimer = null
      console.log(`[ClusterCache] Cancelled subscription cleanup for ${entry.clusterName}`)
    }

    if (entry.cacheCleanupTimer) {
      clearTimeout(entry.cacheCleanupTimer)
      entry.cacheCleanupTimer = null
      console.log(`[ClusterCache] Cancelled cache cleanup for ${entry.clusterName}`)
    }
  }

  /**
   * Remove cluster from cache completely
   */
  function removeCluster(clusterId: string): void {
    const entry = cache.get(clusterId)
    if (!entry) return

    console.log(`[ClusterCache] Removing cluster ${entry.clusterName} (${clusterId})`)

    // Cancel timers
    cancelCleanups(clusterId)

    // Close all subscriptions and clear debounce / release timers
    for (const [resourceType, slot] of entry.resources) {
      clearSlotTimers(slot)
      cancelReleasedSlotDrop(slot)
      if (slot.unsubscribe) {
        try {
          slot.unsubscribe()
        } catch (e) {
          console.warn(`[ClusterCache] Error unsubscribing ${clusterId}/${resourceType}:`, e)
        }
      }
      // Clear slot data for GC
      slot.data = []
      slot.bulkSyncBuffer = null
      slot.tableDefinition = null
      slot.unsubscribe = null
    }

    // Clear resources map
    entry.resources.clear()

    // Remove from cache
    cache.delete(clusterId)

    // Update active cluster if needed
    if (activeClusterId.value === clusterId) {
      activeClusterId.value = null
    }

    cacheVersion.value++
    console.log(`[ClusterCache] Cluster removed: ${entry.clusterName}`)
  }

  // =========================================================================
  // Active Cluster Management
  // =========================================================================

  /**
   * Set active cluster and manage cleanup timers
   */
  function setActiveCluster(clusterId: string | null): void {
    const previousId = activeClusterId.value
    activeClusterId.value = clusterId

    // Schedule cleanup for previous cluster
    if (previousId && previousId !== clusterId) {
      scheduleSubscriptionsClose(previousId)
    }

    // Cancel cleanup for new active cluster
    if (clusterId) {
      cancelCleanups(clusterId)
      // Touch the cluster to update lastAccessedAt
      const entry = cache.get(clusterId)
      if (entry) {
        entry.lastAccessedAt = new Date()
      }
    }

    // LRU eviction if over limit
    evictLeastUsedCluster()

    cacheVersion.value++
  }

  // =========================================================================
  // Stats API
  // =========================================================================

  /**
   * Slot counts per cluster for the leak probe — cheap, unlike
   * getStats(), which serializes every slot to estimate memory.
   */
  function getSlotSummary(): Array<{ clusterId: string; active: number; released: number; items: number }> {
    return Array.from(cache.values()).map(entry => {
      let active = 0
      let items = 0
      for (const slot of entry.resources.values()) {
        if (slot.subscriptionStatus === 'active') active++
        items += slot.data.length
      }
      return { clusterId: entry.clusterId, active, released: entry.resources.size - active, items }
    })
  }

  /**
   * Get comprehensive stats for debugging/UI
   */
  function getStats(): CacheStats {
    const clusters: ClusterStats[] = []
    let totalSlots = 0
    let totalItems = 0
    let totalMemory = 0

    for (const [clusterId, entry] of cache) {
      const slots: SlotStats[] = []
      let clusterItems = 0
      let clusterMemory = 0

      for (const [resourceType, slot] of entry.resources) {
        const memory = estimateMemorySize(slot.data)
        slots.push({
          resourceType,
          itemCount: slot.data.length,
          syncCompleted: slot.syncCompleted,
          subscriptionStatus: slot.subscriptionStatus,
          subscriptionClosedAt: slot.subscriptionClosedAt,
          lastUpdate: slot.lastUpdate,
          lastUpdateFormatted: formatRelativeTime(slot.lastUpdate),
          memory,
          memoryFormatted: formatBytes(memory),
          connectionHealth: slot.connectionHealth,
          lastErrorCode: slot.lastError?.code ?? null,
        })
        clusterItems += slot.data.length
        clusterMemory += memory
      }

      // Sort slots: active first, then by lastUpdate
      slots.sort((a, b) => {
        if (a.subscriptionStatus === 'active' && b.subscriptionStatus !== 'active') return -1
        if (a.subscriptionStatus !== 'active' && b.subscriptionStatus === 'active') return 1
        return (b.lastUpdate?.getTime() ?? 0) - (a.lastUpdate?.getTime() ?? 0)
      })

      clusters.push({
        clusterId,
        clusterName: entry.clusterName,
        isActive: clusterId === activeClusterId.value,
        slotCount: entry.resources.size,
        slots,
        hasSubscriptionCleanupPending: entry.subscriptionCleanupTimer !== null,
        hasCacheCleanupPending: entry.cacheCleanupTimer !== null,
        totalItems: clusterItems,
        totalMemory: clusterMemory,
        totalMemoryFormatted: formatBytes(clusterMemory),
        lastAccessedAt: entry.lastAccessedAt,
        lastAccessedFormatted: formatRelativeTime(entry.lastAccessedAt),
      })

      totalSlots += entry.resources.size
      totalItems += clusterItems
      totalMemory += clusterMemory
    }

    // Sort clusters: active first, then by lastAccessedAt
    clusters.sort((a, b) => {
      if (a.isActive) return -1
      if (b.isActive) return 1
      return b.lastAccessedAt.getTime() - a.lastAccessedAt.getTime()
    })

    return {
      clusters,
      totalClusters: cache.size,
      maxClusters: config.maxCachedClusters,
      totalSlots,
      totalItems,
      totalMemory,
      totalMemoryFormatted: formatBytes(totalMemory),
      config: { ...config },
    }
  }

  /**
   * The session's groups changed: nothing read under the old groups
   * may stay on screen. Every other cluster is dropped (a later visit loads it
   * fresh); the kept cluster's slots are cleared and unsubscribed, except
   * `keepSlotKeys` — slots whose owner reopens them itself on the same event
   * (contextStore's namespaces), so their new stream is not closed here.
   */
  function resetForIdentity(keepClusterId: string | null, keepSlotKeys: readonly string[]): void {
    for (const clusterId of Array.from(cache.keys())) {
      if (clusterId !== keepClusterId) removeCluster(clusterId)
    }
    const entry = keepClusterId ? cache.get(keepClusterId) : undefined
    if (!entry || !keepClusterId) return
    for (const slotKey of Array.from(entry.resources.keys())) {
      if (!keepSlotKeys.includes(slotKey)) forceRefreshSlot(keepClusterId, slotKey)
    }
  }

  /**
   * Clear all cached data
   */
  function clearAll(): void {
    console.log(`[ClusterCache] Clearing all ${cache.size} clusters`)

    for (const clusterId of Array.from(cache.keys())) {
      removeCluster(clusterId)
    }

    activeClusterId.value = null
    cacheVersion.value++
  }

  // =========================================================================
  // Return all lifecycle methods
  // =========================================================================

  return {
    // Debounce
    clearSlotTimers,
    scheduleSlotCacheVersionBump,

    // Force refresh
    forceRefreshSlot,
    forceRefreshCluster,

    // Slot release
    releaseSlotSubscription,
    cancelReleasedSlotDrop,
    getSlotSummary,

    // LRU eviction
    evictLeastUsedSlots,
    evictLeastUsedCluster,

    // Two-phase cleanup
    scheduleSubscriptionsClose,
    closeClusterSubscriptions,
    cancelCleanups,
    removeCluster,

    // Active cluster
    setActiveCluster,

    // Stats
    getStats,
    clearAll,

    // Identity change
    resetForIdentity,
  }
}
