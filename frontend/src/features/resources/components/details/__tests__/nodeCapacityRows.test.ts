/**
 * nodeCapacityRows.test.ts — Unit tests for the node Capacity table's pure view logic.
 *
 * Three suites:
 *  1. formatNodeAllocationCell — per-kind formatting (cpu/memory/count), readiness "—",
 *     the num===0 → "0%" rule, milli-canonicalisation regression, decimalSI count fallback.
 *  2. isRequestable — container-requestable vs node-scheduling resources.
 *  3. buildCapacityRows — generic Requests/Limits over all resource types, the version-skew
 *     fallback, and the readiness / non-requestable / genuine-zero cases.
 */
import { describe, test, expect } from 'vitest'
import type { NodeMetricsMap } from '@/composables/useNodeMetrics'
import {
  formatNodeAllocationCell,
  formatNodeUsageCell,
  isRequestable,
  buildCapacityRows,
} from '../nodeCapacityRows'

const findRow = (rows: ReturnType<typeof buildCapacityRows>, resource: string) =>
  rows.find(r => r.resource === resource)

// ============================================================
// 1. formatNodeAllocationCell
// ============================================================

describe('formatNodeAllocationCell', () => {
  // ---- readiness / unparseable (existing contract, resourceKey = 'cpu'/'memory') ----
  test('absent value → em-dash (readiness)', () => {
    expect(formatNodeAllocationCell(undefined, '80', 'cpu')).toBe('—')
    expect(formatNodeAllocationCell(null as unknown as undefined, '80', 'cpu')).toBe('—')
  })

  test('unparseable value → em-dash', () => {
    expect(formatNodeAllocationCell('<none>', '80', 'cpu')).toBe('—')
  })

  test('cpu requests with pct of allocatable', () => {
    // 12500m / 80 cores = 15.6% → 16%
    expect(formatNodeAllocationCell('12500m', '80', 'cpu')).toBe('12.50 (16%)')
  })

  test('milli-canonicalized memory (regression 68a2e4c0) → Gi not Ti', () => {
    const out = formatNodeAllocationCell('11980538931200m', '754Gi', 'memory')
    expect(out).toContain('Gi')
    expect(out.startsWith('11.')).toBe(true) // ~11.16Gi, not ~11 Ti / raw bytes
  })

  test('missing / zero allocatable → pct em-dash (non-zero numerator)', () => {
    expect(formatNodeAllocationCell('500m', undefined, 'cpu')).toBe('500m (—)')
    expect(formatNodeAllocationCell('500m', '0', 'cpu')).toBe('500m (—)')
  })

  test('numeric value is coerced via String()', () => {
    expect(formatNodeAllocationCell(0 as unknown as string, '80', 'cpu')).toBe('0m (0%)')
  })

  // ---- num === 0 → 0% (even when allocatable is 0 / absent) ----
  test('genuine zero formats as 0% per kind', () => {
    expect(formatNodeAllocationCell('0', '80', 'cpu')).toBe('0m (0%)')
    expect(formatNodeAllocationCell('0', '754Gi', 'memory')).toBe('0Mi (0%)')
  })

  test('zero with zero/absent allocatable → 0% not em-dash (unused hugepages)', () => {
    expect(formatNodeAllocationCell('0', '0', 'hugepages-2Mi')).toBe('0Mi (0%)')
    expect(formatNodeAllocationCell('0', undefined, 'hugepages-2Mi')).toBe('0Mi (0%)')
  })

  // ---- memory-like resources (ephemeral-storage, hugepages) use the bytes formatter ----
  test('ephemeral-storage uses the memory (bytes) formatter', () => {
    // 430180Mi / 860360Mi = 50%; 430180Mi ≥ 10000Mi → Gi
    expect(formatNodeAllocationCell('430180Mi', '860360Mi', 'ephemeral-storage')).toBe('420.10Gi (50%)')
  })

  // ---- count (GPU / extended) → unitless integer ----
  test('count resource (GPU) → integer + pct', () => {
    expect(formatNodeAllocationCell('4', '8', 'nvidia.com/gpu')).toBe('4 (50%)')
    expect(formatNodeAllocationCell('0', '8', 'nvidia.com/gpu')).toBe('0 (0%)')
  })

  test('count unparseable → em-dash', () => {
    expect(formatNodeAllocationCell('<none>', '8', 'nvidia.com/gpu')).toBe('—')
  })

  test('count with decimalSI suffix (large summed count) → number, not em-dash', () => {
    // Number("1k") is NaN → decimalSI fallback → 1000; 1000/2000 = 50%
    expect(formatNodeAllocationCell('1k', '2k', 'nvidia.com/gpu')).toBe('1000 (50%)')
  })
})

// ============================================================
// 1b. formatNodeUsageCell
// ============================================================

