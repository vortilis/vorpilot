/**
 * NavCompact.test.ts - Unit tests for NavCompact component
 *
 * Tests structure, tooltip prop, theme menu items, Settings navigation,
 * and Reload App item (desktop only).
 * Uses mount with stubs for all Sidebar and Dropdown components that require
 * injected context (SidebarContext, TooltipProviderContext) to avoid errors.
 * Mocks useSidebar from sidebar utils and vue-router.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref, computed } from 'vue'
import NavCompact from '@/components/layout/NavCompact.vue'

// Mock sidebar utils to prevent SidebarContext injection error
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

// Mock vue-router
const mockPush = vi.fn()
vi.mock('vue-router', () => ({
  useRouter: () => ({ push: mockPush }),
}))

// Stubs for all context-dependent components
const componentStubs = {
  // Sidebar components — require SidebarContext/TooltipProviderContext
  SidebarMenu: { template: '<div class="sidebar-menu"><slot /></div>' },
  SidebarMenuItem: { template: '<div class="sidebar-menu-item"><slot /></div>' },
  SidebarMenuButton: {
    // Render as button with tooltip forwarded as attribute for assertion
    template: '<button class="sidebar-menu-button" :data-tooltip="tooltip" v-bind="$attrs"><slot /></button>',
    props: ['tooltip'],
  },

  // Dropdown components — require portal/root context
  DropdownMenu: { template: '<div class="dropdown-menu"><slot /></div>' },
  DropdownMenuTrigger: {
    template: '<div class="dropdown-trigger"><slot /></div>',
    props: ['asChild'],
  },
  DropdownMenuContent: {
    template: '<div class="dropdown-content"><slot /></div>',
    props: ['side', 'align', 'sideOffset', 'class'],
  },
  DropdownMenuGroup: { template: '<div class="dropdown-group"><slot /></div>' },
  DropdownMenuSub: { template: '<div class="dropdown-sub"><slot /></div>' },
  DropdownMenuSubTrigger: { template: '<div class="dropdown-sub-trigger"><slot /></div>' },
  DropdownMenuSubContent: { template: '<div class="dropdown-sub-content"><slot /></div>' },
  DropdownMenuPortal: { template: '<div class="dropdown-portal"><slot /></div>' },
  DropdownMenuItem: {
    template: '<div class="dropdown-item" @click="$emit(\'click\')"><slot /></div>',
    emits: ['click'],
  },
  DropdownMenuSeparator: { template: '<div class="dropdown-separator"></div>' },
}

describe('NavCompact', () => {
  beforeEach(() => {
    mockPush.mockClear()
  })

  test('renders without error', () => {
    const wrapper = mount(NavCompact, { global: { stubs: componentStubs } })
    expect(wrapper.exists()).toBe(true)
  })

  test('SidebarMenuButton stub renders with data-tooltip="Application"', () => {
    const wrapper = mount(NavCompact, { global: { stubs: componentStubs } })
    // Stub renders tooltip prop as data-tooltip attribute
    const button = wrapper.find('.sidebar-menu-button')
    expect(button.exists()).toBe(true)
    expect(button.attributes('data-tooltip')).toBe('Application')
  })

  test('SidebarMenuButton has data-[state=open]:bg-sidebar-accent class', () => {
    const wrapper = mount(NavCompact, { global: { stubs: componentStubs } })
    expect(wrapper.html()).toContain('data-[state=open]:bg-sidebar-accent')
  })

  test('renders DropdownMenu wrapper', () => {
    const wrapper = mount(NavCompact, { global: { stubs: componentStubs } })
    expect(wrapper.find('.dropdown-menu').exists()).toBe(true)
  })

  test('renders DropdownMenuContent', () => {
    const wrapper = mount(NavCompact, { global: { stubs: componentStubs } })
    expect(wrapper.find('.dropdown-content').exists()).toBe(true)
  })

  test('renders DropdownMenuSub for theme submenu', () => {
    const wrapper = mount(NavCompact, { global: { stubs: componentStubs } })
    expect(wrapper.find('.dropdown-sub').exists()).toBe(true)
  })

  test('renders DropdownMenuPortal for overflow-safe SubContent', () => {
    const wrapper = mount(NavCompact, { global: { stubs: componentStubs } })
    expect(wrapper.find('.dropdown-portal').exists()).toBe(true)
  })

  test('renders 4 theme items in SubContent', () => {
    const wrapper = mount(NavCompact, { global: { stubs: componentStubs } })
    const subContent = wrapper.find('.dropdown-sub-content')
    expect(subContent.exists()).toBe(true)
    const items = subContent.findAll('.dropdown-item')
    // 4 theme options: dark, light, monokai, dracula
    expect(items.length).toBe(4)
  })

  test('renders DropdownMenuSeparator between theme and Settings', () => {
    const wrapper = mount(NavCompact, { global: { stubs: componentStubs } })
    expect(wrapper.find('.dropdown-separator').exists()).toBe(true)
  })

  test('Settings item calls router.push("/settings") on click', async () => {
    const wrapper = mount(NavCompact, { global: { stubs: componentStubs } })
    // The core alone in a browser is Server CE, so Sign out follows Settings.
    const settings = wrapper.findAll('.dropdown-item').find(item => item.text().includes('Settings'))
    expect(settings).toBeDefined()
    await settings!.trigger('click')
    expect(mockPush).toHaveBeenCalledWith('/settings')
  })

  test('renders "Settings" label text', () => {
    const wrapper = mount(NavCompact, { global: { stubs: componentStubs } })
    expect(wrapper.text()).toContain('Settings')
  })

  test('renders "Theme" submenu trigger text', () => {
    const wrapper = mount(NavCompact, { global: { stubs: componentStubs } })
    expect(wrapper.text()).toContain('Theme')
  })
})
