/**
 * clusterCache-types.ts — Types, configuration, and helpers for Cluster Cache Store.
 *
 * Contains all type definitions, configuration defaults, pure helper functions,
 * and stats interfaces used by the cluster cache store and its consumers.
 */
import type { TableDefinition, ErrorInfo, SubscriptionScopeType } from '@/services/adapters/types'

// =============================================================================
// Configuration
// =============================================================================

export interface CacheConfig {
  subscriptionIdleTTL: number  // Close subs after leaving cluster
  cacheRetentionTTL: number    // Keep data after sub close
  maxCachedClusters: number    // LRU eviction limit
  maxSlotsPerCluster: number   // LRU eviction for released ('none') slots
  releasedSlotRetentionTTL: number // Keep a released slot's data for a quick return, then drop the slot
  liveUpdateDebounceMs: number // Quiet period before flushing reactivity
  liveUpdateMaxWaitMs: number  // Max wait before forced flush under sustained load
}

export const DEFAULT_CONFIG: CacheConfig = {
  subscriptionIdleTTL: 60_000,   // 60s
  cacheRetentionTTL: 300_000,    // 5 min
  maxCachedClusters: 3,
  maxSlotsPerCluster: 20,
  releasedSlotRetentionTTL: 120_000, // 2 min
  liveUpdateDebounceMs: 250,   // 250ms quiet period
  liveUpdateMaxWaitMs: 3_000,  // 3s max wait under sustained load
}

/**
 * A slot this large after a sync is logged once. Not a cap: dropping
 * objects would make the list wrong, and the size is the cluster's.
 */
export const LARGE_SLOT_ITEMS = 10_000

// =============================================================================
// Types
// =============================================================================

export type SubscriptionStatus = 'active' | 'none'

export type ConnectionHealth = 'live' | 'reconnecting' | 'error' | null
// null = no active subscription (maps to grey dot)

/**
 * Resource with embedded metrics (used by pods)
 * This is a convenience type for typed resource views.
 */
export interface ResourceWithMetrics<T> {
  resource: T
  metrics?: {
    cpu?: string
    memory?: string
  }
}

/**
 * BulkSyncProgress tracks the progress of bulk synchronization.
 * Updated on BULK_SYNC_START and cleared on BULK_SYNC_END.
 */
export interface BulkSyncProgress {
  totalObjects: number           // Total objects expected (from server)
  loadedObjects: number          // Objects loaded so far (client-side count)
  startedAt: Date                // When sync started
  resourceType: string           // Resource type being synced (for display)
}

/**
 * ResourceSlot - holds data and subscription for a single resource type
 *
 * Data is stored as unknown[] - typing happens at View/composable level.
 * This allows supporting any K8s resource type (built-in + CRDs) without
 * code changes.
 *
 * For Table Cells API (generic views):
 * - data contains ResourceRow[] (uid + cells[])
 * - tableDefinition contains column definitions from TABLE_DEFINITION event
 *
 * For typed views:
 * - data contains KubeObject[] (full objects)
 * - tableDefinition is null
 */
export interface ResourceSlot {
  // Data (always unknown[], typing at View level)
  data: unknown[]
  lastUpdate: Date | null
  syncCompleted: boolean

  // Bulk sync state - prevents cacheVersion++ during initial sync
  // This avoids O(n²) performance on large datasets
  isBulkSyncing: boolean

  // Bulk sync progress (for UI display)
  bulkSyncProgress: BulkSyncProgress | null

  // Shadow buffer for reconciliation during bulk sync
  // Accumulates new data while old data remains visible in UI
  bulkSyncBuffer: Map<string, unknown> | null

  // Table Cells API: column definitions from TABLE_DEFINITION event
  tableDefinition: TableDefinition | null

  // Subscription management
  unsubscribe: (() => void) | null
  subscriptionStatus: SubscriptionStatus
  subscriptionClosedAt: Date | null

  // Drops a released slot after releasedSlotRetentionTTL; cancelled
  // when the slot is subscribed again
  cleanupTimer: ReturnType<typeof setTimeout> | null

  // Per-slot debounce timers for live update reactivity
  // Data mutations happen immediately; only cacheVersion bump is debounced
  versionDebounceTimer: ReturnType<typeof setTimeout> | null
  versionMaxWaitTimer: ReturnType<typeof setTimeout> | null

  // Heartbeat tracking for staleness detection
  lastHeartbeatAt: Date | null

  // Connection health state machine (event-driven, instant detection)
  connectionHealth: ConnectionHealth
  lastError: ErrorInfo | null
  reconnectingSince: Date | null   // when entered reconnecting, for timeout escape

