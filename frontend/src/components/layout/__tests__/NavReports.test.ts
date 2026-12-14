/**
 * NavReports.test.ts — the Reports section of the sidebar.
 *
 * Port Forwards is offered everywhere except Server CE: Scout refuses
 * port-forward there, so the entry is hidden rather than left to fail. The
 * licence tiers that used to put lock badges here are gone. Kubeconfig is the
 * Desktop's and listed without a cluster too. Also kept: the DOM invariant —
 * no <button> nested in a <button>.
 */

import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { ref, computed } from 'vue'
import NavReports from '@/components/layout/NavReports.vue'
import { fakeIdentity, useExtension } from '@/test/extension'

const identity = fakeIdentity({ known: true, isAdmin: true })
useExtension({ identity: identity.source })

// vue-router — NavReports calls useRouter()/useRoute().
const mockPush = vi.fn()
const route = { name: '' }
vi.mock('vue-router', () => ({
  useRouter: () => ({ push: mockPush }),
  useRoute: () => route,
}))

// The one input that decides the Port Forwards entry.
const portForwardAvailable = ref(true)
vi.mock('@/composables/useAppEdition', () => ({
  useAppEdition: () => ({ portForwardAvailable }),
}))

vi.mock('@/stores/portForwardStore', () => ({
  usePortForwardStore: () => ({
    activeSessionCount: 0,
  }),
}))

vi.mock('@/stores/pinnedReportsStore', () => ({
  usePinnedReportsStore: () => ({
    isPinned: () => false,
    toggle: vi.fn(),
  }),
}))

const selectedCluster = ref<string | null>('prod')
vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({ cluster: selectedCluster }),
  buildReportPath: () => '/reports/x',
}))

let desktop = false
vi.mock('@/composables/usePlatform', () => ({
  isDesktopMode: () => desktop,
}))

// Sidebar utils — same pattern as NavCompact.test.ts (avoid context-injection error).
vi.mock('@/components/ui/sidebar/utils', () => ({
  useSidebar: () => ({
    isMobile: ref(false),
    state: computed(() => 'expanded'),
    open: ref(true),
    setOpen: vi.fn(),
    openMobile: ref(false),
    setOpenMobile: vi.fn(),
    toggleSidebar: vi.fn(),
    width: ref(240),
    setWidth: vi.fn(),
    isResizing: ref(false),
  }),
  provideSidebarContext: vi.fn(),
  SIDEBAR_COOKIE_NAME: 'sidebar_state',
  SIDEBAR_COOKIE_MAX_AGE: 0,
  SIDEBAR_WIDTH: '16rem',
  SIDEBAR_WIDTH_MIN: 180,
  SIDEBAR_WIDTH_MAX: 420,
  SIDEBAR_WIDTH_MOBILE: '18rem',
  SIDEBAR_WIDTH_ICON: '3rem',
  SIDEBAR_KEYBOARD_SHORTCUT: 'b',
  SIDEBAR_WIDTH_STORAGE_KEY: 'vorp:sidebar_width',
}))

const componentStubs = {
  SidebarGroup: { template: '<div><slot /></div>' },
  SidebarGroupLabel: { template: '<div><slot /></div>' },
  SidebarMenu: { template: '<div><slot /></div>' },
  SidebarMenuItem: { template: '<div><slot /></div>' },
  SidebarMenuButton: {
    template: '<button data-sidebar="menu-button" v-bind="$attrs" :data-active="isActive"><slot /></button>',
    props: ['tooltip', 'isActive'],
  },
  SidebarMenuBadge: { template: '<span><slot /></span>' },
  SidebarMenuAction: {
    template:
      '<button data-sidebar="menu-action" v-bind="$attrs" @click="$emit(\'click\')"><slot /></button>',
    props: ['showOnHover', 'class'],
    emits: ['click'],
  },
}

describe('NavReports', () => {
  afterEach(() => { route.name = '' })
  beforeEach(() => {
    setActivePinia(createPinia())
    mockPush.mockClear()
    portForwardAvailable.value = true
    identity.facts.isAdmin = true
    selectedCluster.value = 'prod'
    desktop = false
  })

  test('lists Kubeconfig on Desktop only', () => {
    expect(mount(NavReports, { global: { stubs: componentStubs } }).text()).not.toContain('Kubeconfig')
    desktop = true
    expect(mount(NavReports, { global: { stubs: componentStubs } }).text()).toContain('Kubeconfig')
  })

  test('on Desktop with no cluster reports to show lists Kubeconfig alone, which opens its page', async () => {
    desktop = true
    const wrapper = mount(NavReports, { props: { clusterReports: false }, global: { stubs: componentStubs } })
    expect(wrapper.text()).toContain('Reports')
    expect(wrapper.text()).not.toContain('Permissions')
    expect(wrapper.text()).not.toContain('Helm Releases')
    await wrapper.find('[data-testid="nav-kubeconfig"]').trigger('click')
    expect(mockPush).toHaveBeenCalledWith('/kubeconfig')
  })

  test('with no cluster selected and outside Desktop renders nothing', () => {
    selectedCluster.value = null
    expect(mount(NavReports, { global: { stubs: componentStubs } }).text()).toBe('')
  })

  test('lists Permissions, Port Forwards and Cluster Health where port-forward is offered', () => {
    const wrapper = mount(NavReports, { global: { stubs: componentStubs } })
    const text = wrapper.text()
    expect(text).toContain('Permissions')
    expect(text).toContain('Port Forwards')
    expect(text).toContain('Cluster Health')
  })

  test('hides Port Forwards on Server CE', () => {
    portForwardAvailable.value = false
    const wrapper = mount(NavReports, { global: { stubs: componentStubs } })
    expect(wrapper.text()).toContain('Permissions')
    expect(wrapper.text()).not.toContain('Port Forwards')
  })

  test.each(['cluster-health', 'cluster-health-upgrade'])('lights Cluster Health on its %s tab', (name) => {
    route.name = name
    const wrapper = mount(NavReports, { global: { stubs: componentStubs } })
    const button = wrapper.findAll('[data-sidebar="menu-button"]').find(b => b.text().includes('Cluster Health'))
    expect(button?.attributes('data-active')).toBe('true')
  })

  test('hides Cluster Health from a known non-admin, not while unknown', () => {
    identity.facts.isAdmin = false
    expect(mount(NavReports, { global: { stubs: componentStubs } }).text()).not.toContain('Cluster Health')
    identity.facts.isAdmin = null
    expect(mount(NavReports, { global: { stubs: componentStubs } }).text()).toContain('Cluster Health')
  })

  test('renders no lock badges (there are no licence tiers)', () => {
    const wrapper = mount(NavReports, { global: { stubs: componentStubs } })
    expect(wrapper.findAll('svg.lucide-lock').length).toBe(0)
  })

  test('produces NO nested <button> in the rendered DOM', () => {
    const wrapper = mount(NavReports, { global: { stubs: componentStubs } })
    expect(wrapper.element.querySelectorAll('button button').length).toBe(0)
  })
})
