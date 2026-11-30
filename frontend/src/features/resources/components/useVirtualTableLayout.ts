/**
 * useVirtualTableLayout — Column layout, cell values, dimensions, and header checkbox.
 *
 * Extracted from VirtualTable.vue. Pure composable — no DOM manipulation.
 *
 * Responsibilities:
 * - Namespace column injection
 * - Column list computation
 * - Cell value resolution (getValue → compute → cells[cellIndex])
 * - Column width management (delegates to useColumnWidths)
 * - Header checkbox state (all/none/indeterminate)
 * - Sort indicator helpers
 * - Table width and style computations
 */

import { computed, type Ref } from 'vue'
import type { ServerColumn, ColumnType } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { CHECKBOX_COL_WIDTH, useColumnWidths } from '@/composables/useColumnWidths'
import NamespaceLinkCell from './cells/NamespaceLinkCell.vue'

// =============================================================================
// Options Interface
// =============================================================================

export interface UseVirtualTableLayoutOptions {
  propsColumns: Ref<ServerColumn[]>
  items: Ref<ResourceRow[]>
  showNamespaceColumn: Ref<boolean>
  selectedIds: Ref<Set<string>>
  sortColumnKey: Ref<string | null>
  sortDirection: Ref<'asc' | 'desc'>
  selectable: Ref<boolean>
  clusterId: Ref<string>
  resourceType: Ref<string>
  scrollRef: Ref<HTMLElement | null>
  totalSize: Ref<number>
  onSortChange: (key: string) => void
  onSelectAll: () => void
  onClearSelection: () => void
}

// =============================================================================
// Composable
// =============================================================================

export function useVirtualTableLayout(options: UseVirtualTableLayoutOptions) {
  // ---------------------------------------------------------------------------
  // Namespace Column
  // ---------------------------------------------------------------------------

  const namespaceColumn: ServerColumn = {
    key: '_namespace',
    header: 'Namespace',
    type: 'text' as ColumnType,
    priority: 0,
    cellIndex: -1,
    compute: (row: ResourceRow) => row.namespace ?? '',
    component: NamespaceLinkCell,
  }

  const columns = computed(() => {
    if (options.showNamespaceColumn.value) {
      return [namespaceColumn, ...options.propsColumns.value]
    }
    return options.propsColumns.value
  })

  // ---------------------------------------------------------------------------
  // Cell Values
  // ---------------------------------------------------------------------------

  function getCellValue(row: ResourceRow, colIdx: number): string {
    const column = columns.value[colIdx]
    if (!column) return ''

    // getValue (component columns: text value for filter/sort/display)
    if (column.getValue) return column.getValue(row)

    // Computed column (namespace, middleware computed)
    if (column.compute) return column.compute(row)

    // Custom component without getValue and no cells data — no string value
    if (column.component && column.cellIndex < 0) return ''

    // Regular column — via cellIndex
    const raw = row.cells[column.cellIndex] ?? ''
    return column.formatCell ? column.formatCell(raw) : raw
  }

  // ---------------------------------------------------------------------------
  // Column Widths
  // ---------------------------------------------------------------------------

  const columnStorageKey = computed(() => {
    if (options.clusterId.value && options.resourceType.value) {
      return `${options.clusterId.value}:${options.resourceType.value}`
    }
    return ''
  })

  /**
   * Reserved width: sum of all fixed UI columns rendered outside the data column set
   * (i.e. not tracked in useColumnWidths' columnWidths array).
   *
   * Currently: checkbox column (48px) when selectable=true.
   *
   * Future extension: add ROW_ACTIONS_COL_WIDTH and/or EXPAND_COL_WIDTH here.
   * See CHECKBOX_COL_WIDTH comment in useColumnWidths.ts for the pattern.
   * Update tests in useColumnWidths.test.ts with a new scenario.
   */
  const reservedWidth = computed(() => (options.selectable.value ? CHECKBOX_COL_WIDTH : 0))

  const {
    columnStyles,
    totalWidth,
    resizeColumn,
  } = useColumnWidths({
    columns: columns,
    items: computed(() => options.items.value),
    containerRef: options.scrollRef,
    storageKey: columnStorageKey,
    getCellValue: (item, colIdx) => getCellValue(item as ResourceRow, colIdx),
    reservedWidth,
  })

  // ---------------------------------------------------------------------------
  // Header Checkbox
  // ---------------------------------------------------------------------------

  const headerCheckboxState = computed<boolean | 'indeterminate'>(() => {
    const total = options.items.value.length
    const selected = options.selectedIds.value.size
    if (selected === 0) return false
    if (selected === total) return true
    return 'indeterminate'
  })

  function toggleHeaderCheckbox(): void {
    if (options.selectedIds.value.size > 0) {
      options.onClearSelection()
    } else {
      options.onSelectAll()
    }
  }

  // ---------------------------------------------------------------------------
  // Sort Helpers
  // ---------------------------------------------------------------------------

  function getSortIndicator(key: string): string {
    if (options.sortColumnKey.value !== key) return '↕'
    return options.sortDirection.value === 'asc' ? '↑' : '↓'
  }

  /** Emit sort change when header clicked */
  function onSortClick(column: ServerColumn): void {
    options.onSortChange(column.key)
  }

  // ---------------------------------------------------------------------------
  // Layout Computeds
  // ---------------------------------------------------------------------------

  const hasColumns = computed(() => columns.value.length > 0)

  const fullCellStyles = computed(() => {
    return columns.value.map((column, idx) => ({
      ...columnStyles.value[idx],
      textAlign: column.align ?? 'left',
    }))
  })

  const tableWidthStyle = computed(() => ({
    width: `${totalWidth.value}px`,
    '--frozen-col-width': options.showNamespaceColumn.value
      ? columnStyles.value[0]?.width ?? '120px'
      : '0px',
  }))

  const tableBodyInnerStyle = computed(() => ({
    height: `${options.totalSize.value}px`,
    position: 'relative' as const,
    width: `${totalWidth.value}px`,
  }))

  // ---------------------------------------------------------------------------
  // Return
  // ---------------------------------------------------------------------------

  return {
    columns,
    showNamespaceColumn: options.showNamespaceColumn as Ref<boolean>,
    getCellValue,
    columnStyles,
    totalWidth,
    resizeColumn,
    headerCheckboxState,
    toggleHeaderCheckbox,
    getSortIndicator,
    onSortClick,
    hasColumns,
    fullCellStyles,
    tableWidthStyle,
    tableBodyInnerStyle,
  }
}
