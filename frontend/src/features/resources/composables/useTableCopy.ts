/**
 * useTableCopy — Copy logic for resource table cells and rows.
 *
 * Provides:
 * - copyCellValue: copy a single cell value by row UID + column index
 * - copyRowAsJson: copy a single row as JSON object
 * - copyFocusedOrSelected: copy focused row or all selected rows as JSON
 * - csvTable / copyAsCsv: the selected rows, or every row the filters keep
 *   (all pages, not just the shown one), with every column — hidden ones
 *   too — as CSV (lib/tableCsv.ts)
 *
 * Uses copyToClipboard from utils/clipboard.ts.
 * Column headers from ServerColumn[].header for JSON keys and CSV headers.
 */

import type { Ref, ComputedRef } from 'vue'
import type { ResourceRow } from '@/services/adapters/types'
import type { ServerColumn } from '@/config/columnTypes'
import { copyToClipboard } from '@/utils/clipboard'
import { toCsv } from '@/lib/tableCsv'

export interface UseTableCopyOptions {
  /** All visible columns (from useResourceTableData.visibleColumns) */
  columns: Ref<ServerColumn[]> | ComputedRef<ServerColumn[]>
  /** Sorted/filtered items currently displayed */
  items: Ref<ResourceRow[]> | ComputedRef<ResourceRow[]>
  /** Set of selected row UIDs */
  selectedIds: Ref<Set<string>>
  /** Currently focused row uid (null = none) */
  focusedUid: Ref<string | null>
  /** Whether namespace column is shown (from useResourceTableData.showNamespaceColumn) */
  showNamespaceColumn: ComputedRef<boolean>
  /** CSV: every column in the table's order, hidden ones included. */
  allColumns?: Ref<ServerColumn[]> | ComputedRef<ServerColumn[]>
  /** CSV: every row the filters keep, all pages, in the table's sort. */
  allItems?: Ref<ResourceRow[]> | ComputedRef<ResourceRow[]>
  /** CSV: the resource is namespaced, so a Namespace column leads. */
  namespaced?: Ref<boolean> | ComputedRef<boolean>
}

/**
 * A column CSV can carry: one with a text value. A column drawn only by a
 * component (no cell, no getter) has nothing to write.
 */
function hasTextValue(column: ServerColumn): boolean {
  return !!column.getValue || !!column.compute || column.cellIndex >= 0
}

/**
 * The age column: its cell is a relative string Scout computed when the row
 * was read ("4d"), which goes stale while the table shows a live age. CSV
 * writes the creation time instead, as an absolute value ("Created").
 */
function isAgeColumn(column: ServerColumn): boolean {
  return column.key === 'age'
}

/**
 * Resolve cell value from a column, respecting cellIndex, compute, and getValue.
 * Mirrors getCellValue() from useVirtualTableLayout.ts but works standalone.
 */
function resolveColumnValue(row: ResourceRow, column: ServerColumn): string {
  if (column.getValue) return column.getValue(row)
  if (column.compute) return column.compute(row)
  if (column.cellIndex < 0) return ''
  const raw = row.cells[column.cellIndex] ?? ''
  return column.formatCell ? column.formatCell(raw) : raw
}

/**
 * Convert a ResourceRow to a plain object using column headers as keys.
 * Namespace column (if shown) is included via row.namespace, not cells array.
 * Uses column.cellIndex for correct mapping regardless of column order/visibility.
 */
function rowToJson(
  row: ResourceRow,
  columns: ServerColumn[],
  showNamespace: boolean
): Record<string, string> {
  const obj: Record<string, string> = {}

  if (showNamespace) {
    obj['Namespace'] = row.namespace ?? ''
  }

  for (let i = 0; i < columns.length; i++) {
    obj[columns[i].header] = resolveColumnValue(row, columns[i])
  }
  return obj
}

