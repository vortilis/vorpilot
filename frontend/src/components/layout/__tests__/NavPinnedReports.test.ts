/**
 * NavPinnedReports.test.ts — pinned report shortcuts.
 *
 * A pinned report stays pinned but is hidden where it does not apply: Port
 * Forwards on Server CE, Cluster Health for non-admins, Kubeconfig outside
 * Desktop, a cluster report with no cluster selected. Kubeconfig opens its own
 * page, with or without a cluster.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref } from 'vue'
import { fakeIdentity, useExtension } from '@/test/extension'

const portForwardAvailable = ref(true)
const identity = fakeIdentity({ known: true, isAdmin: true })
useExtension({ identity: identity.source })

const push = vi.fn()
vi.mock('vue-router', () => ({
  useRouter: () => ({ push }),
  useRoute: () => ({ name: '' }),
}))
vi.mock('@/composables/useAppEdition', () => ({
  useAppEdition: () => ({ portForwardAvailable }),
}))
vi.mock('@/stores/pinnedReportsStore', () => ({
  usePinnedReportsStore: () => ({
    pinnedList: ['permissions', 'port-forwards', 'cluster-health', 'kubeconfig'],
    toggle: vi.fn(),
  }),
}))
const cluster = ref<string | null>('prod')
vi.mock('@/stores/contextStore', () => ({
  buildReportPath: () => '/reports/x',
  useContextStore: () => ({ cluster }),
}))
let desktop = false
vi.mock('@/composables/usePlatform', () => ({
  isDesktopMode: () => desktop,
}))

import NavPinnedReports from '../NavPinnedReports.vue'

const stubs = {
  SidebarMenu: { template: '<div><slot /></div>' },
  SidebarMenuItem: { template: '<div><slot /></div>' },
  SidebarMenuButton: {
    template: '<button v-bind="$attrs" @click="$emit(\'click\')"><slot /></button>',
    props: ['tooltip', 'isActive'],
    emits: ['click'],
  },
  SidebarMenuAction: { template: '<span><slot /></span>', props: ['showOnHover'] },
}

describe('NavPinnedReports', () => {
  beforeEach(() => {
    portForwardAvailable.value = true
    identity.facts.isAdmin = true
    cluster.value = 'prod'
    desktop = false
    push.mockClear()
  })

  test('shows every pinned report where it applies', () => {
    const text = mount(NavPinnedReports, { global: { stubs } }).text()
    expect(text).toContain('Permissions')
    expect(text).toContain('Port Forwards')
    expect(text).toContain('Cluster Health')
  })

  test('hides a pinned Port Forwards on Server CE', () => {
    portForwardAvailable.value = false
    const text = mount(NavPinnedReports, { global: { stubs } }).text()
    expect(text).toContain('Permissions')
    expect(text).not.toContain('Port Forwards')
  })

  test('hides a pinned Cluster Health from a known non-admin, not while unknown', () => {
    identity.facts.isAdmin = false
    expect(mount(NavPinnedReports, { global: { stubs } }).text()).not.toContain('Cluster Health')
    identity.facts.isAdmin = null
    expect(mount(NavPinnedReports, { global: { stubs } }).text()).toContain('Cluster Health')
  })

  test('shows a pinned Kubeconfig on Desktop only', () => {
    expect(mount(NavPinnedReports, { global: { stubs } }).text()).not.toContain('Kubeconfig')
    desktop = true
    expect(mount(NavPinnedReports, { global: { stubs } }).text()).toContain('Kubeconfig')
  })

  test('with no cluster selected keeps only Kubeconfig, which opens its page', async () => {
    desktop = true
    cluster.value = null
    const wrapper = mount(NavPinnedReports, { global: { stubs } })
    expect(wrapper.text()).toBe('Kubeconfig')
    await wrapper.find('button').trigger('click')
    expect(push).toHaveBeenCalledWith('/kubeconfig')
  })

  test('renders nothing with no cluster selected outside Desktop', () => {
    cluster.value = null
    expect(mount(NavPinnedReports, { global: { stubs } }).text()).toBe('')
  })
})