  // Source of an all-namespaces subscription (STATE_UPDATE);
  // null until Scout reports one, and for namespaced requests
  scope: SlotScope | null

  // LRU tracking
  lastAccessedAt: Date
}

/**
 * Where an all-namespaces slot's data comes from: the whole
 * cluster, or — on Desktop, for a user with permissions in only some namespaces —
 * the listed namespaces (truncated: more are readable than served).
 */
export interface SlotScope {
  kind: SubscriptionScopeType
  namespaces: string[]
  truncated: boolean
}

/**
 * CacheEntry - holds all resource slots for a single cluster
 */
export interface CacheEntry {
  clusterId: string
  clusterName: string

  // Dynamic resource slots
  resources: Map<string, ResourceSlot>

  // Cluster-level timers for two-phase cleanup
  subscriptionCleanupTimer: ReturnType<typeof setTimeout> | null
  cacheCleanupTimer: ReturnType<typeof setTimeout> | null

  // LRU tracking
  lastAccessedAt: Date
}

// =============================================================================
// Helper Functions
// =============================================================================

/**
 * Create empty ResourceSlot with default values
 */
export function createEmptySlot(): ResourceSlot {
  return {
    data: [],
    lastUpdate: null,
    syncCompleted: false,
    isBulkSyncing: false,
    bulkSyncProgress: null,
    bulkSyncBuffer: null,
    tableDefinition: null,
    unsubscribe: null,
    subscriptionStatus: 'none',
    subscriptionClosedAt: null,
    cleanupTimer: null,
    versionDebounceTimer: null,
    versionMaxWaitTimer: null,
    lastHeartbeatAt: null,
    connectionHealth: null,
    lastError: null,
    reconnectingSince: null,
    scope: null,
    lastAccessedAt: new Date(),
  }
}

/**
 * Create empty CacheEntry for a cluster
 */
export function createEmptyEntry(clusterId: string, clusterName: string): CacheEntry {
  return {
    clusterId,
    clusterName,
    resources: new Map(),
    subscriptionCleanupTimer: null,
    cacheCleanupTimer: null,
    lastAccessedAt: new Date(),
  }
}

/** Slot has non-retryable (terminal) error — reconnect is futile. */
export function hasTerminalError(slot: ResourceSlot | null | undefined): boolean {
  return !!slot?.lastError && !slot.lastError.isRetryable
}

/** Slot is in terminal error state — must not be downgraded to reconnecting. */
export function isTerminalState(slot: ResourceSlot | null | undefined): boolean {
  return slot?.connectionHealth === 'error'
}

/**
 * Estimate memory size of an object in bytes (for stats)
 */
export function estimateMemorySize(obj: unknown): number {
  if (obj === null || obj === undefined) return 0
  try {
    const jsonSize = JSON.stringify(obj).length
    return Math.round(jsonSize * 2.4)
  } catch {
    return 0
  }
}

// Re-export for backward compat — existing importers keep working
export { formatBytes } from '@/lib/format-utils'

/**
 * Format relative time for display
 */
export function formatRelativeTime(date: Date | null): string {
  if (!date) return 'never'
  const seconds = Math.floor((Date.now() - date.getTime()) / 1000)
  if (seconds < 60) return `${seconds}s ago`
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes}m ago`
  const hours = Math.floor(minutes / 60)
  return `${hours}h ago`
}

// =============================================================================
// Stats Interfaces (used by getStats() in store)
// =============================================================================

export interface SlotStats {
  resourceType: string
  itemCount: number
  syncCompleted: boolean
  subscriptionStatus: SubscriptionStatus
  subscriptionClosedAt: Date | null
  lastUpdate: Date | null
  lastUpdateFormatted: string
  memory: number
  memoryFormatted: string
  connectionHealth: ConnectionHealth
  lastErrorCode: string | null
}

export interface ClusterStats {
  clusterId: string
  clusterName: string
  isActive: boolean
  slotCount: number
  slots: SlotStats[]
  hasSubscriptionCleanupPending: boolean
  hasCacheCleanupPending: boolean
  totalItems: number
  totalMemory: number
  totalMemoryFormatted: string
  lastAccessedAt: Date
  lastAccessedFormatted: string
}

export interface CacheStats {
  clusters: ClusterStats[]
  totalClusters: number
  maxClusters: number
  totalSlots: number
  totalItems: number
  totalMemory: number
  totalMemoryFormatted: string
  config: CacheConfig
}
