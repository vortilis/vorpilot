/**
 * StoragePanel.test.ts — Smoke tests for the panel-header disk-peak donut.
 * Covers:
 *  - closed-donut ring + "{peak}% peak · {n} disk(s)" caption when diskSummary.total > 0,
 *    with threshold color reusing STORAGE_WARN/CRITICAL (no 70/90 re-literal).
 *  - ring + caption hidden when there are no disks (total === 0).
 */
import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import StoragePanel from '../StoragePanel.vue'
import NestedRingGauge from '../NestedRingGauge.vue'
import type { DiskSummary } from '../../../lib/healthTypes'

function mountPanel(diskSummary: DiskSummary) {
  return mount(StoragePanel, {
    props: { pvcList: [], diskList: [], diskSummary },
  })
}

describe('StoragePanel disk-peak donut', () => {
  test('renders closed-donut ring + caption; warn-band peak → warning color', () => {
    const wrapper = mountPanel({ total: 3, peakPercent: 82 }) // 82 ∈ [70, 90) → warning
    const gauge = wrapper.findComponent(NestedRingGauge)
    expect(gauge.exists()).toBe(true)
    expect(gauge.props('notch')).toBe(0) // closed donut
    expect(gauge.props('rings')[0].frac).toBeCloseTo(0.82)
    expect(gauge.props('rings')[0].color).toBe('var(--status-warning)')
    expect(wrapper.text()).toContain('82% peak · 3 disks')
  })

  test('singular "disk" caption for a single disk', () => {
    const wrapper = mountPanel({ total: 1, peakPercent: 95 }) // ≥ 90 → critical color
    expect(wrapper.findComponent(NestedRingGauge).props('rings')[0].color).toBe('var(--status-error)')
    expect(wrapper.text()).toContain('95% peak · 1 disk')
  })

  test('ring + caption hidden when there are no disks (total === 0)', () => {
    const wrapper = mountPanel({ total: 0, peakPercent: 0 })
    expect(wrapper.findComponent(NestedRingGauge).exists()).toBe(false)
    expect(wrapper.text()).not.toContain('peak')
  })
})
