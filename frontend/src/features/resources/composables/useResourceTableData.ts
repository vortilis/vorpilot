/**
 * useResourceTableData — Data pipeline for ResourceTable.
 *
 * Extracted from ResourceTable.vue. Handles:
 * - Namespace + text filtering (with advanced syntax: AND, OR, NOT, column:value)
 * - Sorting (user-selected column or default namespace+name)
 * - Column filtering, ordering (useColumnOrder), and visibility (useColumnVisibility)
 * - Column reorder with hidden column position preservation
 */

import { computed, ref, shallowRef, watch, type Ref, type ComputedRef, type ShallowRef } from 'vue'
import { watchThrottled } from '@vueuse/core'
import type { ResourceRow } from '@/services/adapters/types'
import type { ServerColumn } from '@/config/columnTypes'
import { parseFilter, matchFilter } from '@/lib/filterParser'
import { useColumnOrder } from '@/composables/useColumnOrder'
import { useColumnVisibility, type ColumnVisibilityItem } from '@/composables/useColumnVisibility'

// =============================================================================
// Options Interface
// =============================================================================

export interface UseResourceTableDataOptions {
  items: Ref<ResourceRow[]>
  columns: Ref<ServerColumn[]>
  resourceType: Ref<string>
  isClusterScoped: Ref<boolean>
  namespace: Ref<string | null>
  filterText: Ref<string>
  enableFiltering: Ref<boolean>
  hideColumns?: string[]
  /** Items per page. 0 or undefined = no pagination (show all). */
  pageSize?: Ref<number>
}

// =============================================================================
// Return Interface
// =============================================================================

export interface UseResourceTableDataReturn {
  sortedFilteredItems: ComputedRef<ResourceRow[]>
  visibleColumns: ComputedRef<ServerColumn[]>
  /** Every column in the table's order, hidden ones included (CSV export). */
  allColumns: ComputedRef<ServerColumn[]>
  showNamespaceColumn: ComputedRef<boolean>
  sortColumnKey: Ref<string | null>
  sortDirection: Ref<'asc' | 'desc'>
  handleSortChange: (key: string) => void
  handleColumnReorder: (keys: string[]) => void
  columnMenuItems: ComputedRef<ColumnVisibilityItem[]>
  toggleColumn: (key: string) => void
  resetVisibility: () => void
  /** Items for current page, throttled for live stream updates */
  paginatedItems: ShallowRef<ResourceRow[]>
  /** Current page (0-based) */
  page: Ref<number>
  /** Total number of pages */
  totalPages: ComputedRef<number>
  /** Total filtered item count (before pagination) */
  totalFilteredCount: ComputedRef<number>
  /** Navigate to next page */
  nextPage: () => void
  /** Navigate to previous page */
  prevPage: () => void
  /** Navigate to specific page */
  goToPage: (p: number) => void
  /** Whether pagination is active */
  isPaginated: ComputedRef<boolean>
  /** Suppress auto-reset of page during state restore */
  suppressAutoReset: (suppress: boolean) => void
}

// =============================================================================
// Composable
// =============================================================================

