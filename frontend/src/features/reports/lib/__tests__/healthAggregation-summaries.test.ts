/**
 * healthAggregation-summaries.test.ts — Unit tests for the panel-header summaries.
 * Covers: summarizeNodeDisks (peak pre-filter, capacity guard, no-disks),
 * summarizeServiceHealth (ring/badge invariant).
 */
import { describe, test, expect } from 'vitest'
import { summarizeNodeDisks, summarizeServiceHealth, analyzeServiceEndpoints } from '../healthAggregation'
import { makeNodeStats, makeService } from './healthAggregation-helpers'
import type { ResourceRow } from '@/services/adapters/types-core'

describe('summarizeNodeDisks peak is pre-filter', () => {
  test('peak reflects the highest usage across ALL nodes, not just ≥70% ones', () => {
    const nodes = [
      makeNodeStats({ nodeName: 'a', fs: { usedBytes: 30, capacityBytes: 100, availableBytes: 70 } }), // 30%
      makeNodeStats({ nodeName: 'b', fs: { usedBytes: 55, capacityBytes: 100, availableBytes: 45 } }), // 55%
    ]
    expect(summarizeNodeDisks(nodes)).toEqual({ total: 2, peakPercent: 55 })
  })
  test('capacityBytes>0 guard excludes no-metrics nodes', () => {
    const nodes = [
      makeNodeStats({ nodeName: 'a', fs: { usedBytes: 0, capacityBytes: 0, availableBytes: 0 } }),      // excluded
      makeNodeStats({ nodeName: 'b', fs: { usedBytes: 80, capacityBytes: 100, availableBytes: 20 } }),  // 80%
    ]
    expect(summarizeNodeDisks(nodes)).toEqual({ total: 1, peakPercent: 80 })
  })
  test('no disks → { total: 0, peakPercent: 0 }', () => {
    expect(summarizeNodeDisks([])).toEqual({ total: 0, peakPercent: 0 })
  })
})

describe('summarizeServiceHealth invariant', () => {
  const svc = (name: string, selector: Record<string, string> | undefined, ready: number, total: number): ResourceRow =>
    makeService({
      name,
      structuredData: selector
        ? { selector, endpoints: Array.from({ length: total }, (_, i) => ({ ip: `10.0.0.${i}`, port: 8080, ready: i < ready })) }
        : {},
    })

  test('monitoredHealthy = monitoredTotal − issues.length; allTotal = rows.length', () => {
    const rows = [
      svc('healthy', { app: 'a' }, 2, 2),   // monitored, healthy
      svc('dead', { app: 'b' }, 0, 3),      // monitored, issue (dead)
      svc('external', undefined, 0, 0),     // selectorless → excluded from monitoredTotal
    ]
    const issues = analyzeServiceEndpoints(rows).length
    const s = summarizeServiceHealth(rows)
    expect(s.monitoredTotal).toBe(2)                       // only the two with selector
    expect(s.monitoredTotal - s.monitoredHealthy).toBe(issues)  // strict invariant
    expect(s.monitoredHealthy).toBe(1)
    expect(s.allTotal).toBe(3)                             // rows.length incl. selectorless
  })
  test('empty rows → all zero', () => {
    expect(summarizeServiceHealth([])).toEqual({ monitoredTotal: 0, monitoredHealthy: 0, allTotal: 0 })
  })
})
