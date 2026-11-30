/**
 * useTableColumns - Reactive columns from TABLE_DEFINITION
 *
 * Composable for working with server-side column definitions.
 * Converts PrinterColumn[] from TABLE_DEFINITION event to ServerColumn[]
 * for use in VirtualTable.
 *
 * Usage:
 * ```typescript
 * const { slotKey } = useResourceData()
 * const { columns, defaultColumns, isReady } = useTableColumns(clusterId, slotKey)
 *
 * // columns - all columns
 * // defaultColumns - columns with priority=0 (always visible)
 * // wideColumns - columns with priority>0 (wide mode only)
 * // isReady - true when TABLE_DEFINITION received
 * ```
 */
import { computed, type Ref, type ComputedRef } from 'vue'
import { useClusterCacheStore } from '@/stores/clusterCache'
import {
  toServerColumns,
  filterColumnsByPriority,
  type ServerColumn,
} from '@/config/columnTypes'
import { getMiddleware } from '@/config/middleware'
import { applyMiddleware } from '@/config/middleware/apply'

/**
 * Return type for useTableColumns
 */
export interface UseTableColumnsReturn {
  /** All columns from TABLE_DEFINITION */
  columns: ComputedRef<ServerColumn[]>

  /** Columns with priority=0 (always visible) */
  defaultColumns: ComputedRef<ServerColumn[]>

  /** Columns with priority>0 (wide mode only) */
  wideColumns: ComputedRef<ServerColumn[]>

  /** Whether TABLE_DEFINITION has been received */
  isReady: ComputedRef<boolean>
}

/**
 * Reactive table columns from cache slot
 *
 * @param clusterId - Reactive cluster ID
 * @param slotKey - Reactive slot key (from useResourceData)
 * @returns Reactive columns and helpers
 */
export function useTableColumns(
  clusterId: Ref<string | null | undefined> | ComputedRef<string | null | undefined>,
  slotKey: Ref<string | null | undefined> | ComputedRef<string | null | undefined>,
  resourceType?: Ref<string | null | undefined> | ComputedRef<string | null | undefined>
): UseTableColumnsReturn {
  const cache = useClusterCacheStore()

  // All columns (converted from PrinterColumn[])
  const columns = computed<ServerColumn[]>(() => {
    // Trigger reactivity on cache changes
    cache.cacheVersion

    const cid = clusterId.value
    const key = slotKey.value
    if (!cid || !key) return []

    const tableDefinition = cache.getSlotTableDefinition(cid, key)
    if (!tableDefinition?.columns) return []

    let cols = toServerColumns(tableDefinition.columns)

    // Apply middleware (global + resource-specific)
    const rt = resourceType?.value
    if (rt) {
      cols = applyMiddleware(cols, getMiddleware(rt))
    }

    return cols
  })

  // Default columns (priority=0, always visible)
  const defaultColumns = computed<ServerColumn[]>(() => {
    return filterColumnsByPriority(columns.value, false)
  })

  // Wide columns (priority>0, visible in wide mode)
  const wideColumns = computed<ServerColumn[]>(() => {
    return columns.value.filter(c => c.priority > 0)
  })

  // Ready when we have columns
  const isReady = computed<boolean>(() => {
    return columns.value.length > 0
  })

  return {
    columns,
    defaultColumns,
    wideColumns,
    isReady,
  }
}
