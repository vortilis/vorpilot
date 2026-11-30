/**
 * resourceEventHandlers.ts - Event handlers for resource subscriptions
 *
 * Contains event handlers that process incoming resource events and update
 * the cluster cache store.
 *
 * Handler Types:
 * - handleGenericEvent: Generic handler for object-based resources (legacy, unused)
 * - handleGenericCellsEvent: Handler for Table Cells API (all resources)
 *
 * All resources now use handleGenericCellsEvent with server-side formatted cells.
 */
import { useClusterCacheStore } from '@/stores/clusterCache'
import { isTerminalState, type SlotScope } from '@/stores/clusterCache-types'
import type { ResourceEvent, ResourceRow } from '@/services/adapters/types'
import { useSubscriptionDebugStore } from '@/stores/subscriptionDebugStore'
import { computePodUIStatus } from '@/config/podStatusCompute'
import { extractResourceType } from '@/lib/resourceKey'

// DEV-only: Debug store for event tracking
let _debugStore: ReturnType<typeof useSubscriptionDebugStore> | null = null

function getDebugStore() {
  if (!import.meta.env.DEV) return null
  if (!_debugStore) {
    _debugStore = useSubscriptionDebugStore()
  }
  return _debugStore
}

// HMR cleanup for debug store singleton
if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    _debugStore = null
  })
}


/**
 * Check if slotKey represents pods.
 * Handles both canonical keys ('core/v1/pods/ns:*') and
 * synthetic embedded keys ('_embedded/core/v1/pods/{ownerUid}').
 */
export function isPodSlotKey(slotKey: string): boolean {
  // Canonical key: "core/v1/pods/..." -> parts[2] === 'pods'
  // Synthetic key: "_embedded/core/v1/pods/..." -> parts[3] === 'pods'
  const parts = slotKey.split('/')
  if (parts.length >= 3 && parts[2] === 'pods') return true
  if (parts[0] === '_embedded' && parts.length >= 4 && parts[3] === 'pods') return true
  return false
}

/** Check if slotKey represents nodes (e.g., 'core/v1/nodes') */
export function isNodeSlotKey(slotKey: string): boolean {
  const parts = slotKey.split('/')
  return parts.length >= 3 && parts[2] === 'nodes'
}

/** Check if slotKey represents namespaces (e.g., 'core/v1/namespaces') */
export function isNamespaceSlotKey(slotKey: string): boolean {
  const parts = slotKey.split('/')
  return parts.length >= 3 && parts[2] === 'namespaces'
}

/** Check if slotKey represents a metrics-enriched workload
 *  (deployments, statefulsets, daemonsets).
 *  Used by handleMetricsDegraded Path 4.
 *  Note: replicasets and jobs are NOT covered by WorkloadMetricsEnricher.
 */
export function isWorkloadSlotKey(slotKey: string): boolean {
  const parts = slotKey.split('/')
  const resource = parts.length >= 3 ? parts[2] : ''
  return ['deployments', 'statefulsets', 'daemonsets'].includes(resource)
}

/**
 * Event handler function signature
 */
export type EventHandler = (
  clusterId: string,
  slotKey: string,
  event: unknown
) => void

// =============================================================================
// Metrics Event Handlers
// =============================================================================

/**
 * Handle METRICS_UPDATE event - update CPU/MEM cells for a specific pod
 *
 * METRICS_UPDATE contains only metrics data (no cells), so we need to:
 * 1. Find the row by uid (namespace/name)
 * 2. Find CPU/MEM column indices from tableDefinition
 * 3. Update only those cells
 */
