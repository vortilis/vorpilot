/**
 * NestedRingGauge.test.ts — Smoke tests for the SVG ring renderer + hero.
 * Covers: notch=0 closed donut, degraded outer-ring-only,
 * segmented mode (one ring, N status sectors + track remainder),
 * HealthHeroGauges empty-cluster no-throw.
 */
import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import NestedRingGauge from '../NestedRingGauge.vue'
import HealthHeroGauges from '../HealthHeroGauges.vue'

const tooltipStubs = {
  Tooltip: { template: '<div><slot /></div>' },
  TooltipTrigger: { template: '<div><slot /></div>' },
  TooltipContent: { template: '<div><slot /></div>' },
}

describe('notch=0 renders a closed donut', () => {
  test('draws <circle>, not a collapsed start==end arc', () => {
    const wrapper = mount(NestedRingGauge, {
      props: { rings: [{ frac: 0.5, color: 'var(--status-success)' }], notch: 0, size: 38, thickness: 5 },
    })
    expect(wrapper.findAll('circle').length).toBeGreaterThanOrEqual(2) // track + fill
    // no path arc used in closed mode
    expect(wrapper.findAll('path').length).toBe(0)
  })
})

describe('segmented mode draws one ring of status sectors', () => {
  test('renders a track + one arc per non-zero segment, ignores concentric rings', () => {
    const wrapper = mount(NestedRingGauge, {
      props: {
        rings: [{ frac: 1, color: 'var(--muted-foreground)' }],  // must be ignored when segments present
        segments: [
          { frac: 0.5, color: 'var(--status-success)' },  // healthy
          { frac: 0, color: 'var(--status-error)' },      // crashloop — zero, skipped
          { frac: 0.1, color: 'var(--status-warning)' },  // pending
        ],
        notch: 135, size: 150,
      },
    })
    const paths = wrapper.findAll('path')
    // 1 track + 2 non-zero segment arcs (the frac=0 segment is skipped); concentric ring NOT drawn
    expect(paths.length).toBe(3)
    expect(wrapper.html()).not.toContain('NaN')
  })

  test('minSegmentDeg floors a tiny sector so a lone problem pod stays visible', () => {
    // one healthy pod + one crashloop among a huge ceiling → crash frac ≈ 0.0005
    const tiny = [
      { frac: 0.5, color: 'var(--status-success)' },
      { frac: 0.0005, color: 'var(--status-error)' },
    ]
    const seg = (minSegmentDeg: number) =>
      mount(NestedRingGauge, { props: { rings: [], segments: tiny, minSegmentDeg, notch: 135, size: 150 } })
        .findAll('path')[2].attributes('d')   // [0]=track, [1]=healthy, [2]=crash

    // Without a floor the crash arc is a sub-degree sliver; with a 40° floor its geometry differs.
    expect(seg(0)).not.toBe(seg(40))
  })
})

describe('degraded render is outer-ring-only with center dash', () => {
  test('frac=0 rings + centerText "—" → no NaN in any d/dashoffset', () => {
    const wrapper = mount(NestedRingGauge, {
      props: { rings: [{ frac: 0, color: 'var(--muted-foreground)' }], notch: 135, size: 150, centerText: '—' },
    })
    const html = wrapper.html()
    expect(html).not.toContain('NaN')
    expect(wrapper.text()).toContain('—')
  })
})

describe('HealthHeroGauges empty cluster no-throw', () => {
  test('0 nodes/pods/services mounts and shows degraded', () => {
    const empty = { usage: 0, capacity: 0, requests: 0, usagePercent: 0 }
    const mountEmpty = () => mount(HealthHeroGauges, {
      props: {
        nodeSummary: { ready: 0, total: 0 },
        podSummary: { running: 0, pending: 0, failed: 0, crashLooping: [], pendingPods: [] },
        cpuTotal: empty,
        ramTotal: empty,
      },
      global: { stubs: tooltipStubs },
    })
    expect(mountEmpty).not.toThrow()
    const wrapper = mountEmpty()
    expect(wrapper.html()).not.toContain('NaN')
  })
})
