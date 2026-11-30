/**
 * middleware/apply.ts - Pure function for applying column middleware
 *
 * Pipeline: hide → mutate → formatCell → sortTransform → insert computed → insert custom → reorder
 * Each step returns a new array — no mutations.
 *
 * Key: deps in customColumns are resolved from ORIGINAL columns (before hide),
 * so custom columns can reference hidden columns' cellIndex.
 */

import type { ServerColumn } from '@/config/columnTypes'
import type { ColumnMiddlewareConfig } from './types'
import type { ResourceRow } from '@/services/adapters/types'

/** Column keys that are never reordered by middleware columnOrder */
const PINNED_KEYS = new Set(['_namespace', 'name'])

export function applyMiddleware(
  columns: ServerColumn[],
  config: ColumnMiddlewareConfig
): ServerColumn[] {
  // Save original for dep resolution (before hide)
  const originalColumns = columns

  let result = [...columns]

  // 1. Hide columns
  if (config.hideColumns?.length) {
    const hideSet = new Set(config.hideColumns)
    result = result.filter(col => !hideSet.has(col.key))
  }

  // 2. Mutate existing columns (immutable — new objects)
  if (config.mutateColumns) {
    result = result.map(col => {
      const mutation = config.mutateColumns![col.key]
      if (!mutation) return col
      return { ...col, ...mutation }
    })
  }

  // 3. Attach formatCell functions
  if (config.formatCell) {
    result = result.map(col => {
      const fn = config.formatCell![col.key]
      if (!fn) return col
      return { ...col, formatCell: fn }
    })
  }

  // 4. Attach sortValue functions
  if (config.sortTransform) {
    result = result.map(col => {
      const fn = config.sortTransform![col.key]
      if (!fn) return col
      const { cellIndex } = col
      return {
        ...col,
        sortValue: (row: ResourceRow) => fn(row.cells[cellIndex] ?? '', row),
      }
    })
  }

  // 5. Insert computed columns
  if (config.computedColumns) {
    for (const def of config.computedColumns) {
      const col: ServerColumn = {
        key: def.key,
        header: def.header,
        type: def.type ?? 'text',
        priority: def.priority ?? 0,
        width: def.width,
        align: def.align ?? 'left',
        cellIndex: -1,
        compute: def.compute,
      }
      result = insertColumn(result, col, def.insertAfter)
    }
  }

  // 6. Insert custom columns — resolve deps from ORIGINAL columns
  if (config.customColumns) {
    for (const def of config.customColumns) {
      // Resolve deps → depIndices
      const depIndices: Record<string, number> = {}
      if (def.deps) {
        for (const depKey of def.deps) {
          const depCol = originalColumns.find(c => c.key === depKey)
          if (depCol) depIndices[depKey] = depCol.cellIndex
        }
      }

      const col: ServerColumn = {
        key: def.key,
        header: def.header,
        type: 'text',
        priority: def.priority ?? 0,
        width: def.width,
        align: def.align ?? 'left',
        cellIndex: -1,
        component: def.component,
        meta: { ...def.meta, depIndices },
        // Wrap getValue/sortValue with resolved depIndices closure
        getValue: def.getValue
          ? (row: ResourceRow) => def.getValue!(row, depIndices)
          : undefined,
        sortValue: def.sortValue
          ? (row: ResourceRow) => def.sortValue!(row, depIndices)
          : undefined,
      }
      result = insertColumn(result, col, def.insertAfter)
    }
  }

  // 7. Reorder columns
  if (config.columnOrder?.length) {
    result = reorderColumns(result, config.columnOrder)
  }

  return result
}

/** Reorder columns by key list; pinned keys stay first, unlisted append at end */
function reorderColumns(
  columns: ServerColumn[],
  order: string[]
): ServerColumn[] {
  const pinned: ServerColumn[] = []
  const reorderable = new Map<string, ServerColumn>()

  for (const col of columns) {
    if (PINNED_KEYS.has(col.key)) {
      pinned.push(col)
    } else {
      reorderable.set(col.key, col)
    }
  }

  const ordered: ServerColumn[] = []
  for (const key of order) {
    if (PINNED_KEYS.has(key)) continue
    const col = reorderable.get(key)
    if (col) {
      ordered.push(col)
      reorderable.delete(key)
    }
  }

  for (const col of reorderable.values()) {
    ordered.push(col)
  }

  return [...pinned, ...ordered]
}

/** Insert column after the specified key, or at the end */
function insertColumn(
  columns: ServerColumn[],
  column: ServerColumn,
  afterKey?: string
): ServerColumn[] {
  if (!afterKey) return [...columns, column]

  const idx = columns.findIndex(c => c.key === afterKey)
  if (idx === -1) return [...columns, column]

  const result = [...columns]
  result.splice(idx + 1, 0, column)
  return result
}
