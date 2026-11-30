/**
 * useBulkSyncProgress - Composable for tracking bulk sync progress
 *
 * Provides reactive access to active bulk sync operations across all clusters.
 * Used by StatusBar to show sync progress indicators.
 *
 * Features:
 * - Polls every 50ms during active sync for smooth progress updates
 * - Shows completed syncs for 4 seconds after completion
 * - Stops polling when no syncs are active
 *
 * Usage:
 * ```typescript
 * const { activeSyncs, hasActiveSyncs, totalProgress } = useBulkSyncProgress()
 *
 * // Check if any sync is active
 * if (hasActiveSyncs.value) {
 *   // Show progress indicator
 * }
 *
 * // Get formatted progress for each sync
 * activeSyncs.value.forEach(sync => {
 *   console.log(`${sync.resourceType}: ${sync.loaded}/${sync.total}`)
 * })
 * ```
 */
import { ref, computed, watch, onUnmounted, type ComputedRef } from 'vue'
import { useClusterCacheStore, type BulkSyncProgress as _BulkSyncProgress } from '@/stores/clusterCache'

// Re-export for consumers who need the type
export type { _BulkSyncProgress as BulkSyncProgress }

// Polling interval during active sync (ms)
const POLL_INTERVAL = 50

// How long to show completed sync info (ms)
const COMPLETED_DISPLAY_DURATION = 4000

/**
 * Formatted sync progress for display
 */
export interface SyncProgressDisplay {
  clusterId: string
  slotKey: string
  resourceType: string
  loaded: number
  total: number
  percentage: number
  elapsedMs: number
  hasTotal: boolean      // Whether server provided total count
  isCompleted?: boolean  // Whether sync just completed (showing for 4s)
}

/**
 * Return type for useBulkSyncProgress
 */
export interface UseBulkSyncProgressReturn {
  /** List of active bulk syncs with formatted progress */
  activeSyncs: ComputedRef<SyncProgressDisplay[]>

  /** Whether there are any active bulk syncs */
  hasActiveSyncs: ComputedRef<boolean>

  /** Aggregated progress (if multiple syncs active) */
  totalProgress: ComputedRef<{
    loaded: number
    total: number
    percentage: number
    count: number
  }>
}

/**
 * Format number with K/M suffix for compact display
 */
function formatCompact(num: number): string {
  if (num >= 1_000_000) {
    return `${(num / 1_000_000).toFixed(1)}M`
  }
  if (num >= 1_000) {
    return `${(num / 1_000).toFixed(1)}k`
  }
  return num.toString()
}

/**
 * Completed sync info for display after sync ends
 */
interface CompletedSync {
  slotKey: string
  resourceType: string
  loaded: number
  total: number
  completedAt: number
}

/**
 * Composable for tracking bulk sync progress
 */
