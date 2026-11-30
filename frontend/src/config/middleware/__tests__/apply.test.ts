/**
 * apply.test.ts - Unit tests for applyMiddleware pipeline
 *
 * Tests cover all pipeline steps:
 * hide → mutate → formatCell → sortTransform → computed → custom → reorder
 */

import { describe, test, expect, vi } from 'vitest'
import { applyMiddleware } from '../apply'
import type { ResourceRow } from '@/services/adapters/types'
import type { ServerColumn } from '@/config/columnTypes'
import { col } from '@/test/fixtures/column'

// Helper: create a minimal ResourceRow
function row(cells: string[], namespace?: string, overrides?: Partial<ResourceRow>): ResourceRow {
  return {
    uid: 'test-uid',
    name: cells[0] ?? '',
    namespace,
    cells,
    ...overrides,
  }
}

// Standard test columns (simulating pods)
const baseColumns: ServerColumn[] = [
  col('name', 0, { type: 'name' }),
  col('status', 1),
  col('age', 2, { type: 'date' }),
  col('cpu', 3),
  col('mem', 4),
  col('cpu_req', 5),
]

describe('applyMiddleware', () => {
  // ─────────────────────────────────────────────────────────────
  // hideColumns
  // ─────────────────────────────────────────────────────────────

  describe('hideColumns', () => {
    test('hide single column', () => {
      const result = applyMiddleware(baseColumns, {
        hideColumns: ['cpu'],
      })
      expect(result.map(c => c.key)).toEqual(['name', 'status', 'age', 'mem', 'cpu_req'])
    })

    test('hide multiple columns', () => {
      const result = applyMiddleware(baseColumns, {
        hideColumns: ['cpu', 'mem', 'cpu_req'],
      })
      expect(result.map(c => c.key)).toEqual(['name', 'status', 'age'])
    })

    test('hide nonexistent key — no error', () => {
      const result = applyMiddleware(baseColumns, {
        hideColumns: ['nonexistent'],
      })
      expect(result).toHaveLength(baseColumns.length)
    })

    test('cellIndex preserved after hide', () => {
      const result = applyMiddleware(baseColumns, {
        hideColumns: ['status'],
      })
      // 'age' was at cellIndex 2, should still be 2
      const ageCol = result.find(c => c.key === 'age')
      expect(ageCol?.cellIndex).toBe(2)

      // 'cpu' was at cellIndex 3, should still be 3
      const cpuCol = result.find(c => c.key === 'cpu')
      expect(cpuCol?.cellIndex).toBe(3)
    })
  })

  // ─────────────────────────────────────────────────────────────
  // mutateColumns
  // ─────────────────────────────────────────────────────────────

  describe('mutateColumns', () => {
    test('width change', () => {
      const result = applyMiddleware(baseColumns, {
        mutateColumns: {
          cpu: { width: '200px' },
        },
      })
      const cpuCol = result.find(c => c.key === 'cpu')
      expect(cpuCol?.width).toBe('200px')
    })

    test('priority change', () => {
      const result = applyMiddleware(baseColumns, {
        mutateColumns: {
          mem: { priority: 5 },
        },
      })
      const memCol = result.find(c => c.key === 'mem')
      expect(memCol?.priority).toBe(5)
    })

    test('nonexistent key — no error', () => {
      const result = applyMiddleware(baseColumns, {
        mutateColumns: {
          nonexistent: { width: '100px' },
        },
      })
      expect(result).toHaveLength(baseColumns.length)
    })
  })

  // ─────────────────────────────────────────────────────────────
  // formatCell
  // ─────────────────────────────────────────────────────────────

  describe('formatCell', () => {
    test('attach formatCell fn', () => {
      const fn = (v: string) => v.toUpperCase()
      const result = applyMiddleware(baseColumns, {
        formatCell: { status: fn },
      })
      const statusCol = result.find(c => c.key === 'status')
      expect(statusCol?.formatCell).toBe(fn)
    })

    test('nonexistent key — no error', () => {
      const result = applyMiddleware(baseColumns, {
        formatCell: { nonexistent: (v: string) => v },
      })
      // No column should have formatCell attached
      expect(result.every(c => !c.formatCell)).toBe(true)
    })
  })

  // ─────────────────────────────────────────────────────────────
  // computedColumns
  // ─────────────────────────────────────────────────────────────

  describe('computedColumns', () => {
    test('insert after specified column', () => {
      const result = applyMiddleware(baseColumns, {
        computedColumns: [{
          key: 'computed_col',
          header: 'Computed',
          insertAfter: 'age',
          compute: () => 'value',
        }],
      })
      const keys = result.map(c => c.key)
      expect(keys.indexOf('computed_col')).toBe(keys.indexOf('age') + 1)
    })

    test('insert at end when afterKey not specified', () => {
      const result = applyMiddleware(baseColumns, {
        computedColumns: [{
          key: 'computed_col',
          header: 'Computed',
          compute: () => 'value',
        }],
      })
      expect(result[result.length - 1].key).toBe('computed_col')
    })

    test('cellIndex is -1', () => {
      const result = applyMiddleware(baseColumns, {
        computedColumns: [{
          key: 'computed_col',
          header: 'Computed',
          compute: () => 'value',
        }],
      })
      const computedCol = result.find(c => c.key === 'computed_col')
      expect(computedCol?.cellIndex).toBe(-1)
    })
  })

  // ─────────────────────────────────────────────────────────────
  // customColumns
  // ─────────────────────────────────────────────────────────────

  describe('customColumns', () => {
    const MockComponent = { template: '<div/>' }

    test('insert + deps resolved', () => {
      const result = applyMiddleware(baseColumns, {
        customColumns: [{
          key: 'cpu_bar',
          header: 'CPU Bar',
          insertAfter: 'age',
          component: MockComponent,
          deps: ['cpu', 'cpu_req'],
        }],
      })
      const cpuBar = result.find(c => c.key === 'cpu_bar')
      expect(cpuBar).toBeDefined()
      expect(cpuBar?.meta?.depIndices).toEqual({ cpu: 3, cpu_req: 5 })

      // Inserted after 'age'
      const keys = result.map(c => c.key)
      expect(keys.indexOf('cpu_bar')).toBe(keys.indexOf('age') + 1)
    })

    test('deps from hidden column — cellIndex correct', () => {
      const result = applyMiddleware(baseColumns, {
        hideColumns: ['cpu', 'mem'],
        customColumns: [{
          key: 'cpu_bar',
          header: 'CPU Bar',
          component: MockComponent,
          deps: ['cpu', 'cpu_req'],  // cpu is hidden
        }],
      })
      const cpuBar = result.find(c => c.key === 'cpu_bar')
      // cpu was at cellIndex 3, still resolved from original
      expect(cpuBar?.meta?.depIndices).toEqual({ cpu: 3, cpu_req: 5 })
      // cpu itself is hidden
      expect(result.find(c => c.key === 'cpu')).toBeUndefined()
    })

    test('no deps — depIndices empty', () => {
      const result = applyMiddleware(baseColumns, {
        customColumns: [{
          key: 'custom',
          header: 'Custom',
          component: MockComponent,
        }],
      })
      const customCol = result.find(c => c.key === 'custom')
      expect(customCol?.meta?.depIndices).toEqual({})
    })

    test('getValue wrapped with depIndices', () => {
      const getValueSpy = vi.fn(
        (_row: ResourceRow, depIndices: Record<string, number>) =>
          `cpu_idx:${depIndices.cpu}`
      )

      const result = applyMiddleware(baseColumns, {
        customColumns: [{
          key: 'cpu_bar',
          header: 'CPU Bar',
          component: MockComponent,
          deps: ['cpu'],
          getValue: getValueSpy,
        }],
      })

      const cpuBar = result.find(c => c.key === 'cpu_bar')
      const testRow = row(['nginx', 'Running', '5m', '100m', '128Mi', '200m'])
      const value = cpuBar?.getValue?.(testRow)

      expect(value).toBe('cpu_idx:3')
      expect(getValueSpy).toHaveBeenCalledWith(testRow, { cpu: 3 })
    })

    test('sortValue wrapped with depIndices', () => {
      const sortValueSpy = vi.fn(
        (_row: ResourceRow, depIndices: Record<string, number>) =>
          depIndices.cpu * 100
      )

      const result = applyMiddleware(baseColumns, {
        customColumns: [{
          key: 'cpu_bar',
          header: 'CPU Bar',
          component: MockComponent,
          deps: ['cpu'],
          sortValue: sortValueSpy,
        }],
      })

      const cpuBar = result.find(c => c.key === 'cpu_bar')
      const testRow = row(['nginx', 'Running', '5m', '100m', '128Mi', '200m'])
      const value = cpuBar?.sortValue?.(testRow)

      expect(value).toBe(300) // depIndices.cpu = 3, 3 * 100
      expect(sortValueSpy).toHaveBeenCalledWith(testRow, { cpu: 3 })
    })

    test('no getValue — column.getValue is undefined', () => {
      const result = applyMiddleware(baseColumns, {
        customColumns: [{
          key: 'custom',
          header: 'Custom',
          component: MockComponent,
        }],
      })
      const customCol = result.find(c => c.key === 'custom')
      expect(customCol?.getValue).toBeUndefined()
    })

    test('chained insertAfter — column B after column A', () => {
      const result = applyMiddleware(baseColumns, {
        customColumns: [
          {
            key: 'col_a',
            header: 'A',
            insertAfter: 'age',
            component: MockComponent,
          },
          {
            key: 'col_b',
            header: 'B',
            insertAfter: 'col_a',
            component: MockComponent,
          },
        ],
      })
      const keys = result.map(c => c.key)
      const aIdx = keys.indexOf('col_a')
      const bIdx = keys.indexOf('col_b')
      expect(bIdx).toBe(aIdx + 1)
      expect(keys.indexOf('age')).toBe(aIdx - 1)
    })
  })

  // ─────────────────────────────────────────────────────────────
  // Pipeline order
  // ─────────────────────────────────────────────────────────────

  describe('pipeline order', () => {
    test('hide then insert — computed inserted after remaining column', () => {
      const result = applyMiddleware(baseColumns, {
        hideColumns: ['status'],
        computedColumns: [{
          key: 'computed_col',
          header: 'Computed',
          insertAfter: 'name',
          compute: () => 'value',
        }],
      })
      const keys = result.map(c => c.key)
      // status is hidden, computed is after name
      expect(keys).not.toContain('status')
      expect(keys.indexOf('computed_col')).toBe(keys.indexOf('name') + 1)
    })
  })

  // ─────────────────────────────────────────────────────────────
  // sortTransform
  // ─────────────────────────────────────────────────────────────

  describe('sortTransform', () => {
    test('basic sortValue attach', () => {
      const result = applyMiddleware(baseColumns, {
        sortTransform: {
          cpu: (v) => parseInt(v, 10),
        },
      })
      const cpuCol = result.find(c => c.key === 'cpu')
      expect(cpuCol?.sortValue).toBeDefined()

      // Other columns should not have sortValue
      const statusCol = result.find(c => c.key === 'status')
      expect(statusCol?.sortValue).toBeUndefined()
    })

    test('cellValue passed correctly', () => {
      const spy = vi.fn((_v: string) => 42)
      const result = applyMiddleware(baseColumns, {
        sortTransform: { cpu_req: spy },
      })
      const cpuReqCol = result.find(c => c.key === 'cpu_req')
      const testRow = row(['nginx', 'Running', '5m', '100m', '128Mi', '200m'])
      cpuReqCol?.sortValue?.(testRow)

      // cpu_req has cellIndex 5, so cells[5] = '200m'
      expect(spy).toHaveBeenCalledWith('200m', testRow)
    })

    test('row passed to fn — creationTimestamp access', () => {
      const ts = new Date('2026-01-15T10:00:00Z')
      const result = applyMiddleware(baseColumns, {
        sortTransform: {
          age: (_v, r) => r.creationTimestamp?.getTime() ?? null,
        },
      })
      const ageCol = result.find(c => c.key === 'age')
      const testRow = row(['nginx', 'Running', '20d'], undefined, { creationTimestamp: ts })
      const value = ageCol?.sortValue?.(testRow)

      expect(value).toBe(ts.getTime())
    })

    test('nonexistent key — no error', () => {
      const result = applyMiddleware(baseColumns, {
        sortTransform: { nonexistent: () => 0 },
      })
      // No column should have sortValue
      expect(result.every(c => !c.sortValue)).toBe(true)
    })

    test('does not affect custom columns', () => {
      const MockComponent = { template: '<div/>' }
      const customSortValue = vi.fn(() => 999)
      const result = applyMiddleware(baseColumns, {
        sortTransform: { cpu: () => 42 },
        customColumns: [{
          key: 'custom',
          header: 'Custom',
          component: MockComponent,
          deps: ['cpu'],
          sortValue: customSortValue,
        }],
      })
      const customCol = result.find(c => c.key === 'custom')
      const testRow = row(['nginx', 'Running', '5m', '100m', '128Mi', '200m'])
      const value = customCol?.sortValue?.(testRow)

      // Custom column's sortValue comes from customColumns config, not sortTransform
      expect(value).toBe(999)
      expect(customSortValue).toHaveBeenCalled()
    })
  })

  // ─────────────────────────────────────────────────────────────
  // columnOrder
  // ─────────────────────────────────────────────────────────────

  describe('columnOrder', () => {
    test('basic reorder', () => {
      const result = applyMiddleware(baseColumns, {
        columnOrder: ['cpu_req', 'age', 'status'],
      })
      expect(result.map(c => c.key)).toEqual([
        'name', 'cpu_req', 'age', 'status', 'cpu', 'mem',
      ])
    })

    test('pinned key in columnOrder — ignored, stays first', () => {
      const result = applyMiddleware(baseColumns, {
        columnOrder: ['cpu', 'name', 'status'],
      })
      // name stays first (pinned), then columnOrder, then rest
      expect(result.map(c => c.key)).toEqual([
        'name', 'cpu', 'status', 'age', 'mem', 'cpu_req',
      ])
    })

    test('columns not in order — appended at end in original order', () => {
      const result = applyMiddleware(baseColumns, {
        columnOrder: ['cpu'],
      })
      // cpu first (from order), then rest in original order
      expect(result.map(c => c.key)).toEqual([
        'name', 'cpu', 'status', 'age', 'mem', 'cpu_req',
      ])
    })

    test('nonexistent key — skipped', () => {
      const result = applyMiddleware(baseColumns, {
        columnOrder: ['nonexistent', 'cpu', 'status'],
      })
      expect(result.map(c => c.key)).toEqual([
        'name', 'cpu', 'status', 'age', 'mem', 'cpu_req',
      ])
    })

    test('empty columnOrder — no change', () => {
      const result = applyMiddleware(baseColumns, {
        columnOrder: [],
      })
      expect(result.map(c => c.key)).toEqual(
        baseColumns.map(c => c.key)
      )
    })

    test('combined with hide + custom — full pipeline', () => {
      const MockComponent = { template: '<div/>' }
      const result = applyMiddleware(baseColumns, {
        hideColumns: ['cpu', 'mem'],
        customColumns: [{
          key: 'cpu_bar',
          header: 'CPU Bar',
          insertAfter: 'age',
          component: MockComponent,
          deps: ['cpu'],
        }],
        columnOrder: ['status', 'age', 'cpu_bar', 'cpu_req'],
      })
      expect(result.map(c => c.key)).toEqual([
        'name', 'status', 'age', 'cpu_bar', 'cpu_req',
      ])
    })
  })

  // ─────────────────────────────────────────────────────────────
  // Empty config
  // ─────────────────────────────────────────────────────────────

  describe('empty config', () => {
    test('all undefined — columns unchanged', () => {
      const result = applyMiddleware(baseColumns, {})
      expect(result).toHaveLength(baseColumns.length)
      expect(result.map(c => c.key)).toEqual(baseColumns.map(c => c.key))
    })
  })
})
