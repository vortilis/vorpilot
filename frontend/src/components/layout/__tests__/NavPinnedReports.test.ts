/**
 * NavPinnedReports.test.ts — pinned report shortcuts.
 *
 * A pinned report stays pinned but is hidden where it does not apply: Port
 * Forwards on Server CE, Cluster Health for non-admins, Clusters and Kubeconfig
 * outside Desktop, a cluster report with no cluster selected. Clusters and
 * Kubeconfig open their own pages, with or without a cluster.
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref } from 'vue'
import { fakeIdentity, useExtension } from '@/test/extension'

const portForwardAvailable = ref(true)
const identity = fakeIdentity({ known: true, isAdmin: true })
useExtension({ identity: identity.source })

const push = vi.fn()
const route = { name: '' }
vi.mock('vue-router', () => ({
  useRouter: () => ({ push }),
  useRoute: () => route,
}))
vi.mock('@/composables/useAppEdition', () => ({
  useAppEdition: () => ({ portForwardAvailable }),
}))
vi.mock('@/stores/pinnedReportsStore', () => ({
  usePinnedReportsStore: () => ({
    pinnedList: ['permissions', 'port-forwards', 'cluster-health', 'kubeconfig', 'clusters'],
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
    template: '<button v-bind="$attrs" :data-active="isActive" @click="$emit(\'click\')"><slot /></button>',
    props: ['tooltip', 'isActive'],
    emits: ['click'],
  },
  SidebarMenuAction: { template: '<span><slot /></span>', props: ['showOnHover'] },
}

describe('NavPinnedReports', () => {
  afterEach(() => { route.name = '' })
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

  test.each(['cluster-health', 'cluster-health-upgrade'])('lights a pinned Cluster Health on its %s tab', (name) => {
    route.name = name
    const wrapper = mount(NavPinnedReports, { global: { stubs } })
    const button = wrapper.findAll('button').find(b => b.text() === 'Cluster Health')
    expect(button?.attributes('data-active')).toBe('true')
  })

  test('shows a pinned Kubeconfig on Desktop only', () => {
    expect(mount(NavPinnedReports, { global: { stubs } }).text()).not.toContain('Kubeconfig')
    desktop = true
    expect(mount(NavPinnedReports, { global: { stubs } }).text()).toContain('Kubeconfig')
  })

  test('shows a pinned Clusters on Desktop only, lit on a cluster page', () => {
    expect(mount(NavPinnedReports, { global: { stubs } }).text()).not.toContain('Clusters')
    desktop = true
    route.name = 'cluster-page'
    const wrapper = mount(NavPinnedReports, { global: { stubs } })
    const button = wrapper.findAll('button').find(b => b.text() === 'Clusters')
    expect(button?.attributes('data-active')).toBe('true')
    route.name = ''
  })

  test('with no cluster selected keeps Clusters and Kubeconfig, which open their pages', async () => {
    desktop = true
    cluster.value = null
    const wrapper = mount(NavPinnedReports, { global: { stubs } })
    expect(wrapper.findAll('button').map(b => b.text())).toEqual(['Kubeconfig', 'Clusters'])
    await wrapper.findAll('button')[0].trigger('click')
    expect(push).toHaveBeenCalledWith('/kubeconfig')
    await wrapper.findAll('button')[1].trigger('click')
    expect(push).toHaveBeenCalledWith('/clusters')
  })

  test('renders nothing with no cluster selected outside Desktop', () => {
    cluster.value = null
    expect(mount(NavPinnedReports, { global: { stubs } }).text()).toBe('')
  })
})
