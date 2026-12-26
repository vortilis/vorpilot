/**
 * ExecPanel.degraded.test.ts — the exec status line on a DEGRADED remote
 * cluster: a connected session reads "Connected ·
 * degraded" with an amber dot and the reason in its title, and is not
 * closed; any other session state ignores DEGRADED.
 *
 * Stores, the scout client and the gate are mocks: only the status line is
 * under test, not the terminal.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { ref } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'

const gate = { degraded: ref(false), degradedSummary: ref<string | undefined>(undefined) }
vi.mock('@/composables/useClusterSubscriptionGate', () => ({ useClusterSubscriptionGate: () => gate }))
const exec = vi.hoisted(() => ({ status: 'connected' as string }))
vi.mock('@/services/resourceActions', () => ({ useResourceActions: () => ({ executeActionById: vi.fn() }) }))
vi.mock('@/stores/execSessionStore', () => ({
  AUTO_SHELL: 'auto',
  isShellNotFoundError: () => false,
  useExecSessionStore: () => ({
    getSession: () => ({ status: exec.status }),
    attach: vi.fn(), ensureSession: vi.fn(async () => {}),
    sendData: vi.fn(), sendResize: vi.fn(), destroySession: vi.fn(), disconnectSession: vi.fn(),
  }),
}))
vi.mock('@/stores/xtermStore', () => ({
  useXtermStore: () => ({
    attach: vi.fn(() => ({ isReconnect: true })), detach: vi.fn(), write: vi.fn(), focus: vi.fn(),
    getSize: vi.fn(() => ({ rows: 24, cols: 80 })), destroy: vi.fn(), clear: vi.fn(),
  }),
}))
vi.mock('@/stores/bottomPanelStore', () => ({
  useBottomPanelStore: () => ({ getTabFilters: () => undefined, updateTabFilters: vi.fn(), collapse: vi.fn() }),
}))
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({}) }))

import ExecPanel from '../ExecPanel.vue'

const slot = { template: '<div><slot /></div>' }
const stubs = { DropdownMenu: slot, DropdownMenuTrigger: slot, DropdownMenuContent: slot, DropdownMenuItem: slot }
const resource = { clusterId: 'remote-a', namespace: 'default', name: 'web-0', kind: 'Pod' }

async function mountPanel() {
  const wrapper = mount(ExecPanel, { props: { tabId: 't1', resource: resource as never }, global: { stubs } })
  await flushPromises()
  return wrapper
}

describe('ExecPanel — DEGRADED remote cluster', () => {
  beforeEach(() => {
    exec.status = 'connected'
    gate.degraded.value = false
    gate.degradedSummary.value = undefined
  })

  it('shows a connected session as "Connected · degraded" in amber, with the reason', async () => {
    gate.degraded.value = true
    gate.degradedSummary.value = 'Degraded · tunnel unavailable'
    const status = (await mountPanel()).find('[data-testid="exec-status"]')
    expect(status.text()).toBe('Connected · degraded')
    expect(status.find('span').classes()).toContain('bg-status-warning')
    expect(status.attributes('title')).toBe('Degraded · tunnel unavailable — data may lag; open sessions stay open')
    // No capitalize on the composed text ("Connected · Degraded").
    expect(status.findAll('span')[1].classes()).not.toContain('capitalize')
  })

  it('keeps the plain status without DEGRADED', async () => {
    const status = (await mountPanel()).find('[data-testid="exec-status"]')
    expect(status.text()).toBe('connected')
    expect(status.find('span').classes()).toContain('bg-status-success')
    expect(status.attributes('title')).toBeUndefined()
  })

  it('ignores DEGRADED for a session that is not connected', async () => {
    exec.status = 'error'
    gate.degraded.value = true
    const status = (await mountPanel()).find('[data-testid="exec-status"]')
    expect(status.text()).toBe('error')
    expect(status.find('span').classes()).toContain('bg-status-error')
  })
})
