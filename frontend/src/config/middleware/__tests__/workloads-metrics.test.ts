/**
 * workloads-metrics.test.ts — Unit tests for workload metric bar columns
 *
 * Tests: getValue/sortValue for cpu_bar/mem_bar in deploymentsMiddleware,
 * isWorkloadSlotKey edge cases, overcommit and degraded scenarios.
 */
import { describe, test, expect } from 'vitest'
import { deploymentsMiddleware, daemonsetsMiddleware } from '../workloads'
import { isWorkloadSlotKey } from '@/config/resourceEventHandlers'
import type { ResourceRow } from '@/services/adapters/types'

function rowWithMetrics(metrics: Record<string, string | number> | null): ResourceRow {
  return {
    uid: 'test-workload',
    name: 'my-deployment',
    cells: [],
    structuredData: metrics ? { metrics } : undefined,
  }
}

const baseMetrics = {
  cpu_requests: '4000m',
  memory_requests: '8Gi',
  cpu_usage: '2500m',
  memory_usage: '4Gi',
}

// Helper to find a column by key in customColumns array
function findColumn(middleware: typeof deploymentsMiddleware, key: string) {
  const cols = Array.isArray(middleware.customColumns) ? middleware.customColumns : []
  return cols.find(c => c.key === key)
}

// Empty dep indices (workload metric columns don't use deps)
const noDeps = {} as Record<string, number>

