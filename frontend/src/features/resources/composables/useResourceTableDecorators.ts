/**
 * useResourceTableDecorators — Row/cell decoration and status display for ResourceTable.
 *
 * Extracted from ResourceTable.vue. Handles:
 * - Row CSS classes based on port-forward status and pod UI color
 * - Cell tooltips for port-forward IP/ports columns
 * - Streaming status, connection tooltip, last update formatting
 * - Footer item count text (filtered vs total)
 */

import { computed, type Ref, type ComputedRef } from 'vue'
import type { ResourceRow } from '@/services/adapters/types'
import type { ServerColumn } from '@/config/columnTypes'
import {
  usePortForwardStore,
  type PortForwardSession,
  type SessionStatus,
} from '@/stores/portForwardStore'
import { degradedConnectionText } from '@/lib/remoteClusterStatus'

// =============================================================================
// Options Interface
// =============================================================================

export interface UseResourceTableDecoratorsOptions {
  resourceType: Ref<string>
  clusterId: Ref<string>
  status: Ref<'loading' | 'streaming' | 'cached' | 'updating'>
  connectionHealth: Ref<'live' | 'reconnecting' | 'error' | 'stale' | 'needs-auth' | 'unreachable' | 'degraded'>
  /** "Degraded · <reason>" while connectionHealth is 'degraded' */
  degradedSummary?: Ref<string | undefined>
  connectionError: Ref<{ code: string; message: string; isRetryable: boolean } | null | undefined>
  lastUpdate: Ref<Date | null | undefined>
  sortedFilteredItems: Ref<ResourceRow[]>
  totalItemCount: Ref<number>
  /** Visible columns for cell value lookup (from useResourceTableData.visibleColumns) */
  columns: Ref<ServerColumn[]> | ComputedRef<ServerColumn[]>
}

// =============================================================================
// Return Interface
// =============================================================================

export interface UseResourceTableDecoratorsReturn {
  getRowClass: (row: ResourceRow) => string | undefined
  getCellTitle: (row: ResourceRow, columnKey: string) => string | undefined
  isStreaming: ComputedRef<boolean>
  connectionTooltip: ComputedRef<string>
  formattedLastUpdate: ComputedRef<string | null>
  itemCountText: ComputedRef<string>
}

// =============================================================================
// Composable
// =============================================================================