function handleMetricsUpdate(
  cache: ReturnType<typeof useClusterCacheStore>,
  clusterId: string,
  slotKey: string,
  e: ResourceEvent
): void {
  // 1. Build uid from resourceNamespace/resourceName
  const uid = e.resourceNamespace
    ? `${e.resourceNamespace}/${e.resourceName}`
    : e.resourceName

  if (!uid || !e.metrics) {
/*
    if (import.meta.env.DEV) {
      console.debug('[handleMetricsUpdate] Missing uid or metrics', e)
    }
*/
    return
  }

  // 2. Get tableDefinition for column lookup
  const slot = cache.getSlotIfExists(clusterId, slotKey)
  const cols = slot?.tableDefinition?.columns
  if (!cols) return

  // 3. Find CPU/MEM column indices
  const cpuIdx = cols.findIndex(c => c.name === 'CPU')
  const memIdx = cols.findIndex(c => c.name === 'MEM')

  // No CPU/MEM columns - not a pods table or columns hidden
  if (cpuIdx === -1 && memIdx === -1) return

  // 4. Update cells
  cache.updateSlotData(clusterId, slotKey, (data) => {
    const typedData = data as ResourceRow[]
    const row = typedData.find(r => r.uid === uid)
    if (!row) return

    // Bounds check before updating
    if (cpuIdx !== -1 && cpuIdx < row.cells.length && e.metrics?.cpuUsage) {
      row.cells[cpuIdx] = e.metrics.cpuUsage
    }
    if (memIdx !== -1 && memIdx < row.cells.length && e.metrics?.memoryUsage) {
      row.cells[memIdx] = e.metrics.memoryUsage
    }
  })
/*
  if (import.meta.env.DEV) {
    console.debug('[handleMetricsUpdate]', uid, e.metrics)
  }
*/
}

/**
 * Handle METRICS_DEGRADED event - clear CPU/MEM cells for all rows
 *
 * When metrics-server becomes unavailable, Scout sends METRICS_DEGRADED.
 * We clear all CPU/MEM cells to show "-" instead of stale values.
 *
 * Four paths (all use `if`, not `else if` — non-exclusive):
 * - Path 1: clear raw CPU/MEM cells (pods, workloads with metric columns in TABLE_DEFINITION)
 * - Path 2: clear usage fields in structuredData.metrics for nodes
 *   (nodes have no raw CPU/MEM cells in TABLE_DEFINITION — data comes via enricher)
 * - Path 3: clear usage fields in structuredData.metrics for namespaces (same as Path 2).
 *   IMPORTANT: quotas must NOT be cleared — they come from ResourceQuota status (K8s API),
 *   not from metrics-server.
 * - Path 4: clear usage fields in structuredData.metrics for workloads
 *   (deployments, statefulsets, daemonsets)
 */
