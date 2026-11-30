/**
 * NetworkPanel.test.ts — Smoke tests for the panel-header ready-ring + All-services toggle.
 * Covers:
 *  - pick-the-pair toggle: switching "All services" flips BOTH the ring fill and the
 *    "{healthy}/{total} ready" caption, with readyHealthy = readyDenom − serviceIssues
 *    (serviceIssues constant across modes — single source).
 *  - ring hidden when readyDenom === 0 (empty service universe).
 */
import { describe, test, expect } from 'vitest'
import { nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import NetworkPanel from '../NetworkPanel.vue'
import NestedRingGauge from '../NestedRingGauge.vue'
import type { ServiceSummary } from '../../../lib/healthTypes'

// Stub the Radix Checkbox with a plain component that re-emits update:model-value,
// so the All-services module-singleton (useStorage) can be driven deterministically.
const CheckboxStub = {
  name: 'CheckboxStub',
  props: ['modelValue'],
  emits: ['update:model-value'],
  template: '<input type="checkbox" class="all-svc" />',
}

// Radix Tooltip needs a TooltipProvider ancestor; stub the trio to render slots inline
// (the All-services checkbox now lives inside a Tooltip for its explainer copy).
const tooltipStubs = {
  Tooltip: { template: '<div><slot /></div>' },
  TooltipTrigger: { template: '<div><slot /></div>' },
  TooltipContent: { template: '<div><slot /></div>' },
}

function mountPanel(serviceSummary: ServiceSummary) {
  return mount(NetworkPanel, {
    props: {
      issues: [],
      ingressIssues: [],
      networkPolicies: [],
      serviceSummary,
    },
    global: { stubs: { Checkbox: CheckboxStub, ...tooltipStubs } },
  })
}

describe('NetworkPanel ready-ring + All-services toggle', () => {
  test('toggle switches BOTH ring fill and caption (pick-the-pair)', async () => {
    // serviceIssues = monitoredTotal − monitoredHealthy = 2 (constant across modes)
    const wrapper = mountPanel({ monitoredTotal: 6, monitoredHealthy: 4, allTotal: 10 })
    const cb = wrapper.findComponent(CheckboxStub)

    // Monitored mode: readyDenom = 6, readyHealthy = 6 − 2 = 4
    cb.vm.$emit('update:model-value', false)
    await nextTick()
    expect(wrapper.text()).toContain('4/6 ready')
    expect(wrapper.findComponent(NestedRingGauge).props('rings')[0].frac).toBeCloseTo(4 / 6)

    // All mode: readyDenom = allTotal = 10, readyHealthy = 10 − 2 = 8
    cb.vm.$emit('update:model-value', true)
    await nextTick()
    expect(wrapper.text()).toContain('8/10 ready')
    expect(wrapper.findComponent(NestedRingGauge).props('rings')[0].frac).toBeCloseTo(0.8)

    // Restore the module singleton so it can't leak into other tests in this file.
    cb.vm.$emit('update:model-value', false)
    await nextTick()
  })

  test('ring + caption hidden when service universe is empty (readyDenom === 0)', () => {
    const wrapper = mountPanel({ monitoredTotal: 0, monitoredHealthy: 0, allTotal: 0 })
    expect(wrapper.findComponent(NestedRingGauge).exists()).toBe(false)
    expect(wrapper.text()).not.toContain('ready')
  })
})