export function useBulkSyncProgress(): UseBulkSyncProgressReturn {
  const cache = useClusterCacheStore()

  // Poll tick - incremented by interval to trigger reactivity
  const pollTick = ref(0)

  // Track completed syncs to show for 4 seconds after completion
  const completedSyncs = ref<Map<string, CompletedSync>>(new Map())

  // Track previous active syncs state to detect completions and preserve final counts
  const previousSyncStates = new Map<string, { resourceType: string; loaded: number; total: number }>()

  // Polling interval handle
  let pollInterval: ReturnType<typeof setInterval> | null = null

  /**
   * Start polling if not already started
   */
  function startPolling(): void {
    if (pollInterval) return
    pollInterval = setInterval(() => {
      pollTick.value++
      cleanupCompletedSyncs()
    }, POLL_INTERVAL)
  }

  /**
   * Stop polling
   */
  function stopPolling(): void {
    if (pollInterval) {
      clearInterval(pollInterval)
      pollInterval = null
    }
  }

  /**
   * Remove completed syncs older than COMPLETED_DISPLAY_DURATION
   */
  function cleanupCompletedSyncs(): void {
    const now = Date.now()
    const cutoff = now - COMPLETED_DISPLAY_DURATION

    for (const [key, sync] of completedSyncs.value) {
      if (sync.completedAt < cutoff) {
        completedSyncs.value.delete(key)
      }
    }
  }

  const activeSyncs = computed<SyncProgressDisplay[]>(() => {
    // Trigger reactivity on poll tick and cache version
    pollTick.value
    cache.cacheVersion

    const syncs = cache.getActiveBulkSyncs()
    const now = Date.now()
    const currentSyncKeys = new Set<string>()

    // Build display list from active syncs
    const result: SyncProgressDisplay[] = syncs.map(({ clusterId, slotKey, progress }) => {
      currentSyncKeys.add(slotKey)

      const loaded = progress.loadedObjects
      const total = progress.totalObjects
      const hasTotal = total > 0
      const percentage = hasTotal ? Math.round((loaded / total) * 100) : 0
      const elapsedMs = now - progress.startedAt.getTime()

      // Save current state for when sync completes
      previousSyncStates.set(slotKey, {
        resourceType: progress.resourceType,
        loaded,
        total,
      })

      return {
        clusterId,
        slotKey,
        resourceType: progress.resourceType,
        loaded,
        total,
        percentage,
        elapsedMs,
        hasTotal,
        isCompleted: false,
      }
    })

    // Detect newly completed syncs
    for (const [prevKey, prevState] of previousSyncStates) {
      if (!currentSyncKeys.has(prevKey) && !completedSyncs.value.has(prevKey)) {
        // This sync just completed - save its final state
        completedSyncs.value.set(prevKey, {
          slotKey: prevKey,
          resourceType: prevState.resourceType,
          loaded: prevState.loaded,
          total: prevState.total,
          completedAt: now,
        })
        previousSyncStates.delete(prevKey)
      }
    }

    // Add recently completed syncs
    for (const [slotKey, completed] of completedSyncs.value) {
      // Don't add if still active (shouldn't happen but safety check)
      if (currentSyncKeys.has(slotKey)) continue

      result.push({
        clusterId: '',
        slotKey,
        resourceType: completed.resourceType,
        loaded: completed.loaded,
        total: completed.total,
        percentage: completed.total > 0 ? 100 : 0,
        elapsedMs: now - completed.completedAt,
        hasTotal: completed.total > 0,
        isCompleted: true,
      })
    }

    return result
  })

  const hasActiveSyncs = computed(() => activeSyncs.value.length > 0)

  const totalProgress = computed(() => {
    const syncs = activeSyncs.value
    if (syncs.length === 0) {
      return { loaded: 0, total: 0, percentage: 0, count: 0 }
    }

    const loaded = syncs.reduce((sum, s) => sum + s.loaded, 0)
    const total = syncs.reduce((sum, s) => sum + s.total, 0)
    const percentage = total > 0 ? Math.round((loaded / total) * 100) : 0

    return {
      loaded,
      total,
      percentage,
      count: syncs.length,
    }
  })

  // Watch for active syncs to control polling
  // Use cacheVersion for reactivity since getActiveBulkSyncs reads from non-reactive Map
  watch(
    () => {
      cache.cacheVersion  // Trigger on cache changes
      return cache.getActiveBulkSyncs().length > 0 || completedSyncs.value.size > 0
    },
    (hasWork) => {
      if (hasWork) {
        startPolling()
      } else {
        stopPolling()
      }
    },
    { immediate: true }
  )

  // Cleanup on unmount
  onUnmounted(() => {
    stopPolling()
  })

  return {
    activeSyncs,
    hasActiveSyncs,
    totalProgress,
  }
}

/**
 * Format sync progress for display in StatusBar
 *
 * Examples:
 * - "pods: 1,234 / 5,000 (24%)"
 * - "pods: 1.2k loaded" (when total unknown)
 * - "pods: done" (completed)
 */
export function formatSyncProgress(sync: SyncProgressDisplay): string {
  if (sync.isCompleted) {
    return `${sync.resourceType}: done`
  }
  if (sync.hasTotal) {
    return `${sync.resourceType}: ${formatCompact(sync.loaded)} / ${formatCompact(sync.total)} (${sync.percentage}%)`
  }
  return `${sync.resourceType}: ${formatCompact(sync.loaded)} loaded`
}

/**
 * Get short label for compact display
 *
 * Examples:
 * - "pods 24%"
 * - "pods 1.2k"
 * - "pods done"
 */
export function formatSyncProgressShort(sync: SyncProgressDisplay): string {
  if (sync.isCompleted) {
    return `${sync.resourceType} done`
  }
  if (sync.hasTotal) {
    return `${sync.resourceType} ${sync.percentage}%`
  }
  return `${sync.resourceType} ${formatCompact(sync.loaded)}`
}