describe('formatNodeUsageCell', () => {
  test('pods % with node % in parens', () => {
    // 3800m/8 cores = 47.5% → 48%; 3950m/8 = 49.4% → 49%
    expect(formatNodeUsageCell('3800m', '3950m', '8', 'cpu')).toBe('48% (49%)')
    expect(formatNodeUsageCell('8Gi', '8.5Gi', '15Gi', 'memory')).toBe('53% (57%)')
  })

  test('no node-level sample → pods % alone (skew-safe)', () => {
    expect(formatNodeUsageCell('3800m', undefined, '8', 'cpu')).toBe('48%')
  })

  test('absent / unparseable pods usage → em-dash', () => {
    expect(formatNodeUsageCell(undefined, '3950m', '8', 'cpu')).toBe('—')
    expect(formatNodeUsageCell('<unknown>', '3950m', '8', 'cpu')).toBe('—')
  })

  test('no allocatable base → em-dash', () => {
    expect(formatNodeUsageCell('3800m', undefined, undefined, 'cpu')).toBe('—')
  })

  test('idle node → 0%', () => {
    expect(formatNodeUsageCell('0', undefined, '8', 'cpu')).toBe('0%')
    expect(formatNodeUsageCell('0', '0', '8', 'cpu')).toBe('0% (0%)')
  })
})

// ============================================================
// 2. isRequestable
// ============================================================

describe('isRequestable', () => {
  test('core container resources are requestable', () => {
    for (const k of ['cpu', 'memory', 'ephemeral-storage', 'hugepages-2Mi', 'hugepages-1Gi']) {
      expect(isRequestable(k)).toBe(true)
    }
  })

  test('vendor extended resources (slash domain) are requestable', () => {
    expect(isRequestable('nvidia.com/gpu')).toBe(true)
    expect(isRequestable('amd.com/gpu')).toBe(true)
  })

  test('node-scheduling resources are NOT requestable', () => {
    expect(isRequestable('pods')).toBe(false)
    expect(isRequestable('attachable-volumes-aws-ebs')).toBe(false)
    expect(isRequestable('attachable-volumes-csi-hostpath')).toBe(false)
  })

  test('a resource present in the requests/limits map counts as requestable', () => {
    expect(isRequestable('example.com-widget', { 'example.com-widget': '2' })).toBe(true)
    expect(isRequestable('example.com-widget', undefined, { 'example.com-widget': '2' })).toBe(true)
  })
})

// ============================================================
// 3. buildCapacityRows
// ============================================================

const STATUS = {
  capacity: {
    cpu: '8',
    memory: '16Gi',
    pods: '110',
    'ephemeral-storage': '100Gi',
    'nvidia.com/gpu': '8',
    'attachable-volumes-aws-ebs': '39',
    'hugepages-2Mi': '0',
  },
  allocatable: {
    cpu: '8',
    memory: '15Gi',
    pods: '110',
    'ephemeral-storage': '90Gi',
    'nvidia.com/gpu': '8',
    'attachable-volumes-aws-ebs': '39',
    'hugepages-2Mi': '0',
  },
}

const METRICS: NodeMetricsMap = {
  // flat (backward-compat, used by the skew fallback path)
  cpu_requests: '2000m',
  cpu_limits: '4000m',
  cpu_allocatable: '8',
  memory_requests: '4Gi',
  memory_limits: '8Gi',
  memory_allocatable: '15Gi',
  // usage (flat only — no nested usage map): pod-summed + node-level
  cpu_usage: '2000m',
  cpu_usage_node: '2100m',
  memory_usage: '3Gi',
  memory_usage_node: '3.4Gi',
  // nested
  requests: { cpu: '2000m', memory: '4Gi', 'ephemeral-storage': '10Gi', 'nvidia.com/gpu': '4' },
  limits: { cpu: '4000m', memory: '8Gi' },
  allocatable: {
    cpu: '8',
    memory: '15Gi',
    'ephemeral-storage': '90Gi',
    'nvidia.com/gpu': '8',
    'attachable-volumes-aws-ebs': '39',
    pods: '110',
    'hugepages-2Mi': '0',
  },
}