function handleMetricsDegraded(
  cache: ReturnType<typeof useClusterCacheStore>,
  clusterId: string,
  slotKey: string
): void {
  const slot = cache.getSlotIfExists(clusterId, slotKey)
  if (!slot) return

  const cols = slot.tableDefinition?.columns

  // Path 1: clear raw CPU/MEM cells (pods, workloads with metric columns in TABLE_DEFINITION)
  if (cols) {
    const cpuIdx = cols.findIndex(c => c.name === 'CPU')
    const memIdx = cols.findIndex(c => c.name === 'MEM')

    if (cpuIdx !== -1 || memIdx !== -1) {
      cache.updateSlotData(clusterId, slotKey, (data) => {
        const typedData = data as ResourceRow[]
        for (const row of typedData) {
          if (cpuIdx !== -1 && cpuIdx < row.cells.length) row.cells[cpuIdx] = '-'
          if (memIdx !== -1 && memIdx < row.cells.length) row.cells[memIdx] = '-'
        }
      })

      if (import.meta.env.DEV) {
        console.debug('[METRICS_DEGRADED] Cleared metrics cells for', slotKey, 'rows:', slot.data.length)
      }
    }
  }

  // Path 2: clear usage fields in structuredData.metrics for nodes.
  // Nodes have no raw CPU/MEM cells in TABLE_DEFINITION (data comes via enricher),
  // so Path 1 above does nothing. We must clear usage in structuredData directly.
  // requests/allocatable remain valid (from pod spec / node status, not metrics-server).
  if (isNodeSlotKey(slotKey)) {
    cache.updateSlotData(clusterId, slotKey, (data) => {
      const typedData = data as ResourceRow[]
      for (const row of typedData) {
        if (row.structuredData?.metrics) {
          row.structuredData.metrics.cpu_usage = '-'
          row.structuredData.metrics.memory_usage = '-'
        }
      }
    })

    if (import.meta.env.DEV) {
      console.debug('[METRICS_DEGRADED] Cleared node usage metrics for', slotKey)
    }
  }

  // Path 3: clear usage fields in structuredData.metrics for namespaces.
  // Same as nodes (Path 2): usage comes from metrics-server, requests/quotas do not.
  // IMPORTANT: do NOT clear quotas — they come from ResourceQuota status (K8s API),
  // not from metrics-server. Quotas remain valid when metrics-server is down.
  if (isNamespaceSlotKey(slotKey)) {
    cache.updateSlotData(clusterId, slotKey, (data) => {
      const typedData = data as ResourceRow[]
      for (const row of typedData) {
        if (row.structuredData?.metrics) {
          row.structuredData.metrics.cpu_usage = '-'
          row.structuredData.metrics.memory_usage = '-'
        }
      }
    })

    if (import.meta.env.DEV) {
      console.debug('[METRICS_DEGRADED] Cleared namespace usage metrics for', slotKey)
    }
  }

  // Path 4: clear usage fields in structuredData.metrics for workloads.
  // WorkloadMetricsEnricher delivers cpu_usage / memory_usage from metrics-server.
  // cpu_requests / memory_requests come from pod spec — NOT cleared (remain valid).
  // Same pattern as Path 2 (nodes) and Path 3 (namespaces).
  if (isWorkloadSlotKey(slotKey)) {
    cache.updateSlotData(clusterId, slotKey, (data) => {
      const typedData = data as ResourceRow[]
      for (const row of typedData) {
        if (row.structuredData?.metrics) {
          row.structuredData.metrics.cpu_usage = '-'
          row.structuredData.metrics.memory_usage = '-'
        }
      }
    })

    if (import.meta.env.DEV) {
      console.debug('[METRICS_DEGRADED] Cleared workload usage metrics for', slotKey)
    }
  }
}

function sameSlotScope(a: SlotScope | null, b: SlotScope): boolean {
  if (!a || a.kind !== b.kind || a.truncated !== b.truncated || a.namespaces.length !== b.namespaces.length) {
    return false
  }
  return a.namespaces.every((ns, i) => ns === b.namespaces[i])
}

// =============================================================================
// Generic Cells Event Handler (Table Cells API)
// =============================================================================

/**
 * Event handler for generic views using Table Cells API
 *
 * Transforms cells[] from ResourceEvent into ResourceRow[] for storage.
 * Used when includeTableCells=true and includeObject=false.
 */

