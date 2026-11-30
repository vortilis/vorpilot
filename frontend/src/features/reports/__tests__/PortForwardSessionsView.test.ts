// PortForwardSessionsView.test.ts — the sessions page: Desktop lists its
// embedded sessions; on a server the content and the header action are the
// extension's; Server CE gets a notice; nothing before the
// deployment is known.
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import PortForwardSessionsView from '../PortForwardSessionsView.vue'
import { fakePortForwardHelper, useExtension } from '@/test/extension'

const { platform, store, edition } = vi.hoisted(() => ({
  platform: { desktop: false },
  store: {
    activeSessions: [] as Array<Record<string, unknown>>,
    closedSessions: [] as Array<Record<string, unknown>>,
    clearClosedSessions: vi.fn(),
  },
  edition: { known: true, portForward: true },
}))

vi.mock('@/composables/usePlatform', () => ({
  isDesktopMode: () => platform.desktop,
}))


vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { cluster: 'hub-cluster' } }),
}))

vi.mock('@/stores/portForwardStore', () => ({
  usePortForwardStore: () => store,
}))

const stubs = {
  ReportPageHeader: { template: '<header><slot name="actions" /></header>' },
  SessionCard: { template: '<article data-testid="session-card" />' },
}

describe('PortForwardSessionsView', () => {
  // The real useAppEdition over an edition source the test steers (Desktop is
  // decided by the platform, whatever the source says).
  useExtension({
    edition: () => ({ known: edition.known, label: 'Ext', portForward: edition.portForward, userBlock: false, oidc: true }),
    portForward: fakePortForwardHelper({
      sessionsPanel: { template: '<section data-testid="remote-sessions">helper sessions</section>' },
      headerAction: { template: '<a data-testid="remote-header">header action</a>' },
    }),
  })

  beforeEach(() => {
    platform.desktop = false
    edition.known = true
    edition.portForward = true
    store.activeSessions = []
    store.closedSessions = []
  })

  it('a server: the extension’s content and header action instead of session cards', () => {
    store.activeSessions = [{ sessionId: 'r-1', clusterId: 'hub-cluster', status: 'attached', mode: 'remote' }]
    const wrapper = mount(PortForwardSessionsView, { global: { stubs } })

    expect(wrapper.get('header [data-testid="remote-header"]').text()).toBe('header action')
    expect(wrapper.get('[data-testid="remote-sessions"]').text()).toBe('helper sessions')
    expect(wrapper.find('[data-testid="session-card"]').exists()).toBe(false)
  })

  it('keeps embedded Desktop sessions in the VorP report', () => {
    platform.desktop = true
    store.activeSessions = [{
      sessionId: 'embedded-1',
      clusterId: 'hub-cluster',
      status: 'active',
      mode: 'embedded',
    }]
    const wrapper = mount(PortForwardSessionsView, { global: { stubs } })

    expect(wrapper.find('[data-testid="remote-sessions"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="remote-header"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="session-card"]').exists()).toBe(true)
  })

  it('Server CE (known, no port-forward): a notice instead of the extension’s content', () => {
    edition.portForward = false
    const wrapper = mount(PortForwardSessionsView, { global: { stubs } })

    expect(wrapper.text()).toContain('Port forwarding is not available in this edition')
    expect(wrapper.find('[data-testid="remote-header"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="remote-sessions"]').exists()).toBe(false)
  })

  it('server cold start (deployment unknown): neither the extension’s content nor the CE notice', () => {
    edition.known = false
    edition.portForward = false
    const wrapper = mount(PortForwardSessionsView, { global: { stubs } })

    expect(wrapper.find('[data-testid="remote-header"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="remote-sessions"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Port forwarding is not available')
  })
})