describe('deploymentsMiddleware', () => {
  describe('customColumns structure', () => {
    test('has 2 custom columns: cpu_bar, mem_bar', () => {
      const cols = deploymentsMiddleware.customColumns
      expect(Array.isArray(cols)).toBe(true)
      expect(cols).toHaveLength(2)
      expect(cols![0].key).toBe('cpu_bar')
      expect(cols![1].key).toBe('mem_bar')
    })

    test('cpu_bar: insertAfter=ready, width=180px, meta.type=cpu', () => {
      const col = findColumn(deploymentsMiddleware, 'cpu_bar')!
      expect(col.insertAfter).toBe('ready')
      expect(col.width).toBe('180px')
      expect(col.meta?.type).toBe('cpu')
    })

    test('mem_bar: insertAfter=cpu_bar, width=180px, meta.type=mem', () => {
      const col = findColumn(deploymentsMiddleware, 'mem_bar')!
      expect(col.insertAfter).toBe('cpu_bar')
      expect(col.width).toBe('180px')
      expect(col.meta?.type).toBe('mem')
    })

    test('columnOrder includes ready, cpu_bar, mem_bar, age', () => {
      expect(deploymentsMiddleware.columnOrder).toEqual(['ready', 'cpu_bar', 'mem_bar', 'age'])
    })
  })

  describe('cpu_bar getValue', () => {
    test('returns cpu_usage string when metrics present', () => {
      const col = findColumn(deploymentsMiddleware, 'cpu_bar')!
      const row = rowWithMetrics(baseMetrics)
      expect(col.getValue!(row, noDeps)).toBe('2500m')
    })

    test('returns "-" when metrics absent (structuredData undefined)', () => {
      const col = findColumn(deploymentsMiddleware, 'cpu_bar')!
      const row = rowWithMetrics(null)
      expect(col.getValue!(row, noDeps)).toBe('-')
    })

    test('returns "-" when cpu_usage absent in metrics', () => {
      const col = findColumn(deploymentsMiddleware, 'cpu_bar')!
      const row = rowWithMetrics({ cpu_requests: '4000m' })
      expect(col.getValue!(row, noDeps)).toBe('-')
    })

    test('returns "-" when cpu_usage is "-" (degraded)', () => {
      const col = findColumn(deploymentsMiddleware, 'cpu_bar')!
      const row = rowWithMetrics({ cpu_usage: '-', cpu_requests: '4000m' })
      expect(col.getValue!(row, noDeps)).toBe('-')
    })
  })

  describe('cpu_bar sortValue (v2: explicit undefined check)', () => {
    test('returns millicores for "2500m"', () => {
      const col = findColumn(deploymentsMiddleware, 'cpu_bar')!
      const row = rowWithMetrics(baseMetrics)
      expect(col.sortValue!(row, noDeps)).toBe(2500)
    })

    test('returns 0 for "0" (not null — 0 is valid, means no CPU used)', () => {
      const col = findColumn(deploymentsMiddleware, 'cpu_bar')!
      const row = rowWithMetrics({ cpu_usage: '0', cpu_requests: '4000m' })
      // parseCpuValue('0') = 0 (valid), explicit undefined check preserves this
      expect(col.sortValue!(row, noDeps)).toBe(0)
    })

    test('returns null when cpu_usage is undefined', () => {
      const col = findColumn(deploymentsMiddleware, 'cpu_bar')!
      const row = rowWithMetrics({ cpu_requests: '4000m' })
      expect(col.sortValue!(row, noDeps)).toBeNull()
    })

    test('returns null when metrics absent', () => {
      const col = findColumn(deploymentsMiddleware, 'cpu_bar')!
      const row = rowWithMetrics(null)
      expect(col.sortValue!(row, noDeps)).toBeNull()
    })

    test('returns null when cpu_usage is "-" (degraded — not parseable)', () => {
      const col = findColumn(deploymentsMiddleware, 'cpu_bar')!
      const row = rowWithMetrics({ cpu_usage: '-', cpu_requests: '4000m' })
      // parseCpuValue('-') returns null; sortValue wraps the call
      // The explicit undefined check passes (not undefined), parseCpuValue returns null
      expect(col.sortValue!(row, noDeps)).toBeNull()
    })

    test('returns null when cpu_usage is "" (empty string — treated as absent)', () => {
      const col = findColumn(deploymentsMiddleware, 'cpu_bar')!
      const row = rowWithMetrics({ cpu_usage: '', cpu_requests: '4000m' })
      // Explicit check: m.cpu_usage === '' → return null
      expect(col.sortValue!(row, noDeps)).toBeNull()
    })

    test('returns large value for overcommit (cpu_usage > cpu_requests)', () => {
      const col = findColumn(deploymentsMiddleware, 'cpu_bar')!
      const row = rowWithMetrics({ cpu_usage: '8000m', cpu_requests: '4000m' })
      // Sorts by absolute usage, not ratio
      expect(col.sortValue!(row, noDeps)).toBe(8000)
    })
  })

  describe('mem_bar getValue', () => {
    test('returns memory_usage string when metrics present', () => {
      const col = findColumn(deploymentsMiddleware, 'mem_bar')!
      const row = rowWithMetrics(baseMetrics)
      expect(col.getValue!(row, noDeps)).toBe('4Gi')
    })

    test('returns "-" when metrics absent', () => {
      const col = findColumn(deploymentsMiddleware, 'mem_bar')!
      const row = rowWithMetrics(null)
      expect(col.getValue!(row, noDeps)).toBe('-')
    })

    test('returns "-" when memory_usage absent', () => {
      const col = findColumn(deploymentsMiddleware, 'mem_bar')!
      const row = rowWithMetrics({ cpu_requests: '4000m' })
      expect(col.getValue!(row, noDeps)).toBe('-')
    })
  })

  describe('mem_bar sortValue', () => {
    test('returns bytes for "4Gi"', () => {
      const col = findColumn(deploymentsMiddleware, 'mem_bar')!
      const row = rowWithMetrics(baseMetrics)
      expect(col.sortValue!(row, noDeps)).toBe(4 * 1024 ** 3)
    })

    test('returns null when memory_usage undefined', () => {
      const col = findColumn(deploymentsMiddleware, 'mem_bar')!
      const row = rowWithMetrics({ cpu_requests: '4000m' })
      expect(col.sortValue!(row, noDeps)).toBeNull()
    })

    test('returns null when memory_usage is "-" (degraded)', () => {
      const col = findColumn(deploymentsMiddleware, 'mem_bar')!
      const row = rowWithMetrics({ memory_usage: '-' })
      expect(col.sortValue!(row, noDeps)).toBeNull()
    })

    test('returns null when memory_usage is "" (empty string)', () => {
      const col = findColumn(deploymentsMiddleware, 'mem_bar')!
      const row = rowWithMetrics({ memory_usage: '' })
      expect(col.sortValue!(row, noDeps)).toBeNull()
    })
  })
})

