/**
 * middleware/types.ts - Column middleware configuration types
 *
 * Defines the shape of per-resource-type column transformations:
 * hide, mutate, format, computed columns, custom component columns.
 *
 * Pipeline order: hide → mutate → formatCell → sortTransform → computed → custom → reorder
 */

import type { Component } from 'vue'
import type { ResourceRow } from '@/services/adapters/types'
import type { ColumnType } from '@/config/columnTypes'

export interface ColumnMiddlewareConfig {
  /** Hide columns by key (e.g. 'nominated_node') */
  hideColumns?: string[]

  /** Mutate existing columns (width, type, priority, align, header, component) */
  mutateColumns?: Record<string, Partial<Pick<ServerColumnMutable,
    'width' | 'type' | 'priority' | 'align' | 'header' | 'component'
  >>>

  /** Reformat cell values (key → transform fn) */
  formatCell?: Record<string, (value: string) => string>

  /** Add computed columns (string value derived from row) */
  computedColumns?: ComputedColumnDef[]

  /** Add columns with custom Vue component renderer */
  customColumns?: CustomColumnDef[]

  /**
   * Attach numeric sortValue to existing columns.
   * Receives raw cell value + full row; returns number for numeric sort.
   * applyMiddleware wraps into: col.sortValue = (row) => fn(cells[cellIndex], row)
   */
  sortTransform?: Record<string, (cellValue: string, row: ResourceRow) => number | null>

  /**
   * Default column order by key. Pinned keys (name) are ignored.
   * Columns not in list are appended at the end in original order.
   */
  columnOrder?: string[]
}

/** Fields that can be mutated via middleware */
interface ServerColumnMutable {
  width?: string
  type: ColumnType
  priority: number
  align?: 'left' | 'center' | 'right'
  header: string
  component?: Component
}

export interface ComputedColumnDef {
  key: string
  header: string
  type?: ColumnType
  /** Insert after this column key. undefined = append to end */
  insertAfter?: string
  /** 0 = always visible (default) */
  priority?: number
  width?: string
  align?: 'left' | 'center' | 'right'
  compute: (row: ResourceRow) => string
}

export interface CustomColumnDef {
  key: string
  header: string
  /** Insert after this column key. undefined = append to end */
  insertAfter?: string
  /** 0 = always visible (default) */
  priority?: number
  width?: string
  align?: 'left' | 'center' | 'right'
  /** Vue component. Props: { row: ResourceRow, column: ServerColumn } */
  component: Component

  /**
   * Dependencies — column keys whose cell values the component needs.
   * applyMiddleware resolves deps to cellIndex and stores in column.meta.depIndices.
   *
   * Deps are resolved from ORIGINAL columns (before hideColumns) — you can
   * reference hidden columns. cells[] contains ALL data regardless of visibility.
   */
  deps?: string[]

  /** Additional metadata for the component */
  meta?: Record<string, unknown>

  /**
   * Text value for getCellValue, filter, display fallback.
   * Receives depIndices (resolved by applyMiddleware) for cells[] access.
   * applyMiddleware wraps into closure: (row) => getValue(row, depIndices)
   */
  getValue?: (row: ResourceRow, depIndices: Record<string, number>) => string

  /**
   * Numeric value for sorting (priority over getValue in sort path).
   * applyMiddleware wraps into closure: (row) => sortValue(row, depIndices)
   */
  sortValue?: (row: ResourceRow, depIndices: Record<string, number>) => number | null
}