export function useTableCopy(options: UseTableCopyOptions) {
  const { columns, items, selectedIds, focusedUid, showNamespaceColumn } = options

  /**
   * Copy a single cell value to clipboard.
   * @param rowUid - UID of the row
   * @param columnIndex - Index into the visible columns (0-based, excluding checkbox but including namespace if shown)
   */
  async function copyCellValue(rowUid: string, columnIndex: number): Promise<boolean> {
    const row = items.value.find(r => r.uid === rowUid)
    if (!row) return false

    let value: string
    if (showNamespaceColumn.value && columnIndex === 0) {
      value = row.namespace ?? ''
    } else {
      // Adjust for namespace column offset, then resolve via column.cellIndex
      const colIdx = showNamespaceColumn.value ? columnIndex - 1 : columnIndex
      const column = columns.value[colIdx]
      if (!column) return false
      value = resolveColumnValue(row, column)
    }
    return copyToClipboard(value)
  }

  /**
   * Copy a single row as JSON to clipboard.
   */
  async function copyRowAsJson(rowUid: string): Promise<boolean> {
    const row = items.value.find(r => r.uid === rowUid)
    if (!row) return false

    const json = rowToJson(row, columns.value, showNamespaceColumn.value)
    return copyToClipboard(JSON.stringify(json, null, 2))
  }

  /**
   * Copy focused row or all selected rows as JSON.
   * - Multiple selected: JSON array
   * - Single focused (no selection): single JSON object
   * - No focus: no-op
   */
  async function copyFocusedOrSelected(): Promise<boolean> {
    if (selectedIds.value.size > 0) {
      const rows = items.value.filter(r => selectedIds.value.has(r.uid))
      if (rows.length === 0) return false

      const jsonArr = rows.map(r => rowToJson(r, columns.value, showNamespaceColumn.value))
      return copyToClipboard(JSON.stringify(jsonArr, null, 2))
    }

    // Single focused row
    if (!focusedUid.value) return false
    const row = items.value.find(r => r.uid === focusedUid.value)
    if (!row) return false
    const json = rowToJson(row, columns.value, showNamespaceColumn.value)
    return copyToClipboard(JSON.stringify(json, null, 2))
  }

  /**
   * The rows CSV takes: the selected ones (on any page) when there is a
   * selection, otherwise every row the filters keep — never just the page.
   */
  function csvSourceRows(): ResourceRow[] {
    const all = options.allItems?.value ?? items.value
    if (selectedIds.value.size === 0) return all
    return all.filter(r => selectedIds.value.has(r.uid))
  }

  /** How many rows CSV would take now (for the menu labels). */
  function csvRowCount(): number {
    return csvSourceRows().length
  }

  /**
   * Header and rows: Namespace for a namespaced resource (even with one
   * namespace chosen), then every column with a text value, hidden ones too.
   */
  function csvTable(): string[][] {
    const namespaced = options.namespaced?.value ?? showNamespaceColumn.value
    // A server-side NAMESPACE column would repeat the leading one.
    const cols = (options.allColumns?.value ?? columns.value)
      .filter(c => hasTextValue(c) && !(namespaced && c.key.toLowerCase() === 'namespace'))
    const header = [...(namespaced ? ['Namespace'] : []), ...cols.map(c => (isAgeColumn(c) ? 'Created' : c.header))]
    const rows = csvSourceRows().map(row => [
      ...(namespaced ? [row.namespace ?? ''] : []),
      ...cols.map(c => (isAgeColumn(c) && row.creationTimestamp ? row.creationTimestamp.toISOString() : resolveColumnValue(row, c))),
    ])
    return [header, ...rows]
  }

  /** Copies the CSV (no BOM) to the clipboard. */
  async function copyAsCsv(): Promise<boolean> {
    return copyToClipboard(toCsv(csvTable()))
  }

  return { copyCellValue, copyRowAsJson, copyFocusedOrSelected, csvRowCount, csvTable, copyAsCsv }
}