export function useResourceTableData(options: UseResourceTableDataOptions): UseResourceTableDataReturn {
  // ---------------------------------------------------------------------------
  // Filtering
  // ---------------------------------------------------------------------------

  const filteredItems = computed(() => {
    if (!options.enableFiltering.value) return options.items.value

    let result = options.items.value

    // Namespace filter (skip for cluster-scoped)
    const ns = options.namespace.value
    if (ns && !options.isClusterScoped.value) {
      result = result.filter(row => row.namespace === ns)
    }

    // Text filter with advanced syntax (AND, OR, NOT, column:value)
    const query = options.filterText.value.trim()
    if (query) {
      const parsed = parseFilter(query)
      if (parsed.ast) {
        result = result.filter(row =>
          matchFilter(parsed, { cells: row.cells, namespace: row.namespace }, options.columns.value,
            (colIdx) => {
              const col = options.columns.value[colIdx]
              if (!col) return ''
              if (col.getValue) return col.getValue(row)
              if (col.compute) return col.compute(row)
              if (col.component && col.cellIndex < 0) return ''
              const raw = row.cells[col.cellIndex] ?? ''
              return col.formatCell ? col.formatCell(raw) : raw
            }
          )
        )
      }
    }

    return result
  })

  // ---------------------------------------------------------------------------
  // Sorting
  // ---------------------------------------------------------------------------

  /** Show namespace column when not cluster-scoped, no namespace selected, and not hidden */
  const showNamespaceColumn = computed(() => {
    if (options.hideColumns?.includes('_namespace')) return false
    return !options.isClusterScoped.value && options.namespace.value === null
  })

  /** Current sort column key (null = use default sort) */
  const sortColumnKey = ref<string | null>(null)

  /** Current sort direction */
  const sortDirection = ref<'asc' | 'desc'>('asc')

  /**
   * Compare two cell values for sorting.
   * Handles null/undefined (pushed to end) and type-aware comparison.
   */
  function compareValues(
    aVal: string | number | null | undefined,
    bVal: string | number | null | undefined
  ): number {
    if (aVal == null && bVal == null) return 0
    if (aVal == null) return 1
    if (bVal == null) return -1

    if (typeof aVal === 'number' && typeof bVal === 'number') {
      return aVal - bVal
    }
    return String(aVal).localeCompare(String(bVal), undefined, { sensitivity: 'base' })
  }

  /**
   * Get sort value for a column directly (no index offset).
   * Priority: sortValue → getValue → compute → component('') → cells[cellIndex]
   */
  function getSortValueForColumn(row: ResourceRow, column: ServerColumn): string | number | null {
    if (column.sortValue) return column.sortValue(row)
    if (column.getValue) return column.getValue(row)
    if (column.compute) return column.compute(row)
    if (column.component && column.cellIndex < 0) return ''
    const raw = row.cells[column.cellIndex] ?? ''
    return column.formatCell ? column.formatCell(raw) : raw
  }

  /**
   * Sorted and filtered items.
   * - If sortColumnKey is set: sort by that column key
   * - Otherwise: default sort by namespace (if shown) then name
   */
  const sortedFilteredItems = computed<ResourceRow[]>(() => {
    const items = filteredItems.value
    if (items.length === 0) return items

    // User-selected sort column (by key)
    if (sortColumnKey.value !== null) {
      const direction = sortDirection.value

      // Special case: namespace sort (not in visibleColumns)
      if (sortColumnKey.value === '_namespace') {
        return [...items].sort((a, b) => {
          const result = compareValues(a.namespace ?? '', b.namespace ?? '')
          return direction === 'asc' ? result : -result
        })
      }

      const sortCol = visibleColumns.value.find(c => c.key === sortColumnKey.value)
      if (sortCol) {
        return [...items].sort((a, b) => {
          const result = compareValues(getSortValueForColumn(a, sortCol), getSortValueForColumn(b, sortCol))
          return direction === 'asc' ? result : -result
        })
      }
    }

    // Default sort: namespace + name (direct row properties, order-independent)
    if (showNamespaceColumn.value) {
      return [...items].sort((a, b) => {
        const ns = compareValues(a.namespace ?? '', b.namespace ?? '')
        if (ns !== 0) return ns
        return compareValues(a.name, b.name)
      })
    }

    // Default sort: name only
    return [...items].sort((a, b) => compareValues(a.name, b.name))
  })

  /** Handle sort change from VirtualTable header click */
  function handleSortChange(columnKey: string): void {
    if (sortColumnKey.value === columnKey) {
      sortDirection.value = sortDirection.value === 'asc' ? 'desc' : 'asc'
    } else {
      sortColumnKey.value = columnKey
      sortDirection.value = 'asc'
    }
  }

  // ---------------------------------------------------------------------------
  // Pagination
  // ---------------------------------------------------------------------------

  const page = ref(0)
  const effectivePageSize = computed(() => options.pageSize?.value ?? 0)
  const isPaginated = computed(() => effectivePageSize.value > 0)

  const totalFilteredCount = computed(() => sortedFilteredItems.value.length)

  const totalPages = computed(() => {
    if (!isPaginated.value) return 1
    return Math.max(1, Math.ceil(totalFilteredCount.value / effectivePageSize.value))
  })

  /** Internal source computed -- not exported. watchThrottled observes this. */
  const _paginatedItemsSource = computed<ResourceRow[]>(() => {
    if (!isPaginated.value) return sortedFilteredItems.value
    const size = effectivePageSize.value
    const start = page.value * size
    return sortedFilteredItems.value.slice(start, start + size)
  })

  /** Throttle interval for live stream updates (ms) */
  const THROTTLE_MS = 1000

  /**
   * Throttled output: updated at most once per THROTTLE_MS during live streams.
   * shallowRef because we replace the entire array reference, never mutate.
   * User actions (page/filter/sort/pageSize) call _flushThrottled() to bypass.
   */
  const paginatedItems = shallowRef<ResourceRow[]>(_paginatedItemsSource.value)

  watchThrottled(
    _paginatedItemsSource,
    (newItems) => {
      paginatedItems.value = newItems
    },
    { throttle: THROTTLE_MS, leading: true, trailing: true },
  )

  /**
   * Immediately sync paginatedItems to the computed source, bypassing throttle.
   * Called on user-initiated actions (page change, filter, sort, pageSize)
   * so the UI responds instantly instead of waiting up to THROTTLE_MS.
   */
  function _flushThrottled(): void {
    paginatedItems.value = _paginatedItemsSource.value
  }

  function nextPage(): void {
    if (page.value < totalPages.value - 1) {
      page.value++
      _flushThrottled()
    }
  }

  function prevPage(): void {
    if (page.value > 0) {
      page.value--
      _flushThrottled()
    }
  }

  function goToPage(p: number): void {
    page.value = Math.max(0, Math.min(p, totalPages.value - 1))
    _flushThrottled()
  }

  // Auto-reset page to 0 when filter, sort, or page size changes.
  // The suppress guard prevents restoreTableState from being overridden:
  // restore sets sort/filter/pageSize (triggering this watcher) then sets
  // page — but the deferred watcher would zero it out. Callers must wrap
  // the restore sequence with suppressAutoReset(true/false).
  let _suppressAutoReset = false

  function suppressAutoReset(suppress: boolean): void {
    _suppressAutoReset = suppress
    // When re-enabling auto-reset (end of state restore), flush the throttled
    // output so the restored page is immediately visible.
    if (!suppress) {
      _flushThrottled()
    }
  }

  watch(
    [
      () => options.filterText.value,
      () => options.namespace.value,
      sortColumnKey,
      sortDirection,
      effectivePageSize,
    ],
    () => {
      if (_suppressAutoReset) return
      page.value = 0
      _flushThrottled()
    },
  )

  // Auto-rollback: if current page is beyond totalPages (items deleted/filtered),
  // snap back to last valid page. This handles live K8s updates.
  watch(totalPages, (newTotal) => {
    if (page.value >= newTotal) {
      page.value = Math.max(0, newTotal - 1)
      _flushThrottled()
    }
  })

  // ---------------------------------------------------------------------------
  // Column Filtering, Ordering, Visibility
  // ---------------------------------------------------------------------------

  /**
   * Columns to hide for cluster-scoped resources.
   * Scout API may include NAMESPACE column with <none> values - we filter it out.
   */
  const hiddenColumnsForClusterScoped = ['namespace']

  const filteredColumns = computed(() => {
    return options.columns.value.filter(col => {
      if (options.isClusterScoped.value && hiddenColumnsForClusterScoped.includes(col.key.toLowerCase())) {
        return false
      }
      if (options.hideColumns?.includes(col.key)) {
        return false
      }
      return true
    })
  })

  // Reorder first: maintains order for ALL columns (including hidden ones)
  const columnOrderKey = computed(() => options.resourceType.value)
  const { reorderedColumns, updateOrder } = useColumnOrder(
    filteredColumns,
    columnOrderKey,
    ['name']
  )

  // Visibility second: filters reordered columns, menu shows in visual order
  const {
    visibleColumns,
    menuItems: columnMenuItems,
    toggleColumn,
    resetVisibility,
  } = useColumnVisibility(reorderedColumns, columnOrderKey, ['name'])

  /** Handle column reorder from VirtualTable DnD — preserve hidden column positions */
  function handleColumnReorder(newVisibleKeys: string[]): void {
    const currentFullOrder = reorderedColumns.value
      .filter(c => c.key !== 'name')
      .map(c => c.key)

    const visibleSet = new Set(newVisibleKeys)
    const result: string[] = []
    let vi = 0

    for (const key of currentFullOrder) {
      if (visibleSet.has(key)) {
        result.push(newVisibleKeys[vi++])
      } else {
        result.push(key)
      }
    }

    updateOrder(result)
  }

  // ---------------------------------------------------------------------------
  // Return
  // ---------------------------------------------------------------------------

  return {
    sortedFilteredItems,
    visibleColumns,
    allColumns: reorderedColumns,
    showNamespaceColumn,
    sortColumnKey,
    sortDirection,
    handleSortChange,
    handleColumnReorder,
    columnMenuItems,
    toggleColumn,
    resetVisibility,
    paginatedItems,
    page,
    totalPages,
    totalFilteredCount,
    nextPage,
    prevPage,
    goToPage,
    isPaginated,
    suppressAutoReset,
  }
}
