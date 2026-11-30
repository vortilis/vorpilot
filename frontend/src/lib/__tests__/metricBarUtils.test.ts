/**
 * metricBarUtils.test.ts — Unit tests for metric bar utility functions
 *
 * Tests: color determination, percentage calculations, pod count formatting.
 * All functions are pure and importable from lib/metricBarUtils.ts.
 */

import { describe, test, expect } from 'vitest'
import { parseCpuValue, parseMemValue } from '@/lib/k8sResourceParsers'
import {
  getNodeBarColor,
  getNodeBarCssColor,
  getNodeFillPercent,
  getNodeRequestMarkPercent,
  getPodCountColorClass,
  getPodCountDisplayText,
  getNsBarColor,
  getNsBarCssColor,
  aggregateNsQuota,
} from '../metricBarUtils'

describe('getNodeBarColor (4-state logic)', () => {
  const alloc = parseCpuValue('15800m')! // 15800

  test('usage < requests → success', () => {
    const usage = parseCpuValue('1000m')!
    const req = parseCpuValue('4000m')!
    expect(getNodeBarColor(usage, req, alloc)).toBe('success')
  })

  test('usage == requests → warning', () => {
    const usage = parseCpuValue('4000m')!
    const req = parseCpuValue('4000m')!
    expect(getNodeBarColor(usage, req, alloc)).toBe('warning')
  })

  test('usage > requests && < 90% alloc → warning', () => {
    const usage = parseCpuValue('12000m')! // 75.9%
    const req = parseCpuValue('4000m')!
    expect(getNodeBarColor(usage, req, alloc)).toBe('warning')
  })

  test('usage >= 90% && < 99% alloc → error', () => {
    const usage = parseCpuValue('14500m')! // 91.8%
    const req = parseCpuValue('4000m')!
    expect(getNodeBarColor(usage, req, alloc)).toBe('error')
  })

  test('usage >= 99% alloc → error-striped', () => {
    const usage = parseCpuValue('15700m')! // 99.4%
    const req = parseCpuValue('4000m')!
    expect(getNodeBarColor(usage, req, alloc)).toBe('error-striped')
  })

  test('overcommit (usage > alloc) → error-striped', () => {
    const usage = parseCpuValue('16500m')! // 104%
    const req = parseCpuValue('4000m')!
    expect(getNodeBarColor(usage, req, alloc)).toBe('error-striped')
  })

  test('no requests (null) → threshold-based', () => {
    const usage = parseCpuValue('5000m')!
    expect(getNodeBarColor(usage, null, alloc)).toBe('warning') // 5000 >= 0, < 90%
  })
})

describe('getNodeBarCssColor', () => {
  test('success → var(--status-success)', () => {
    expect(getNodeBarCssColor('success')).toBe('var(--status-success)')
  })
  test('warning → var(--status-warning)', () => {
    expect(getNodeBarCssColor('warning')).toBe('var(--status-warning)')
  })
  test('error → var(--status-error)', () => {
    expect(getNodeBarCssColor('error')).toBe('var(--status-error)')
  })
  test('error-striped → var(--status-error)', () => {
    expect(getNodeBarCssColor('error-striped')).toBe('var(--status-error)')
  })
})

describe('getNodeFillPercent', () => {
  test('normal usage → correct percent', () => {
    const usage = parseCpuValue('2500m')!
    const alloc = parseCpuValue('15800m')!
    expect(getNodeFillPercent(usage, alloc)).toBeCloseTo(15.82, 1)
  })

  test('overcommit → capped at 100%', () => {
    const usage = parseCpuValue('16500m')!
    const alloc = parseCpuValue('15800m')!
    expect(getNodeFillPercent(usage, alloc)).toBe(100)
  })
})

describe('getNodeRequestMarkPercent', () => {
  test('requests within range → correct position', () => {
    const req = parseCpuValue('4000m')!
    const alloc = parseCpuValue('15800m')!
    expect(getNodeRequestMarkPercent(req, alloc)).toBeCloseTo(25.32, 1)
  })

  test('requests > alloc → capped at 100%', () => {
    const req = parseCpuValue('20000m')!
    const alloc = parseCpuValue('15800m')!
    expect(getNodeRequestMarkPercent(req, alloc)).toBe(100)
  })

  test('no requests (null) → null', () => {
    const alloc = parseCpuValue('15800m')!
    expect(getNodeRequestMarkPercent(null, alloc)).toBeNull()
  })

  test('requests = 0 → null', () => {
    expect(getNodeRequestMarkPercent(0, 100)).toBeNull()
  })
})

describe('getPodCountColorClass', () => {
  test('ratio < 0.8 → text-foreground', () => {
    expect(getPodCountColorClass(0.42)).toBe('text-foreground') // 42/110 = 38.2%
  })

  test('ratio >= 0.8 && < 0.95 → text-status-warning', () => {
    expect(getPodCountColorClass(0.8)).toBe('text-status-warning')
    expect(getPodCountColorClass(0.88)).toBe('text-status-warning')
  })

  test('ratio >= 0.95 → text-status-error', () => {
    expect(getPodCountColorClass(0.95)).toBe('text-status-error')
    expect(getPodCountColorClass(1.05)).toBe('text-status-error') // overcommit
  })

  test('null ratio → text-foreground', () => {
    expect(getPodCountColorClass(null)).toBe('text-foreground')
  })
})