export function handleGenericCellsEvent(
  clusterId: string,
  slotKey: string,
  event: unknown
): void {
  const cache = useClusterCacheStore()
  const e = event as ResourceEvent

  // Report event to debug store
  if (import.meta.env.DEV) {
    const debug = getDebugStore()
    if (debug) {
      const slot = cache.getSlotIfExists(clusterId, slotKey)
      const details = e.eventType === 'BULK_SYNC_END'
        ? `${slot?.bulkSyncBuffer?.size ?? slot?.data.length ?? 0} items`
        : e.resourceName || ''
      // generation=0 here - actual generation tracked via subscription in useResourceData
      debug.reportEvent(slotKey, e.eventType || 'DATA', details, 0, clusterId)
    }
  }

  if (e.eventType === 'TABLE_DEFINITION') {
    // Store column definitions
    if (e.tableDefinition) {
      cache.setSlotTableDefinition(clusterId, slotKey, e.tableDefinition)
    }
    return
  }

  if (e.eventType === 'BULK_SYNC_START') {
    // Extract total objects from bulkSyncInfo if available
    const totalObjects = e.bulkSyncInfo?.totalObjects ?? 0

    // Extract resource type from slotKey for display (e.g., "core/v1/pods/ns:*" -> "pods")
    const resourceTypeDisplay = extractResourceType(slotKey) ?? slotKey

    cache.startBulkSync(clusterId, slotKey, totalObjects, resourceTypeDisplay)
    return
  }

  if (e.eventType === 'BULK_SYNC_END') {
    cache.markSlotSyncCompleted(clusterId, slotKey)

    // Recovery transition (reconnecting → live) is handled by RECONNECTED event,
    // not here: BULK_SYNC_END only says a bulk cycle ended.
    return
  }

  if (e.eventType === 'STATE_UPDATE') {
    const slot = cache.getSlotIfExists(clusterId, slotKey)
    if (!slot) return

    // Source of an all-namespaces subscription: sent when the
    // subscription opens and whenever the readable namespaces change.
    if (e.subscriptionScope) {
      const next = {
        kind: e.subscriptionScope,
        namespaces: e.scopeNamespaces ?? [],
        truncated: e.scopeTruncated ?? false,
      }
      if (!sameSlotScope(slot.scope, next)) {
        slot.scope = next
        cache.bumpCacheVersion()
      }
    }

    if (e.subscriptionStatus === 'SUBSCRIPTION_DISCONNECTED') {
      // Guard: don't downgrade terminal 'error' state to 'reconnecting'.
      // Non-retryable errors (PERMISSION_DENIED) are terminal — only user Retry clears them.
      if (isTerminalState(slot)) return

      const prevHealth = slot.connectionHealth
      slot.connectionHealth = 'reconnecting'
      slot.lastError = {
        code: 'INFORMER_DISCONNECTED',
        message: 'Informer lost connection to Kubernetes API server',
        isRetryable: true,
      }
      if (prevHealth !== 'reconnecting') {
        slot.reconnectingSince = new Date()
        cache.bumpCacheVersion()
      }
    }
    return
  }

  if (e.eventType === 'RECONNECTED') {
    // RECONNECTED is the only reliable recovery signal from Scout.
    // Scout's OnRecovery() sends RECONNECTED only when wasInError=true,
    // then triggers recovery BULK_SYNC via resyncSignal channel.
    //
    // Why not BULK_SYNC_END? It does not mark recovery: an older Scout also
    // sent it from a periodic bulk sync, regardless of error state.
    // Why not STATE_UPDATE(LIVE)? Scout bug — StateManager state mismatch
    // causes TransitionTo(STATE_LIVE) to fail silently after recovery.
    //
    // A terminal 'error' (e.g. PERMISSION_DENIED) is cleared too: Scout sends
    // RECONNECTED only when the subscription's own source recovered or the
    // subscription moved to an informer that reads with the user's new
    // bindings — the stream is live and data follows. The client
    // never synthesizes it.
    const slot = cache.getSlotIfExists(clusterId, slotKey)
    if (slot && (slot.connectionHealth === 'reconnecting' || slot.connectionHealth === 'error')) {
      slot.connectionHealth = 'live'
      slot.lastError = null
      slot.reconnectingSince = null
      cache.bumpCacheVersion()
    }
    return
  }

  if (e.eventType === 'SUBSCRIPTION_CLOSED') {
    const slot = cache.getSlotIfExists(clusterId, slotKey)
    if (slot) {
      // Guard: don't downgrade terminal 'error' state to 'reconnecting'.
      if (isTerminalState(slot)) return

      const prevHealth = slot.connectionHealth
      slot.connectionHealth = 'reconnecting'
      slot.lastError = e.errorInfo ?? {
        code: 'SUBSCRIPTION_CLOSED',
        message: 'Server closed the subscription',
        isRetryable: true,
      }
      if (prevHealth !== 'reconnecting') {
        slot.reconnectingSince = new Date()
        cache.bumpCacheVersion()
      }
    }
    // Stream closes after this → handleStreamEnd → reconnect with backoff
    return
  }

  if (e.eventType === 'HEARTBEAT') {
    const slot = cache.getSlotIfExists(clusterId, slotKey)
    if (slot) {
      slot.lastHeartbeatAt = new Date()
      // IMPORTANT: Do NOT change connectionHealth here.
      // Heartbeat confirms gRPC stream alive, NOT informer alive.
      // 'reconnecting' state is cleared only by RECONNECTED event (recovery signal).
      // 'stale' → 'live' transition happens automatically in the computed:
      //   lastHeartbeatAt updates → stale threshold no longer met → computed returns 'live'.
      //   (detected by stalenessCheckTimestamp polling every 10s)
    }
    return
  }

  if (e.eventType === 'ERROR') {
    console.warn(`[EventHandler] ERROR event received for ${clusterId}/${slotKey}`, {
      errorInfo: e.errorInfo,
      hasSlot: !!cache.getSlotIfExists(clusterId, slotKey),
    })
    const slot = cache.getSlotIfExists(clusterId, slotKey)
    if (slot && e.errorInfo) {
      if (e.errorInfo.isRetryable) {
        // Guard: don't downgrade terminal 'error' state with retryable errors
        // (e.g., STREAM_ERROR from envoy disconnect after PERMISSION_DENIED)
        if (isTerminalState(slot)) return

        // Retryable: transition to 'reconnecting', keep stream alive
        slot.lastError = e.errorInfo
        const prevHealth = slot.connectionHealth
        slot.connectionHealth = 'reconnecting'
        if (prevHealth !== 'reconnecting') {
          slot.reconnectingSince = new Date()
          cache.bumpCacheVersion()
        }
      } else {
        // Non-retryable: set terminal error state, keep existing data.
        // Stream will close after this -> handleStreamEnd must NOT reconnect.
        // User can click Retry which calls refresh() -> forceRefreshSlot() -> subscribe().
        slot.connectionHealth = 'error'
        slot.lastError = e.errorInfo
        console.warn(`[EventHandler] NON-RETRYABLE ERROR set: connectionHealth='error', lastError=`, e.errorInfo)
        // Clear reconnectingSince to prevent staleness escape hatch from firing.
        // Without this, a prior 'reconnecting' state could leave a stale timestamp
        // that causes checkStalenessAndReconnect to force-resubscribe after 60s.
        slot.reconnectingSince = null
        cache.bumpCacheVersion()
      }
    }
    return
  }

  // Handle METRICS_UPDATE - update CPU/MEM cells without full row replacement
  if (e.eventType === 'METRICS_UPDATE') {
    handleMetricsUpdate(cache, clusterId, slotKey, e)
    return
  }
  // Handle METRICS_DEGRADED - clear CPU/MEM for all rows
  if (e.eventType === 'METRICS_DEGRADED') {
    handleMetricsDegraded(cache, clusterId, slotKey)
    return
  }

  // Handle METRICS_RESTORED - just log, bulk METRICS_UPDATE will follow
  if (e.eventType === 'METRICS_RESTORED') {
    if (import.meta.env.DEV) {
      console.debug('[METRICS_RESTORED] Awaiting bulk updates for', slotKey)
    }
    return
  }

  // Helper: find namespace from cells using TABLE_DEFINITION columns
  const getNamespaceFromCells = (cells: string[]): string => {
    const slot = cache.getSlotIfExists(clusterId, slotKey)
    const columns = slot?.tableDefinition?.columns
    if (!columns) return ''

    const nsColIdx = columns.findIndex(col => col.name.toUpperCase() === 'NAMESPACE')
    if (nsColIdx === -1) return ''

    return cells[nsColIdx] || ''
  }

  // KNOWN LIMITATION: findIndex + splice are O(n) per event. Under sustained load
  // (10-17 events/sec) this is negligible (~0.05ms/event on 10k items). Under instant
  // burst of 1000+ events, main thread blocked ~200-500ms by array mutations alone.
  // Mitigation path: deferred mutations with Set<uid>/Map<uid,row> applied on
  // cacheVersion flush.
  if (e.eventType === 'DELETED') {
    const name = e.resourceName || e.cells?.[0] || ''
    // Get namespace from cells if not provided in event
    // Filter out '<none>' which server uses for display of cluster-scoped resources
    let namespace = e.resourceNamespace || (e.cells ? getNamespaceFromCells(e.cells) : '')
    if (namespace === '<none>') {
      namespace = ''
    }
    // Composite key: namespace/name for uniqueness across namespaces
    const uid = namespace ? `${namespace}/${name}` : name
    if (!uid) return

    // During bulk sync: remove from buffer instead of live data
    const slot = cache.getSlotIfExists(clusterId, slotKey)
    if (slot?.isBulkSyncing) {
      cache.removeBulkSyncItem(clusterId, slotKey, uid)
      return
    }

    cache.updateSlotData(clusterId, slotKey, (data) => {
      const typedData = data as ResourceRow[]
      const delIdx = typedData.findIndex((r) => r.uid === uid)
      if (delIdx !== -1) {
        typedData.splice(delIdx, 1)
      }
    })
    return
  }

  // Handle data events: ADDED, MODIFIED, or events with cells but no eventType
  // Scout API sends cells without eventType during bulk sync (implied ADDED)
  const hasCells = e.cells && e.cells.length > 0
  const isDataEvent = e.eventType === 'ADDED' || e.eventType === 'MODIFIED' || (!e.eventType && hasCells)

  if (isDataEvent && hasCells) {
    const name = e.resourceName || e.cells![0] || ''
    // Get namespace from cells if not provided in event
    // Filter out '<none>' which server uses for display of cluster-scoped resources
    let namespace = e.resourceNamespace || getNamespaceFromCells(e.cells!)
    if (namespace === '<none>') {
      namespace = ''
    }

    // Composite key: namespace/name for uniqueness across namespaces
    const uid = namespace ? `${namespace}/${name}` : name

    if (!uid) {
      console.warn(`[handleGenericCellsEvent] Skipping event without identifier`, e)
      return
    }

    // Parse creationTimestamp from ISO string to Date
    let creationTimestamp: Date | undefined
    if (e.creationTimestamp) {
      creationTimestamp = new Date(e.creationTimestamp)
    }

    const row: ResourceRow = {
      uid,
      name,
      namespace: namespace || undefined,
      cells: e.cells!,
      // Table-only mode: include structured data from Scout API
      structuredData: e.structuredData,
      creationTimestamp,
    }

    // Compute UI status for pods (covers both bulk sync and normal paths)
    // Debug: use console.debug('[PodUIStatus]', name, row.uiStatus, row.uiColor) after this block
    if (isPodSlotKey(slotKey) && row.structuredData) {
      const { uiStatus, uiColor } = computePodUIStatus(row.structuredData)
      row.uiStatus = uiStatus
      row.uiColor = uiColor
    }

    // Workload row color: muted/warning/error/success based on ready state
    // Always reassign (analogous to pods) to clear stale color on transitions.
    const resourceType = extractResourceType(slotKey)
    if (resourceType && WORKLOAD_ROW_COLOR_RESOURCES.has(resourceType)) {
      row.uiColor = computeWorkloadRowColor(resourceType, row, cache, clusterId, slotKey)
    }

    // Extract containers+images for QuickInfoBar (all workloads including cronjobs)
    if (resourceType && WORKLOAD_CONTAINER_RESOURCES.has(resourceType)) {
      row.workloadContainers = extractWorkloadContainers(row, cache, clusterId, slotKey)
    }

    // During bulk sync: accumulate in shadow buffer
    const slot = cache.getSlotIfExists(clusterId, slotKey)
    if (slot?.isBulkSyncing) {
      cache.addBulkSyncItem(clusterId, slotKey, uid, row)
      return
    }

    // Normal path: update live data with dedup
    cache.updateSlotData(clusterId, slotKey, (data) => {
      const typedData = data as ResourceRow[]
      const existsIdx = typedData.findIndex((r) => r.uid === row.uid)
      if (existsIdx === -1) {
        typedData.push(row)
      } else {
        typedData[existsIdx] = row
      }
    })
  }
}

