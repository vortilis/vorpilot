/**
 * HealthTopBar.degraded.test.ts — the Cluster Dashboard connection dot: a
 * DEGRADED remote cluster gets a solid amber dot whose title names the
 * reason and says sessions stay open; unreachable stays red, live shows none.
 * The hero gauges are stubbed: only the dot is under test.
 */
import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import HealthTopBar from '../health/HealthTopBar.vue'

const slot = { template: '<div><slot /></div>' }
const stubs = { HealthHeroGauges: true, Tooltip: slot, TooltipTrigger: slot, TooltipContent: slot }

function mountBar(connectionHealth: 'live' | 'degraded' | 'unreachable', degradedSummary?: string) {
  return mount(HealthTopBar, {
    props: {
      nodeSummary: {} as never, podSummary: {} as never, cpuTotal: {} as never, ramTotal: {} as never,
      pollingProgress: { state: 'idle', completed: 0, total: 0, failedNodes: [] } as never,
      connectionHealth, degradedSummary,
    },
    global: { stubs },
  })
}

describe('HealthTopBar — connection dot', () => {
  it('is solid amber for a DEGRADED remote cluster, with the reason in its title', () => {
    const dot = mountBar('degraded', 'Degraded · Kubernetes API unavailable').find('span[title]')
    expect(dot.classes()).toContain('bg-status-warning')
    expect(dot.classes()).not.toContain('animate-pulse')
    expect(dot.attributes('title')).toBe('Degraded · Kubernetes API unavailable — data may lag; open sessions stay open')
  })

  it('stays red when the cluster is unreachable and absent when live', () => {
    expect(mountBar('unreachable').find('span[title]').classes()).toContain('bg-status-error')
    expect(mountBar('live').find('span[title]').exists()).toBe(false)
  })
})