describe('getPodCountDisplayText', () => {
  test('normal case → "42/110"', () => {
    expect(getPodCountDisplayText(42, 110)).toBe('42/110')
  })

  test('pod_count = 0 → "0/110"', () => {
    expect(getPodCountDisplayText(0, 110)).toBe('0/110')
  })

  test('pods_capacity = 0 → count only (no "/0")', () => {
    expect(getPodCountDisplayText(5, 0)).toBe('5')
  })

  test('null podCount → empty string', () => {
    expect(getPodCountDisplayText(null, 110)).toBe('')
  })

  test('null podsCapacity → empty string', () => {
    expect(getPodCountDisplayText(42, null)).toBe('')
  })
})

describe('parseMemValue integration (via getNodeBarColor)', () => {
  test('memory values parsed correctly for color logic', () => {
    const usage = parseMemValue('4Gi')!
    const requests = parseMemValue('2Gi')!
    const alloc = parseMemValue('16Gi')!
    // usage (4Gi) >= requests (2Gi), usage (4Gi) < 90% of alloc (14.4Gi) → warning
    expect(getNodeBarColor(usage, requests, alloc)).toBe('warning')
  })
})

describe('getNsBarColor', () => {
  // requestNum = 4000 (millicores)
  test('below 80% → success', () => {
    expect(getNsBarColor(500, 4000)).toBe('success')   // 12.5%
    expect(getNsBarColor(2500, 4000)).toBe('success')  // 62.5%
    expect(getNsBarColor(3199, 4000)).toBe('success')  // 79.975% (just under 80%)
  })

  test('exactly 80% → warning', () => {
    expect(getNsBarColor(3200, 4000)).toBe('warning')  // 80.0%
  })

  test('80-95% → warning', () => {
    expect(getNsBarColor(3300, 4000)).toBe('warning')  // 82.5%
    expect(getNsBarColor(3799, 4000)).toBe('warning')  // 94.975%
  })

  test('exactly 95% → error', () => {
    expect(getNsBarColor(3800, 4000)).toBe('error')    // 95.0%
  })

  test('exactly 100% (= requests) → error', () => {
    expect(getNsBarColor(4000, 4000)).toBe('error')    // 100.0%
  })

  test('above 100% (overcommit) → error-striped', () => {
    expect(getNsBarColor(3900, 4000)).toBe('error')    // 97.5% (just under 100%)
    expect(getNsBarColor(4001, 4000)).toBe('error-striped')  // 100.025% (overcommit)
    expect(getNsBarColor(5000, 4000)).toBe('error-striped')  // 125% (overcommit)
  })

  test('usage = 0 → success', () => {
    expect(getNsBarColor(0, 4000)).toBe('success')
  })
})

describe('getNsBarCssColor', () => {
  test('success → --status-success', () => {
    expect(getNsBarCssColor('success')).toBe('var(--status-success)')
  })
  test('warning → --status-warning', () => {
    expect(getNsBarCssColor('warning')).toBe('var(--status-warning)')
  })
  test('error → --status-error', () => {
    expect(getNsBarCssColor('error')).toBe('var(--status-error)')
  })
  test('error-striped → --status-error (striped via CSS class)', () => {
    expect(getNsBarCssColor('error-striped')).toBe('var(--status-error)')
  })
})

describe('aggregateNsQuota', () => {
  // Use real parseCpuValue (already imported at top of file) instead of mock —
  // tests the actual integration path used by namespaces.ts middleware.

  test('returns zeros when quotas undefined', () => {
    expect(aggregateNsQuota(undefined, 'requests.cpu', parseCpuValue)).toEqual({ usedTotal: 0, hardTotal: 0 })
  })

  test('returns zeros when quotas empty', () => {
    expect(aggregateNsQuota([], 'requests.cpu', parseCpuValue)).toEqual({ usedTotal: 0, hardTotal: 0 })
  })

  test('aggregates single quota', () => {
    const quotas = [{ hard: { 'requests.cpu': '10' }, used: { 'requests.cpu': '4500m' } }]
    const result = aggregateNsQuota(quotas, 'requests.cpu', parseCpuValue)
    expect(result.hardTotal).toBe(10000)
    expect(result.usedTotal).toBe(4500)
  })

  test('sums multiple quotas', () => {
    const quotas = [
      { hard: { 'requests.cpu': '5' }, used: { 'requests.cpu': '2000m' } },
      { hard: { 'requests.cpu': '5' }, used: { 'requests.cpu': '1000m' } },
    ]
    const result = aggregateNsQuota(quotas, 'requests.cpu', parseCpuValue)
    expect(result.hardTotal).toBe(10000)
    expect(result.usedTotal).toBe(3000)
  })

  test('skips quota without matching key', () => {
    const quotas = [{ hard: { 'limits.cpu': '10' }, used: { 'limits.cpu': '5' } }]
    const result = aggregateNsQuota(quotas, 'requests.cpu', parseCpuValue)
    expect(result).toEqual({ usedTotal: 0, hardTotal: 0 })
  })

  test('handles missing hard/used gracefully', () => {
    const quotas = [{ hard: { 'requests.cpu': '10' } }]
    const result = aggregateNsQuota(quotas, 'requests.cpu', parseCpuValue)
    expect(result.hardTotal).toBe(10000)
    expect(result.usedTotal).toBe(0)
  })
})