// =============================================================================
// Workload Row Color
// =============================================================================

import type { PodUIColor } from '@/services/adapters/types'
import { computeReadyRatioColor, computeReadyCountColor, computeJobStatusColor } from '@/config/workloadStatusCompute'

const WORKLOAD_ROW_COLOR_RESOURCES = new Set([
  'deployments', 'statefulsets', 'daemonsets', 'replicasets', 'jobs',
])

/**
 * Determine row color for workload resources based on their status.
 * Returns full PodUIColor spectrum (error/warning/success/muted/info) or undefined.
 * Delegates to existing functions in workloadStatusCompute.ts.
 */
function computeWorkloadRowColor(
  resourceType: string,
  row: ResourceRow,
  cache: ReturnType<typeof useClusterCacheStore>,
  clusterId: string,
  slotKey: string,
): PodUIColor | undefined {
  const cols = cache.getSlotIfExists(clusterId, slotKey)?.tableDefinition?.columns
  if (!cols) return undefined

  if (resourceType === 'deployments' || resourceType === 'statefulsets') {
    const readyIdx = cols.findIndex(c => c.name === 'READY')
    if (readyIdx === -1) return undefined
    return computeReadyRatioColor(row.cells[readyIdx] ?? '') ?? undefined
  }

  if (resourceType === 'daemonsets' || resourceType === 'replicasets') {
    const desiredIdx = cols.findIndex(c => c.name === 'DESIRED')
    const readyIdx = cols.findIndex(c => c.name === 'READY')
    if (desiredIdx === -1 || readyIdx === -1) return undefined
    return computeReadyCountColor(row.cells[desiredIdx] ?? '', row.cells[readyIdx] ?? '') ?? undefined
  }

  if (resourceType === 'jobs') {
    const statusIdx = cols.findIndex(c => c.name === 'STATUS')
    if (statusIdx === -1) return undefined
    return computeJobStatusColor(row.cells[statusIdx] ?? '') ?? undefined
  }

  return undefined
}

