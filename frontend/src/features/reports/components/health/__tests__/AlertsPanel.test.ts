/**
 * AlertsPanel.test.ts — Smoke tests for the panel-header two-segment severity bar.
 * Covers:
 *  - crit/warn caption = resources + extras (Σ affectedResources by severity +
 *    crashLooping / pendingPods), and the crit segment width = crit/(crit+warn).
 *  - segment + caption hidden when there are zero alerts.
 */
import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import AlertsPanel from '../AlertsPanel.vue'
import type { EventGroup, PodInfo } from '../../../lib/healthTypes'

const ref_ = (name: string) => ({ name, namespace: 'default', kind: 'Pod', count: 1 })
const group = (severity: 'critical' | 'warning', resources: string[]): EventGroup => ({
  reason: `R-${severity}`, severity, category: 'runtime', count: resources.length,
  lastTimestamp: new Date(0), affectedResources: resources.map(ref_),
})
const pod = (name: string): PodInfo => ({ name, namespace: 'default', restartCount: 1 })

// Passthrough stubs for the Radix dropdown + checkbox so the header mounts headless.
const passthrough = { template: '<div><slot /></div>' }
const stubs = {
  Checkbox: { template: '<input type="checkbox" />' },
  DropdownMenu: passthrough,
  DropdownMenuTrigger: passthrough,
  DropdownMenuContent: passthrough,
  DropdownMenuItem: passthrough,
}

function mountPanel(props: {
  eventGroups: EventGroup[]
  pendingPods: PodInfo[]
  crashLoopingPods: PodInfo[]
}) {
  return mount(AlertsPanel, {
    props: { ...props, sinceMinutes: 30, hideStale: false },
    global: { stubs },
  })
}

describe('AlertsPanel severity segment', () => {
  test('crit/warn caption = resources + extras; crit segment width = crit fraction', () => {
    // crit = 2 (critical group resources) + 1 (crashLooping) = 3
    // warn = 1 (warning group resources) + 2 (pending) = 3  → critFrac = 50%
    const wrapper = mountPanel({
      eventGroups: [group('critical', ['a', 'b']), group('warning', ['c'])],
      crashLoopingPods: [pod('x')],
      pendingPods: [pod('y'), pod('z')],
    })
    expect(wrapper.text()).toContain('3 crit · 3 warn')
    expect(wrapper.html()).toContain('width: 50%')
  })

  test('segment + caption hidden when there are zero alerts', () => {
    const wrapper = mountPanel({ eventGroups: [], crashLoopingPods: [], pendingPods: [] })
    expect(wrapper.text()).not.toContain('crit')
    expect(wrapper.text()).toContain('All clear')
  })
})