describe('buildCapacityRows', () => {
  test('empty / missing status.capacity → []', () => {
    expect(buildCapacityRows(undefined, METRICS)).toEqual([])
    expect(buildCapacityRows({}, METRICS)).toEqual([])
  })

  test('nested requests/limits fill cpu, memory, ephemeral-storage and GPU', () => {
    const rows = buildCapacityRows(STATUS, METRICS)
    expect(findRow(rows, 'cpu')).toMatchObject({ requests: '2.00 (25%)', limits: '4.00 (50%)' })
    expect(findRow(rows, 'memory')).toMatchObject({ requests: '4096Mi (27%)', limits: '8192Mi (53%)' })
    expect(findRow(rows, 'ephemeral-storage')?.requests).toBe('10.00Gi (11%)')
    expect(findRow(rows, 'nvidia.com/gpu')?.requests).toBe('4 (50%)')
  })

  test('base % comes from metrics.allocatable[key]', () => {
    // cpu allocatable 8 cores → 2000m/8000m = 25%
    expect(findRow(buildCapacityRows(STATUS, METRICS), 'cpu')?.requests).toBe('2.00 (25%)')
  })

  test('usage column: pods % with node % in parens, cpu/memory only', () => {
    const rows = buildCapacityRows(STATUS, METRICS)
    expect(findRow(rows, 'cpu')?.usage).toBe('25% (26%)') // 2000m/8=25%, 2100m/8≈26%
    expect(findRow(rows, 'memory')?.usage).toBe('20% (23%)') // 3Gi/15=20%, 3.4Gi/15≈23%
    expect(findRow(rows, 'ephemeral-storage')?.usage).toBe('—')
    expect(findRow(rows, 'nvidia.com/gpu')?.usage).toBe('—')
    expect(findRow(rows, 'pods')?.usage).toBe('—')
  })

  test('pods and node-scheduling resources render "—" for Requests/Limits', () => {
    const rows = buildCapacityRows(STATUS, METRICS)
    expect(findRow(rows, 'pods')).toMatchObject({ requests: '—', limits: '—' })
    expect(findRow(rows, 'attachable-volumes-aws-ebs')).toMatchObject({ requests: '—', limits: '—' })
  })

  test('requestable resource absent from the map (enricher ready) → genuine 0 (0%)', () => {
    const rows = buildCapacityRows(STATUS, METRICS)
    // hugepages-2Mi is requestable but no pod requests it → "0Mi (0%)"
    expect(findRow(rows, 'hugepages-2Mi')).toMatchObject({ requests: '0Mi (0%)', limits: '0Mi (0%)' })
    // ephemeral-storage requested but no limit set → limit "0Mi (0%)"
    expect(findRow(rows, 'ephemeral-storage')?.limits).toBe('0Mi (0%)')
    // GPU requested but no limit set → limit "0 (0%)"
    expect(findRow(rows, 'nvidia.com/gpu')?.limits).toBe('0 (0%)')
  })

  test('metrics === null (enricher not ready) → all Usage/Requests/Limits "—"', () => {
    const rows = buildCapacityRows(STATUS, null)
    for (const r of rows) {
      expect(r.usage).toBe('—')
      expect(r.requests).toBe('—')
      expect(r.limits).toBe('—')
    }
    // Capacity/Allocatable columns still populate from status
    expect(findRow(rows, 'cpu')?.capacity).toBe('8.00')
  })

  test('fully-nil requests map (enricher ready) → requestable rows show 0 (0%)', () => {
    // allocatable+limits present (hasNested), but no requests map at all
    const m: NodeMetricsMap = { limits: { cpu: '4000m' }, allocatable: { cpu: '8' } }
    expect(findRow(buildCapacityRows(STATUS, m), 'cpu')?.requests).toBe('0m (0%)')
  })

  test('partial requests map → other requestable rows show 0 (0%), not "—"', () => {
    const m: NodeMetricsMap = { requests: { cpu: '2000m' }, allocatable: { cpu: '8', memory: '15Gi' } }
    const rows = buildCapacityRows(STATUS, m)
    expect(findRow(rows, 'cpu')?.requests).toBe('2.00 (25%)')
    expect(findRow(rows, 'memory')?.requests).toBe('0Mi (0%)')
  })

  test('version skew: no nested maps → cpu/memory from flat keys, others "—"', () => {
    const flatOnly: NodeMetricsMap = {
      cpu_requests: '2500m',
      cpu_limits: '4000m',
      cpu_allocatable: '8',
      cpu_usage: '2000m', // usage present, but no cpu_usage_node (pre-usage-node Scout)
      memory_requests: '4Gi',
      memory_limits: '8Gi',
      memory_allocatable: '16Gi',
    }
    const rows = buildCapacityRows(STATUS, flatOnly)
    expect(findRow(rows, 'cpu')).toMatchObject({ requests: '2.50 (31%)', limits: '4.00 (50%)' })
    expect(findRow(rows, 'memory')?.requests).toBe('4096Mi (25%)')
    // usage degrades to pods % alone when no node-level key is present
    expect(findRow(rows, 'cpu')?.usage).toBe('25%')
    // no nested → non-cpu/memory resources honestly show "—" (not a false 0)
    expect(findRow(rows, 'ephemeral-storage')).toMatchObject({ requests: '—', limits: '—' })
    expect(findRow(rows, 'nvidia.com/gpu')).toMatchObject({ requests: '—', limits: '—' })
  })
})