// =============================================================================
// Workload Container Extraction (for QuickInfoBar)
// =============================================================================

const WORKLOAD_CONTAINER_RESOURCES = new Set([
  ...WORKLOAD_ROW_COLOR_RESOURCES, 'cronjobs',
])

/**
 * Extract container names + images from hidden CONTAINERS/IMAGES columns.
 * Returns array of {name, image} or undefined if columns not found.
 */
function extractWorkloadContainers(
  row: ResourceRow,
  cache: ReturnType<typeof useClusterCacheStore>,
  clusterId: string,
  slotKey: string,
): Array<{ name: string; image: string }> | undefined {
  const cols = cache.getSlotIfExists(clusterId, slotKey)?.tableDefinition?.columns
  if (!cols) return undefined

  const containersIdx = cols.findIndex(c => c.name === 'CONTAINERS')
  const imagesIdx = cols.findIndex(c => c.name === 'IMAGES')
  if (containersIdx === -1 || imagesIdx === -1) return undefined

  const containersRaw = row.cells[containersIdx] ?? ''
  const imagesRaw = row.cells[imagesIdx] ?? ''
  if (!containersRaw || containersRaw === '<none>' || containersRaw === '-') return undefined

  const names = containersRaw.split(',').map(s => s.trim()).filter(Boolean)
  const images = imagesRaw.split(',').map(s => s.trim()).filter(Boolean)
  if (names.length === 0) return undefined

  const len = Math.min(names.length, images.length)
  const result: Array<{ name: string; image: string }> = []
  for (let i = 0; i < len; i++) {
    result.push({ name: names[i], image: images[i] })
  }
  return result.length > 0 ? result : undefined
}

// =============================================================================
// Handler Registry
// =============================================================================

/**
 * Event handler type identifier
 *
 * All resources use 'genericCells' handler (Table Cells API).
 */
export type EventHandlerType = 'genericCells'

/**
 * Get event handler by type identifier
 *
 * @param _handlerType - Handler type (only 'genericCells' supported)
 * @returns Event handler function
 */
export function getEventHandlerByType(_handlerType: EventHandlerType): EventHandler {
  return handleGenericCellsEvent
}