export function useResourceTableDecorators(options: UseResourceTableDecoratorsOptions): UseResourceTableDecoratorsReturn {
  const portForwardStore = usePortForwardStore()

  // ---------------------------------------------------------------------------
  // Row / Cell Decorators
  // ---------------------------------------------------------------------------

  /**
   * Get CSS class for row based on port-forward status and pod UI status.
   * Returns combined classes for PF sessions and pod status colors.
   */
  function getRowClass(row: ResourceRow): string | undefined {
    const classes: string[] = []
    const ns = row.namespace ?? ''

    // Port-forward status classes
    let pfStatus: SessionStatus | null = null
    if (options.resourceType.value === 'pods') {
      pfStatus = portForwardStore.getPodPfStatus(options.clusterId.value, ns, row.name)
    } else if (options.resourceType.value === 'services') {
      pfStatus = portForwardStore.getServicePfStatus(options.clusterId.value, ns, row.name)
    }

    if (pfStatus === 'active' || pfStatus === 'attached') classes.push('pf-active')
    else if (pfStatus === 'unhealthy') classes.push('pf-unhealthy')
    else if (pfStatus === 'connecting' || pfStatus === 'pending-helper' || pfStatus === 'closing') classes.push('pf-connecting')

    // Pod UI status color classes
    if (options.resourceType.value === 'pods' && row.uiColor) {
      classes.push(`pod-status-${row.uiColor}`)
    }

    // Workload status classes (muted/warning/error/success/info)
    if (options.resourceType.value !== 'pods' && row.uiColor) {
      classes.push(`wl-${row.uiColor}`)
    }

    return classes.length > 0 ? classes.join(' ') : undefined
  }

  /** Truncation threshold — cells longer than this get a title tooltip */
  const TRUNCATION_THRESHOLD = 40

  /**
   * Get tooltip for cell based on port-forward status or truncated content.
   * Port-forward tooltips take priority over truncation tooltips.
   */
  function getCellTitle(row: ResourceRow, columnKey: string): string | undefined {
    // Port-forward tooltips (existing logic — takes priority)
    if (['ip', 'pod_ip', 'cluster_ip', 'ports'].includes(columnKey)) {
      let session: PortForwardSession | undefined
      const ns = row.namespace ?? ''

      if (options.resourceType.value === 'pods') {
        session = portForwardStore.getSessionForPod(options.clusterId.value, ns, row.name)
      } else if (options.resourceType.value === 'services') {
        session = portForwardStore.getSessionForService(options.clusterId.value, ns, row.name)
      }

      if (session) {
        if (session.status === 'active' || session.status === 'attached') {
          return `Port Forward: localhost:${session.localPort} → ${session.targetPort}`
        }
        if (session.status === 'unhealthy') {
          return `Port Forward unhealthy: ${session.healthError || 'Connection lost'}`
        }
        if (session.status === 'connecting') {
          return `Port Forward connecting: localhost:${session.localPort} → ${session.targetPort}`
        }
        if (session.status === 'pending-helper') {
          return 'Port Forward waiting for the helper'
        }
        if (session.status === 'closing') {
          return 'Port Forward closing'
        }
      }
    }

    // Truncation tooltip: show full value for likely-truncated cells
    if (columnKey === 'namespace') {
      // Namespace column is synthetic (not in visibleColumns), value from row.namespace
      const ns = row.namespace ?? ''
      return ns.length > TRUNCATION_THRESHOLD ? ns : undefined
    }

    const cols = options.columns.value
    const column = cols.find(c => c.key === columnKey)
    if (!column || column.cellIndex < 0) return undefined

    const cellValue = row.cells[column.cellIndex] ?? ''
    return cellValue.length > TRUNCATION_THRESHOLD ? cellValue : undefined
  }

  // ---------------------------------------------------------------------------
  // Status Display
  // ---------------------------------------------------------------------------

  const isStreaming = computed(() => options.status.value === 'streaming')

  const connectionTooltip = computed(() => {
    // Health states take priority (may occur during bulk sync when !isStreaming)
    switch (options.connectionHealth.value) {
      case 'reconnecting':
        return `Reconnecting: ${options.connectionError.value?.code ?? 'unknown'} — ${options.connectionError.value?.message ?? ''}`
      case 'error':
        return `Error: ${options.connectionError.value?.code ?? 'unknown'} — ${options.connectionError.value?.message ?? ''}`
      case 'stale':
        return 'No heartbeat — connection may be lost'
      case 'unreachable':                                   // authoritative cluster-status
        return 'Cluster unreachable — data is frozen'
      case 'needs-auth':                                    // fixed copy
        return 'Cluster needs sign-in — data is frozen'
      case 'degraded':                                      // remote connection, recoverable
        return degradedConnectionText(options.degradedSummary?.value)
      default:
        return isStreaming.value ? 'Streaming' : 'Cached'
    }
  })

  const formattedLastUpdate = computed(() => {
    if (!options.lastUpdate.value) return null
    return options.lastUpdate.value.toLocaleTimeString('en-GB', {
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
    })
  })

  // Footer count: "xxx items" or "xxx items of yyy" when filtered
  const itemCountText = computed(() => {
    const filtered = options.sortedFilteredItems.value.length
    const total = options.totalItemCount.value
    if (filtered === total) {
      return `${filtered} items`
    }
    return `${filtered} items  (${total} total)`
  })

  // ---------------------------------------------------------------------------
  // Return
  // ---------------------------------------------------------------------------

  return {
    getRowClass,
    getCellTitle,
    isStreaming,
    connectionTooltip,
    formattedLastUpdate,
    itemCountText,
  }
}
