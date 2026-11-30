/**
 * nodes.test.ts — Unit tests for nodesMiddleware column config
 *
 * Tests: customColumns structure, getValue/sortValue logic,
 * column positions (insertAfter), columnOrder.
 */

import { describe, test, expect } from 'vitest'
import { nodesMiddleware } from '../nodes'
import type { ResourceRow } from '@/services/adapters/types'

// Helper: create ResourceRow with structuredData.metrics
function rowWithMetrics(metrics: Record<string, string | number> | null): ResourceRow {
  return {
    uid: 'test-node',
    name: 'node-1',
    cells: [],
    structuredData: metrics ? { metrics } : undefined,
  }
}

// Helper: create ResourceRow with structuredData.taints (undefined = field absent)
function rowWithTaints(
  taints: Array<{ key: string; value?: string; effect: string }> | undefined,
): ResourceRow {
  return {
    uid: 'test-node',
    name: 'node-1',
    cells: [],
    structuredData: taints !== undefined ? { taints } : undefined,
  }
}

describe('nodesMiddleware', () => {
  describe('customColumns structure', () => {
    test('has 4 custom columns: cpu_bar, mem_bar, pods, taints', () => {
      expect(nodesMiddleware.customColumns).toHaveLength(4)
      expect(nodesMiddleware.customColumns![0].key).toBe('cpu_bar')
      expect(nodesMiddleware.customColumns![1].key).toBe('mem_bar')
      expect(nodesMiddleware.customColumns![2].key).toBe('pods')
      expect(nodesMiddleware.customColumns![3].key).toBe('taints')
    })

    test('taints: insertAfter=pods, width=80px, align=center', () => {
      const col = nodesMiddleware.customColumns![3]
      expect(col.insertAfter).toBe('pods')
      expect(col.width).toBe('80px')
      expect(col.align).toBe('center')
    })

    test('cpu_bar: insertAfter=roles, width=180px, type=cpu', () => {
      const col = nodesMiddleware.customColumns![0]
      expect(col.insertAfter).toBe('roles')
      expect(col.width).toBe('180px')
      expect(col.meta?.type).toBe('cpu')
    })
  })

  describe('cpu_bar getValue', () => {
    test('returns cpu_usage string when metrics present', () => {
      const col = nodesMiddleware.customColumns![0]
      const r = rowWithMetrics({ cpu_usage: '2500m' })
      expect(col.getValue!(r, {})).toBe('2500m')
    })

    test('returns "-" when metrics absent', () => {
      const col = nodesMiddleware.customColumns![0]
      expect(col.getValue!(rowWithMetrics(null), {})).toBe('-')
    })

    test('returns "-" when cpu_usage absent in metrics', () => {
      const col = nodesMiddleware.customColumns![0]
      const r = rowWithMetrics({})
      expect(col.getValue!(r, {})).toBe('-')
    })
  })

  describe('cpu_bar sortValue (v2: explicit undefined check)', () => {
    test('returns millicores for "2500m"', () => {
      const col = nodesMiddleware.customColumns![0]
      const r = rowWithMetrics({ cpu_usage: '2500m' })
      expect(col.sortValue!(r, {})).toBe(2500)
    })

    test('returns null when cpu_usage is undefined (not falsy)', () => {
      const col = nodesMiddleware.customColumns![0]
      const r = rowWithMetrics({})
      expect(col.sortValue!(r, {})).toBeNull()
    })

    test('returns null when metrics absent', () => {
      const col = nodesMiddleware.customColumns![0]
      expect(col.sortValue!(rowWithMetrics(null), {})).toBeNull()
    })
  })

  describe('pods getValue (v4: aligned with sortValue)', () => {
    test('returns "42/110" when both present', () => {
      const col = nodesMiddleware.customColumns![2]
      const r = rowWithMetrics({ pod_count: 42, pods_capacity: 110 })
      expect(col.getValue!(r, {})).toBe('42/110')
    })

    test('returns "-" when pod_count undefined (not "0/0")', () => {
      const col = nodesMiddleware.customColumns![2]
      const r = rowWithMetrics({})
      expect(col.getValue!(r, {})).toBe('-')
    })

    test('returns "0/110" when pod_count is 0', () => {
      const col = nodesMiddleware.customColumns![2]
      const r = rowWithMetrics({ pod_count: 0, pods_capacity: 110 })
      expect(col.getValue!(r, {})).toBe('0/110')
    })
  })

  describe('pods sortValue (v2: fixes 0-count bug)', () => {
    test('returns pod_count as number', () => {
      const col = nodesMiddleware.customColumns![2]
      const r = rowWithMetrics({ pod_count: 42, pods_capacity: 110 })
      expect(col.sortValue!(r, {})).toBe(42)
    })

    test('returns 0 when pod_count is 0 (NOT null)', () => {
      const col = nodesMiddleware.customColumns![2]
      const r = rowWithMetrics({ pod_count: 0, pods_capacity: 110 })
      // v2: explicit undefined check, so 0 returns 0, not null
      expect(col.sortValue!(r, {})).toBe(0)
    })

    test('returns null when pod_count undefined', () => {
      const col = nodesMiddleware.customColumns![2]
      const r = rowWithMetrics({})
      expect(col.sortValue!(r, {})).toBeNull()
    })
  })

  describe('taints getValue', () => {
    test('returns count string when taints present', () => {
      const col = nodesMiddleware.customColumns![3]
      const r = rowWithTaints([
        { key: 'node-role.kubernetes.io/master', effect: 'NoSchedule' },
        { key: 'dedicated', value: 'gpu', effect: 'NoExecute' },
      ])
      expect(col.getValue!(r, {})).toBe('2')
    })

    test('returns "-" when taints array is empty', () => {
      const col = nodesMiddleware.customColumns![3]
      expect(col.getValue!(rowWithTaints([]), {})).toBe('-')
    })

    test('returns "-" when structuredData absent', () => {
      const col = nodesMiddleware.customColumns![3]
      expect(col.getValue!(rowWithTaints(undefined), {})).toBe('-')
    })
  })

  describe('taints sortValue', () => {
    test('returns count as number', () => {
      const col = nodesMiddleware.customColumns![3]
      const r = rowWithTaints([
        { key: 'a', effect: 'NoSchedule' },
        { key: 'b', effect: 'NoSchedule' },
        { key: 'c', effect: 'PreferNoSchedule' },
      ])
      expect(col.sortValue!(r, {})).toBe(3)
    })

    test('returns 0 (not null) when taints absent — absence means genuinely 0', () => {
      const col = nodesMiddleware.customColumns![3]
      expect(col.sortValue!(rowWithTaints(undefined), {})).toBe(0)
      expect(col.sortValue!(rowWithTaints([]), {})).toBe(0)
    })
  })

  describe('columnOrder', () => {
    test('contains all 4 new columns in correct order', () => {
      expect(nodesMiddleware.columnOrder).toEqual(
        expect.arrayContaining(['cpu_bar', 'mem_bar', 'pods', 'taints'])
      )
      const cpuIdx = nodesMiddleware.columnOrder!.indexOf('cpu_bar')
      const memIdx = nodesMiddleware.columnOrder!.indexOf('mem_bar')
      const podsIdx = nodesMiddleware.columnOrder!.indexOf('pods')
      const taintsIdx = nodesMiddleware.columnOrder!.indexOf('taints')
      expect(cpuIdx < memIdx).toBe(true)
      expect(memIdx < podsIdx).toBe(true)
      expect(podsIdx < taintsIdx).toBe(true)
    })
  })
})