describe('daemonsetsMiddleware', () => {
  test('has 5 custom columns: desired_c, current_c, ready_c, cpu_bar, mem_bar', () => {
    const cols = daemonsetsMiddleware.customColumns
    expect(Array.isArray(cols)).toBe(true)
    expect(cols).toHaveLength(5)
    const keys = cols!.map(c => c.key)
    expect(keys).toEqual(['desired_c', 'current_c', 'ready_c', 'cpu_bar', 'mem_bar'])
  })

  test('cpu_bar: insertAfter=ready_c (not ready — DaemonSets use ready_c)', () => {
    const col = daemonsetsMiddleware.customColumns!.find(c => c.key === 'cpu_bar')!
    expect(col.insertAfter).toBe('ready_c')
  })

  test('mem_bar: insertAfter=cpu_bar', () => {
    const col = daemonsetsMiddleware.customColumns!.find(c => c.key === 'mem_bar')!
    expect(col.insertAfter).toBe('cpu_bar')
  })

  test('columnOrder includes desired_c, current_c, ready_c, cpu_bar, mem_bar, age', () => {
    expect(daemonsetsMiddleware.columnOrder).toEqual([
      'desired_c', 'current_c', 'ready_c', 'cpu_bar', 'mem_bar', 'age',
    ])
  })

  test('cpu_bar getValue returns cpu_usage from structuredData', () => {
    const col = daemonsetsMiddleware.customColumns!.find(c => c.key === 'cpu_bar')!
    const row = rowWithMetrics(baseMetrics)
    expect(col.getValue!(row, noDeps)).toBe('2500m')
  })
})

describe('isWorkloadSlotKey', () => {
  test('matches apps/v1/deployments', () => {
    expect(isWorkloadSlotKey('apps/v1/deployments')).toBe(true)
  })
  test('matches apps/v1/statefulsets', () => {
    expect(isWorkloadSlotKey('apps/v1/statefulsets')).toBe(true)
  })
  test('matches apps/v1/daemonsets', () => {
    expect(isWorkloadSlotKey('apps/v1/daemonsets')).toBe(true)
  })
  test('matches with namespace suffix: apps/v1/deployments/ns:default', () => {
    expect(isWorkloadSlotKey('apps/v1/deployments/ns:default')).toBe(true)
  })
  test('rejects replicasets (not covered by WorkloadMetricsEnricher)', () => {
    expect(isWorkloadSlotKey('apps/v1/replicasets')).toBe(false)
  })
  test('rejects jobs', () => {
    expect(isWorkloadSlotKey('batch/v1/jobs')).toBe(false)
  })
  test('rejects pods', () => {
    expect(isWorkloadSlotKey('core/v1/pods/ns:default')).toBe(false)
  })
  test('rejects nodes', () => {
    expect(isWorkloadSlotKey('core/v1/nodes')).toBe(false)
  })
  test('rejects namespaces', () => {
    expect(isWorkloadSlotKey('core/v1/namespaces')).toBe(false)
  })
  test('rejects empty string', () => {
    expect(isWorkloadSlotKey('')).toBe(false)
  })
  test('rejects short slotKey (< 3 parts)', () => {
    expect(isWorkloadSlotKey('apps/v1')).toBe(false)
  })
})
