/**
 * SessionCard.degraded.test.ts — a port-forward session on a DEGRADED remote
 * cluster: a usable session turns amber and its tooltip
 * names the reason and says it stays open; a closed one is not touched,
 * and without DEGRADED the usual status colour stays.
 *
 * The subscription gate is a writable mock; the tooltip parts render inline so
 * the text can be read without hovering.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { ref } from 'vue'
import { mount } from '@vue/test-utils'
import type { PortForwardSession } from '@/stores/portForwardStore'

const gate = { degraded: ref(false), degradedSummary: ref<string | undefined>(undefined) }
vi.mock('@/composables/useClusterSubscriptionGate', () => ({ useClusterSubscriptionGate: () => gate }))
vi.mock('@/stores/portForwardStore', () => ({
  usePortForwardStore: () => ({
    closeSession: vi.fn(), removeSession: vi.fn(),
  }),
}))
vi.mock('../../../../../wailsjs/runtime/runtime', () => ({ BrowserOpenURL: vi.fn() }))
vi.mock('@/utils/clipboard', () => ({ copyToClipboard: vi.fn(async () => true) }))

import SessionCard from '../SessionCard.vue'

const slot = { template: '<div><slot /></div>' }
const stubs = { TooltipProvider: slot, Tooltip: slot, TooltipTrigger: slot, TooltipContent: { template: '<div data-testid="tooltip"><slot /></div>' } }

function session(status: PortForwardSession['status']): PortForwardSession {
  return {
    sessionId: 's1', clusterId: 'remote-a', namespace: 'default', targetType: 'pod', targetName: 'web-0',
    targetPort: 5432, localPort: 15432, createdAt: new Date(0), status, mode: 'remote',
  }
}

function statusIconClasses(wrapper: ReturnType<typeof mount>): string[] {
  return wrapper.find('svg').classes()
}

describe('SessionCard — DEGRADED remote cluster', () => {
  beforeEach(() => {
    gate.degraded.value = false
    gate.degradedSummary.value = undefined
  })

  it('turns a usable session amber and explains it in the tooltip', () => {
    gate.degraded.value = true
    gate.degradedSummary.value = 'Degraded · tunnel unavailable'
    const wrapper = mount(SessionCard, { props: { session: session('active') }, global: { stubs } })
    expect(statusIconClasses(wrapper)).toContain('text-status-warning')
    expect(wrapper.find('[data-testid="tooltip"]').text())
      .toContain('Degraded · tunnel unavailable — data may lag; open sessions stay open')
    expect(wrapper.find('[data-testid="tooltip"]').text()).toContain('Active')
  })

  it('keeps the usual colour without DEGRADED', () => {
    const wrapper = mount(SessionCard, { props: { session: session('active') }, global: { stubs } })
    expect(statusIconClasses(wrapper)).toContain('text-status-success')
    expect(wrapper.find('[data-testid="tooltip"]').text()).not.toContain('data may lag')
  })

  it('leaves a closed session alone', () => {
    gate.degraded.value = true
    const wrapper = mount(SessionCard, { props: { session: session('closed') }, global: { stubs } })
    expect(statusIconClasses(wrapper)).not.toContain('text-status-warning')
    expect(wrapper.find('[data-testid="tooltip"]').text()).not.toContain('data may lag')
  })
})
