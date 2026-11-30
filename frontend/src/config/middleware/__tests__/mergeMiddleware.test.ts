/**
 * mergeMiddleware.test.ts - Unit tests for mergeMiddleware
 *
 * Tests merge rules: Records (specific overrides global per-key),
 * mutateColumns (deep per-key merge), arrays (concatenated),
 * columnOrder (specific wins), and undefined handling.
 */

import { describe, test, expect } from 'vitest'
import { mergeMiddleware } from '../index'
import type { ColumnMiddlewareConfig } from '../types'

describe('mergeMiddleware', () => {
  test('no specific — returns global copy', () => {
    const global: ColumnMiddlewareConfig = {
      sortTransform: { age: () => 42 },
    }
    const result = mergeMiddleware(global, null)
    expect(result.sortTransform?.age).toBeDefined()
    // Should be a copy, not the same reference
    expect(result).not.toBe(global)
  })

  test('hideColumns — concatenated', () => {
    const global: ColumnMiddlewareConfig = {
      hideColumns: ['a'],
    }
    const specific: ColumnMiddlewareConfig = {
      hideColumns: ['b', 'c'],
    }
    const result = mergeMiddleware(global, specific)
    expect(result.hideColumns).toEqual(['a', 'b', 'c'])
  })

  test('hideColumns — only global', () => {
    const global: ColumnMiddlewareConfig = {
      hideColumns: ['a'],
    }
    const result = mergeMiddleware(global, {})
    expect(result.hideColumns).toEqual(['a'])
  })

  test('hideColumns — only specific', () => {
    const global: ColumnMiddlewareConfig = {}
    const specific: ColumnMiddlewareConfig = {
      hideColumns: ['b'],
    }
    const result = mergeMiddleware(global, specific)
    expect(result.hideColumns).toEqual(['b'])
  })

  test('hideColumns — both undefined → undefined', () => {
    const result = mergeMiddleware({}, {})
    expect(result.hideColumns).toBeUndefined()
  })

  test('mutateColumns — deep per-key merge', () => {
    const MockComponent = { template: '<div/>' }
    const global: ColumnMiddlewareConfig = {
      mutateColumns: {
        // eslint-disable-next-line @typescript-eslint/no-explicit-any -- Mock component in test
        age: { component: MockComponent as any },
      },
    }
    const specific: ColumnMiddlewareConfig = {
      mutateColumns: {
        age: { width: '100px' },
        status: { priority: 5 },
      },
    }
    const result = mergeMiddleware(global, specific)
    // age should have BOTH component (from global) AND width (from specific)
    expect(result.mutateColumns?.age).toEqual({
      component: MockComponent,
      width: '100px',
    })
    // status from specific only
    expect(result.mutateColumns?.status).toEqual({ priority: 5 })
  })

  test('mutateColumns — specific overrides global for same field', () => {
    const global: ColumnMiddlewareConfig = {
      mutateColumns: {
        age: { width: '80px' },
      },
    }
    const specific: ColumnMiddlewareConfig = {
      mutateColumns: {
        age: { width: '120px' },
      },
    }
    const result = mergeMiddleware(global, specific)
    expect(result.mutateColumns?.age?.width).toBe('120px')
  })

  test('sortTransform — specific overrides global per-key', () => {
    const globalFn = () => 1
    const specificFn = () => 2
    const global: ColumnMiddlewareConfig = {
      sortTransform: {
        age: globalFn,
        cpu: globalFn,
      },
    }
    const specific: ColumnMiddlewareConfig = {
      sortTransform: {
        age: specificFn,
        mem: specificFn,
      },
    }
    const result = mergeMiddleware(global, specific)
    // age overridden by specific
    expect(result.sortTransform?.age).toBe(specificFn)
    // cpu from global
    expect(result.sortTransform?.cpu).toBe(globalFn)
    // mem from specific
    expect(result.sortTransform?.mem).toBe(specificFn)
  })

  test('formatCell — specific overrides global per-key', () => {
    const globalFn = (v: string) => v.toUpperCase()
    const specificFn = (v: string) => v.toLowerCase()
    const global: ColumnMiddlewareConfig = {
      formatCell: { status: globalFn },
    }
    const specific: ColumnMiddlewareConfig = {
      formatCell: { status: specificFn, name: specificFn },
    }
    const result = mergeMiddleware(global, specific)
    expect(result.formatCell?.status).toBe(specificFn)
    expect(result.formatCell?.name).toBe(specificFn)
  })

  test('computedColumns — concatenated', () => {
    const global: ColumnMiddlewareConfig = {
      computedColumns: [{ key: 'a', header: 'A', compute: () => 'a' }],
    }
    const specific: ColumnMiddlewareConfig = {
      computedColumns: [{ key: 'b', header: 'B', compute: () => 'b' }],
    }
    const result = mergeMiddleware(global, specific)
    expect(result.computedColumns?.map(c => c.key)).toEqual(['a', 'b'])
  })

  test('customColumns — concatenated', () => {
    const MockComponent = { template: '<div/>' }
    const global: ColumnMiddlewareConfig = {
      customColumns: [{ key: 'a', header: 'A', component: MockComponent }],
    }
    const specific: ColumnMiddlewareConfig = {
      customColumns: [{ key: 'b', header: 'B', component: MockComponent }],
    }
    const result = mergeMiddleware(global, specific)
    expect(result.customColumns?.map(c => c.key)).toEqual(['a', 'b'])
  })

  test('columnOrder — specific wins entirely', () => {
    const global: ColumnMiddlewareConfig = {
      columnOrder: ['a', 'b'],
    }
    const specific: ColumnMiddlewareConfig = {
      columnOrder: ['c', 'd'],
    }
    const result = mergeMiddleware(global, specific)
    expect(result.columnOrder).toEqual(['c', 'd'])
  })

  test('columnOrder — falls back to global when specific undefined', () => {
    const global: ColumnMiddlewareConfig = {
      columnOrder: ['a', 'b'],
    }
    const result = mergeMiddleware(global, {})
    expect(result.columnOrder).toEqual(['a', 'b'])
  })

  test('both empty — all fields undefined', () => {
    const result = mergeMiddleware({}, {})
    expect(result.hideColumns).toBeUndefined()
    expect(result.mutateColumns).toBeUndefined()
    expect(result.formatCell).toBeUndefined()
    expect(result.sortTransform).toBeUndefined()
    expect(result.computedColumns).toBeUndefined()
    expect(result.customColumns).toBeUndefined()
    expect(result.columnOrder).toBeUndefined()
  })
})
