/**
 * NavReports.test.ts — the Reports section at the bottom of the sidebar.
 *
 * Order: the cluster reports (dashboard first), then the Desktop's Clusters
 * and Kubeconfig. Port Forwards is offered everywhere except Server CE: Scout
 * refuses port-forward there, so the entry is hidden rather than left to fail.
 * The section collapses to its header and remembers it; it does not open by
 * itself for an open report but marks its header; in the sidebar's icon mode
 * it always shows its icons and the icon mode never overwrites the choice.
 * Also kept: the DOM invariant — no <button> nested in a <button>.
 */

import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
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

const pf = { activeSessionCount: 0 }
vi.mock('@/stores/portForwardStore', () => ({
  usePortForwardStore: () => pf,
}))

const selectedCluster = ref<string | null>('prod')
vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({ cluster: selectedCluster }),
  buildReportPath: (report: string) => `/c/prod/reports/${report}`,
}))

let desktop = false
vi.mock('@/composables/usePlatform', () => ({
  isDesktopMode: () => desktop,
}))

// Sidebar utils — same pattern as NavCompact.test.ts (avoid context-injection
// error); the state is a ref so a test can put the sidebar in icon mode.
const sidebarState = ref<'expanded' | 'collapsed'>('expanded')
const sidebarMobile = ref(false)
vi.mock('@/components/ui/sidebar/utils', () => ({
  useSidebar: () => ({
    isMobile: sidebarMobile,
    state: computed(() => sidebarState.value),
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

const COLLAPSED_KEY = 'vorp:sidebar:reportsCollapsed'

const componentStubs = {
  SidebarGroup: { template: '<div><slot /></div>' },
  SidebarGroupLabel: { template: '<div><slot /></div>' },
  SidebarMenu: { template: '<div><slot /></div>' },
  SidebarMenuItem: { template: '<div><slot /></div>' },
  SidebarMenuButton: {
    template: '<button data-sidebar="menu-button" v-bind="$attrs" :data-active="isActive"><slot /></button>',
    props: ['tooltip', 'isActive'],
  },
  SidebarMenuBadge: { template: '<span data-sidebar="menu-badge"><slot /></span>' },
}

function render() {
  return mount(NavReports, { global: { stubs: componentStubs } })
}

function ids(wrapper: ReturnType<typeof render>): string[] {
  return wrapper.findAll('[data-sidebar="menu-button"]').map(b => b.attributes('data-testid')!.replace('nav-report-', ''))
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
    pf.activeSessionCount = 0
    sidebarState.value = 'expanded'
    sidebarMobile.value = false
    localStorage.clear()
  })

  test('lists the dashboard first and the Desktop pages last', () => {
    desktop = true
    expect(ids(render())).toEqual(['cluster-dashboard', 'permissions', 'port-forwards', 'helm-releases', 'clusters', 'kubeconfig'])
  })

  test('lists Clusters and Kubeconfig on Desktop only', () => {
    expect(ids(render())).toEqual(['cluster-dashboard', 'permissions', 'port-forwards', 'helm-releases'])
  })

  test('on Desktop with no cluster selected lists Clusters and Kubeconfig, which open their pages', async () => {
    desktop = true
    selectedCluster.value = null
    const wrapper = render()
    expect(wrapper.text()).toContain('Reports')
    expect(ids(wrapper)).toEqual(['clusters', 'kubeconfig'])
    await wrapper.find('[data-testid="nav-report-kubeconfig"]').trigger('click')
    expect(mockPush).toHaveBeenCalledWith('/kubeconfig')
  })

  test('with no cluster selected and outside Desktop renders nothing', () => {
    selectedCluster.value = null
    expect(render().find('[data-testid="nav-reports"]').exists()).toBe(false)
  })

  test('a cluster report opens on the selected cluster', async () => {
    const wrapper = render()
    await wrapper.find('[data-testid="nav-report-helm-releases"]').trigger('click')
    expect(mockPush).toHaveBeenCalledWith('/c/prod/reports/helm-releases')
  })

  test('hides Port Forwards on Server CE', () => {
    portForwardAvailable.value = false
    expect(ids(render())).not.toContain('port-forwards')
  })

  test('hides the dashboard from a known non-admin, not while unknown', () => {
    identity.facts.isAdmin = false
    expect(ids(render())).not.toContain('cluster-dashboard')
    identity.facts.isAdmin = null
    expect(ids(render())).toContain('cluster-dashboard')
  })

  test.each([
    ['cluster-dashboard', 'cluster-dashboard'],
    ['cluster-dashboard-upgrade', 'cluster-dashboard'],
    ['cluster-dashboard-node-groups', 'cluster-dashboard'],
    ['helm-release', 'helm-releases'],
    ['cluster-page', 'clusters'],
  ])('lights the item of route %s', (name, id) => {
    desktop = true
    route.name = name
    const wrapper = render()
    expect(wrapper.find(`[data-testid="nav-report-${id}"]`).attributes('data-active')).toBe('true')
  })

  test('shows the active port-forward sessions, capped at 99+', () => {
    expect(render().find('[data-sidebar="menu-badge"]').exists()).toBe(false)
    pf.activeSessionCount = 3
    expect(render().find('[data-sidebar="menu-badge"]').text()).toBe('3')
    pf.activeSessionCount = 120
    expect(render().find('[data-sidebar="menu-badge"]').text()).toBe('99+')
  })

  test('collapses to its header and remembers it', async () => {
    const wrapper = render()
    await wrapper.find('[data-testid="nav-reports-toggle"]').trigger('click')
    expect(ids(wrapper)).toEqual([])
    expect(wrapper.text()).toContain('Reports')
    expect(localStorage.getItem(COLLAPSED_KEY)).toBe('1')
    expect(ids(render())).toEqual([])

    await wrapper.find('[data-testid="nav-reports-toggle"]').trigger('click')
    expect(ids(wrapper)).toContain('permissions')
    expect(localStorage.getItem(COLLAPSED_KEY)).toBeNull()
  })

  test('an unknown stored value leaves the section open', () => {
    localStorage.setItem(COLLAPSED_KEY, 'garbage')
    expect(ids(render())).toContain('permissions')
  })

  test('collapsed, it does not open for an open report but marks its header', () => {
    localStorage.setItem(COLLAPSED_KEY, '1')
    expect(render().find('[data-testid="nav-reports-active-marker"]').exists()).toBe(false)
    route.name = 'permissions'
    const wrapper = render()
    expect(ids(wrapper)).toEqual([])
    expect(wrapper.find('[data-testid="nav-reports-active-marker"]').exists()).toBe(true)
  })

  test('the open section shows no marker', () => {
    route.name = 'permissions'
    expect(render().find('[data-testid="nav-reports-active-marker"]').exists()).toBe(false)
  })

  test('in icon mode it shows its icons though collapsed', async () => {
    localStorage.setItem(COLLAPSED_KEY, '1')
    sidebarState.value = 'collapsed'
    const wrapper = render()
    expect(ids(wrapper)).toContain('permissions')
    sidebarState.value = 'expanded'
    await flushPromises()
    expect(wrapper.find('[data-testid="nav-reports"]').attributes('data-state')).toBe('closed')
    expect(ids(wrapper)).toEqual([])
  })

  test('in icon mode a click on the hidden header does not change the wide sidebar\'s choice', async () => {
    sidebarState.value = 'collapsed'
    const wrapper = render()
    // The header is hidden there by CSS; a click that still reaches it asks to close.
    await wrapper.find('[data-testid="nav-reports-toggle"]').trigger('click')
    expect(localStorage.getItem(COLLAPSED_KEY)).toBeNull()
    sidebarState.value = 'expanded'
    await flushPromises()
    expect(ids(wrapper)).toContain('permissions')
  })

  test('an unreadable localStorage leaves the section open', () => {
    localStorage.setItem(COLLAPSED_KEY, '1') // would collapse it, were it readable
    const read = vi.spyOn(localStorage, 'getItem').mockImplementation(() => { throw new Error('denied') })
    try {
      expect(ids(render())).toContain('permissions')
    } finally {
      read.mockRestore()
    }
  })

  test('an unwritable localStorage still collapses the section for the session', async () => {
    const write = vi.spyOn(localStorage, 'setItem').mockImplementation(() => { throw new Error('quota') })
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    try {
      const wrapper = render()
      await wrapper.find('[data-testid="nav-reports-toggle"]').trigger('click')
      expect(ids(wrapper)).toEqual([])
      expect(error).toHaveBeenCalled()
    } finally {
      write.mockRestore()
      error.mockRestore()
    }
  })

  test('on the mobile sheet the choice applies as on a wide sidebar', () => {
    localStorage.setItem(COLLAPSED_KEY, '1')
    sidebarState.value = 'collapsed'
    sidebarMobile.value = true
    expect(ids(render())).toEqual([])
  })

  test('produces NO nested <button> in the rendered DOM', () => {
    expect(render().element.querySelectorAll('button button').length).toBe(0)
  })
})
