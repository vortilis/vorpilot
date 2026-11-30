/**
 * HealthHeroGauges.test.ts — Smoke tests for the triple-ring hero gauges.
 * Covers:
 *  - healthy render: node/pod counts + CPU percent centers, degraded=false rings.
 *  - pods center mirrors the nodes "healthy/total" shape; the phase breakdown
 *    (Healthy/CrashLoop/Pending/Failed/Total) surfaces in the per-gauge tooltip.
 *  - no-metrics per-gauge degraded: capacity===0 CPU/RAM shows the "—" center
 *    (degraded), while a populated gauge still shows its value — mixed state.
 */
import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import HealthHeroGauges from '../HealthHeroGauges.vue'
import NestedRingGauge from '../NestedRingGauge.vue'
import type { ResourceUsage } from '../../../lib/healthTypes'

const tooltipStubs = {
  Tooltip: { template: '<div><slot /></div>' },
  TooltipTrigger: { template: '<div><slot /></div>' },
  TooltipContent: { template: '<div><slot /></div>' },
}

const usage = (o: Partial<ResourceUsage>): ResourceUsage =>
  ({ usage: 0, capacity: 0, requests: 0, usagePercent: 0, ...o })

function mountHero(props: {
  nodeSummary: { ready: number; total: number }
  podSummary: { running: number; pending: number; failed: number; crashLooping: never[]; pendingPods: never[]; podsCapacity?: number }
  cpuTotal: ResourceUsage
  ramTotal: ResourceUsage
}) {
  return mount(HealthHeroGauges, { props, global: { stubs: tooltipStubs } })
}

describe('HealthHeroGauges render states', () => {
  test('healthy cluster shows node/pod counts and CPU/RAM percents', () => {
    const wrapper = mountHero({
      nodeSummary: { ready: 3, total: 5 },
      // current = running+pending+failed = 10; ceiling = podsCapacity = 20 → outer ring = 50%
      podSummary: { running: 8, pending: 1, failed: 1, crashLooping: [], pendingPods: [], podsCapacity: 20 },
      cpuTotal: usage({ usage: 50, capacity: 100, requests: 40, usagePercent: 50 }),
      ramTotal: usage({ usage: 30, capacity: 100, requests: 20, usagePercent: 30 }),
    })
    const text = wrapper.text()
    expect(text).toContain('3/5')     // nodes ready/total
    expect(text).toContain('10/20')   // pods current/ceiling (Σ pods_capacity)
    expect(text).toContain('50%')     // CPU usagePercent
    expect(text).toContain('30%')     // RAM usagePercent
    // pods = one segmented ring; healthy sector fills healthy/ceiling = 8/20 (fraction of the
    // pod limit, not of the current count), remainder = free slots
    const podsSegments = wrapper.findAllComponents(NestedRingGauge)[1].props('segments') ?? []
    expect(podsSegments[0].frac).toBeCloseTo(0.4)
    // per-gauge tooltip breakdown (stubs render slot content inline)
    expect(text).toContain('Healthy')
    expect(text).toContain('Capacity')
    expect(text).toContain('Requests')
    expect(wrapper.html()).not.toContain('NaN')
  })

  test('pods gauge falls back to current count when capacity is unknown', () => {
    const wrapper = mountHero({
      nodeSummary: { ready: 2, total: 2 },
      // no podsCapacity → ceiling falls back to current (4) → center "4/4", no NaN/empty
      podSummary: { running: 4, pending: 0, failed: 0, crashLooping: [], pendingPods: [] },
      cpuTotal: usage({ usage: 1, capacity: 100, requests: 1, usagePercent: 1 }),
      ramTotal: usage({ usage: 1, capacity: 100, requests: 1, usagePercent: 1 }),
    })
    expect(wrapper.text()).toContain('4/4')
    expect(wrapper.html()).not.toContain('NaN')
  })

  test('no-metrics CPU/RAM (capacity===0) render the "—" degraded center', () => {
    const wrapper = mountHero({
      nodeSummary: { ready: 2, total: 2 },
      podSummary: { running: 4, pending: 0, failed: 0, crashLooping: [], pendingPods: [] },
      cpuTotal: usage({}),  // capacity 0 → degraded
      ramTotal: usage({}),  // capacity 0 → degraded
    })
    const text = wrapper.text()
    expect(text).toContain('—')     // degraded CPU/RAM center dash
    expect(text).toContain('2/2')   // nodes still populated (mixed state)
    expect(wrapper.html()).not.toContain('NaN')
  })
})
