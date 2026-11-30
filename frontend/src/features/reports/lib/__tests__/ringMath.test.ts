/**
 * ringMath.test.ts — Unit tests for the ring/gauge leaf helpers.
 * Covers: ringFraction guards, countRingColor, resourceRingColor parity,
 * countAlertSeverity resources+extras.
 */
import { describe, test, expect } from 'vitest'
import { ringFraction, countRingColor, resourceRingColor, countAlertSeverity } from '../ringMath'
import { getNodeBarColor, getNodeBarCssColor } from '@/lib/metricBarUtils'
import type { EventGroup, PodInfo, ResourceUsage } from '../healthTypes'

const ref_ = (name: string): { name: string; namespace: string; kind: string; count: number } =>
  ({ name, namespace: 'default', kind: 'Pod', count: 1 })
const group = (severity: 'critical' | 'warning', resources: string[]): EventGroup => ({
  reason: 'X', severity, category: 'runtime', count: resources.length,
  lastTimestamp: new Date(0), affectedResources: resources.map(ref_),
})
const pod = (name: string): PodInfo => ({ name, namespace: 'default', restartCount: 1 })

describe('ringFraction clamps and guards', () => {
  test('div0 → 0', () => expect(ringFraction(5, 0)).toBe(0))
  test('negative → 0', () => expect(ringFraction(-3, 10)).toBe(0))
  test('> denominator → capped at 1', () => expect(ringFraction(20, 10)).toBe(1))
  test('normal case = num/den', () => expect(ringFraction(3, 12)).toBeCloseTo(0.25))
  test('NaN inputs → 0', () => expect(ringFraction(NaN, 10)).toBe(0))
})

describe('count-ring color selection', () => {
  test('zero problems → success', () => expect(countRingColor(0, 6)).toBe('var(--status-success)'))
  test('some problems → warning', () => expect(countRingColor(2, 6)).toBe('var(--status-warning)'))
  test('all problems → error', () => expect(countRingColor(6, 6)).toBe('var(--status-error)'))
  test('empty total → success', () => expect(countRingColor(0, 0)).toBe('var(--status-success)'))
})

describe('CPU/RAM color delegates to getNodeBarColor', () => {
  test('same 4-state result incl. overcommit as metricBarUtils', () => {
    const cases: ResourceUsage[] = [
      { usage: 1, capacity: 10, requests: 4, usagePercent: 10 },   // success (usage<req)
      { usage: 7, capacity: 10, requests: 4, usagePercent: 70 },   // warning
      { usage: 9.5, capacity: 10, requests: 4, usagePercent: 95 }, // error
      { usage: 11, capacity: 10, requests: 4, usagePercent: 110 }, // error-striped (overcommit)
    ]
    for (const u of cases) {
      const expected = getNodeBarCssColor(getNodeBarColor(u.usage, u.requests > 0 ? u.requests : null, u.capacity))
      expect(resourceRingColor(u)).toBe(expected)
    }
  })
})

describe('alert severity count = resources + extras', () => {
  test('crit = Σ critical affectedResources + crashLooping; warn = Σ warning + pending', () => {
    const groups = [group('critical', ['a', 'b']), group('warning', ['c'])]
    const crash = [pod('x')]
    const pending = [pod('y'), pod('z')]
    expect(countAlertSeverity(groups, crash, pending)).toEqual({ crit: 2 + 1, warn: 1 + 2 })
  })
  test('empty groups + zero extras → {crit:0, warn:0}', () => {
    expect(countAlertSeverity([], [], [])).toEqual({ crit: 0, warn: 0 })
  })
})
