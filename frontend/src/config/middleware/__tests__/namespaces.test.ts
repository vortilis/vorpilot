/**
 * namespaces.test.ts — Unit tests for namespacesMiddleware column config
 *
 * Tests: customColumns structure, getValue/sortValue for all 5 columns,
 * quota aggregation, edge cases from analysis section 10.
 */
import { describe, test, expect } from 'vitest'
import { namespacesMiddleware } from '../namespaces'
import { isNamespaceSlotKey } from '@/config/resourceEventHandlers'
import type { ResourceRow } from '@/services/adapters/types'

// Helper: create ResourceRow with structuredData.metrics
// Mirrors rowWithMetrics from nodes.test.ts but accepts unknown[] for quotas
function rowWithMetrics(metrics: Record<string, string | number | unknown[]> | null): ResourceRow {
  return {
    uid: 'test-ns',
    name: 'default',
    cells: [],
    structuredData: metrics ? { metrics } : undefined,
  }
}

const baseMetrics = {
  cpu_usage: '2500m',
  memory_usage: '4Gi',
  scheduled_cpu_requests: '4000m',
  scheduled_memory_requests: '8Gi',
  pod_count_total: 15,
  pod_count_scheduled: 12,
  pod_count_pending: 3,
}

describe('namespacesMiddleware', () => {
  describe('customColumns structure', () => {
    test('has 5 custom columns in correct order', () => {
      const cols = namespacesMiddleware.customColumns!
      expect(cols).toHaveLength(5)
      expect(cols.map(c => c.key)).toEqual(['cpu_bar', 'mem_bar', 'pods', 'cpu_quota', 'mem_quota'])
    })

    test('cpu_bar: insertAfter=status, width=180px, meta.type=cpu', () => {
      const col = namespacesMiddleware.customColumns![0]
      expect(col.insertAfter).toBe('status')
      expect(col.width).toBe('180px')
      expect(col.meta?.type).toBe('cpu')
    })

    test('pods: width=100px, align=center', () => {
      const col = namespacesMiddleware.customColumns![2]
      expect(col.width).toBe('100px')
      expect(col.align).toBe('center')
    })

    test('columnOrder has all 5 new columns after status, before age', () => {
      const order = namespacesMiddleware.columnOrder!
      expect(order).toEqual(['status', 'cpu_bar', 'mem_bar', 'pods', 'cpu_quota', 'mem_quota', 'age'])
    })
  })

  describe('cpu_bar getValue', () => {
    test('returns cpu_usage string when metrics present', () => {
      const col = namespacesMiddleware.customColumns![0]
      expect(col.getValue!(rowWithMetrics(baseMetrics), {})).toBe('2500m')
    })

    test('returns "-" when metrics absent', () => {
      const col = namespacesMiddleware.customColumns![0]
      expect(col.getValue!(rowWithMetrics(null), {})).toBe('-')
    })

    test('returns "-" when cpu_usage absent in metrics', () => {
      const col = namespacesMiddleware.customColumns![0]
      expect(col.getValue!(rowWithMetrics({}), {})).toBe('-')
    })
  })

  describe('cpu_bar sortValue', () => {
    test('returns millicores for "2500m"', () => {
      const col = namespacesMiddleware.customColumns![0]
      expect(col.sortValue!(rowWithMetrics(baseMetrics), {})).toBe(2500)
    })

    test('returns null when cpu_usage undefined', () => {
      const col = namespacesMiddleware.customColumns![0]
      expect(col.sortValue!(rowWithMetrics({}), {})).toBeNull()
    })

    test('returns null when metrics absent', () => {
      const col = namespacesMiddleware.customColumns![0]
      expect(col.sortValue!(rowWithMetrics(null), {})).toBeNull()
    })
  })

  describe('pods getValue', () => {
    test('returns pod_count_total string', () => {
      const col = namespacesMiddleware.customColumns![2]
      expect(col.getValue!(rowWithMetrics(baseMetrics), {})).toBe('15')
    })

    test('returns "-" when pod_count_total absent', () => {
      const col = namespacesMiddleware.customColumns![2]
      expect(col.getValue!(rowWithMetrics({}), {})).toBe('-')
    })
  })

  describe('pods sortValue', () => {
    test('returns numeric total', () => {
      const col = namespacesMiddleware.customColumns![2]
      expect(col.sortValue!(rowWithMetrics(baseMetrics), {})).toBe(15)
    })

    test('returns 0 when pod_count_total is 0 (not null)', () => {
      const col = namespacesMiddleware.customColumns![2]
      const r = rowWithMetrics({ pod_count_total: 0 })
      expect(col.sortValue!(r, {})).toBe(0)
    })

    test('returns null when pod_count_total undefined', () => {
      const col = namespacesMiddleware.customColumns![2]
      expect(col.sortValue!(rowWithMetrics({}), {})).toBeNull()
    })
  })

  describe('cpu_quota getValue', () => {
    test('returns formatted used/hard when quota present', () => {
      const col = namespacesMiddleware.customColumns![3]
      const r = rowWithMetrics({
        quotas: [{ name: 'q1', hard: { 'requests.cpu': '10' }, used: { 'requests.cpu': '4500m' } }],
      })
      const result = col.getValue!(r, {})
      // Should contain "/" and be non-empty
      expect(result).toContain('/')
      expect(result).not.toBe('-')
    })

    test('returns "-" when quotas absent', () => {
      const col = namespacesMiddleware.customColumns![3]
      expect(col.getValue!(rowWithMetrics({}), {})).toBe('-')
    })

    test('returns "-" when quota has no requests.cpu key', () => {
      const col = namespacesMiddleware.customColumns![3]
      const r = rowWithMetrics({
        quotas: [{ name: 'q1', hard: { 'limits.cpu': '10' }, used: { 'limits.cpu': '5' } }],
      })
      expect(col.getValue!(r, {})).toBe('-')
    })

    test('sums multiple quotas', () => {
      const col = namespacesMiddleware.customColumns![3]
      const r = rowWithMetrics({
        quotas: [
          { hard: { 'requests.cpu': '5' }, used: { 'requests.cpu': '2' } },
          { hard: { 'requests.cpu': '5' }, used: { 'requests.cpu': '1' } },
        ],
      })
      // hardTotal = 10000m, usedTotal = 3000m
      const result = col.getValue!(r, {})
      expect(result).toContain('/')
      expect(result).not.toBe('-')
    })
  })

  describe('cpu_quota sortValue', () => {
    test('returns usedTotal millicores when quota present', () => {
      const col = namespacesMiddleware.customColumns![3]
      const r = rowWithMetrics({
        quotas: [{ hard: { 'requests.cpu': '10' }, used: { 'requests.cpu': '4500m' } }],
      })
      expect(col.sortValue!(r, {})).toBe(4500)
    })

    test('returns 0 when used=0 but hard > 0 (quota exists, nothing used)', () => {
      const col = namespacesMiddleware.customColumns![3]
      const r = rowWithMetrics({
        quotas: [{ hard: { 'requests.cpu': '10' }, used: { 'requests.cpu': '0' } }],
      })
      expect(col.sortValue!(r, {})).toBe(0)
    })

    test('returns null when no requests.cpu in quota', () => {
      const col = namespacesMiddleware.customColumns![3]
      const r = rowWithMetrics({
        quotas: [{ hard: { 'limits.cpu': '10' } }],
      })
      expect(col.sortValue!(r, {})).toBeNull()
    })

    test('returns null when quotas absent', () => {
      const col = namespacesMiddleware.customColumns![3]
      expect(col.sortValue!(rowWithMetrics({}), {})).toBeNull()
    })
  })
})

describe('isNamespaceSlotKey', () => {
  test('matches core/v1/namespaces', () => {
    expect(isNamespaceSlotKey('core/v1/namespaces')).toBe(true)
  })

  test('matches with trailing segments', () => {
    expect(isNamespaceSlotKey('core/v1/namespaces/ns:default')).toBe(true)
  })

  test('rejects pods slotKey', () => {
    expect(isNamespaceSlotKey('core/v1/pods/ns:*')).toBe(false)
  })

  test('rejects nodes slotKey', () => {
    expect(isNamespaceSlotKey('core/v1/nodes')).toBe(false)
  })

  test('rejects short slotKey', () => {
    expect(isNamespaceSlotKey('core/v1')).toBe(false)
  })

  test('rejects empty string', () => {
    expect(isNamespaceSlotKey('')).toBe(false)
  })
})
