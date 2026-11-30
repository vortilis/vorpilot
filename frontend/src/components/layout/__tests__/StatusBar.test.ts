/**
 * StatusBar.test.ts - Unit tests for StatusBar component
 *
 * Tests cover the QuickInfoBar toggle button:
 * - Toggle button renders with Info icon and hotkey
 * - Tooltip text changes based on isEnabled state
 * - focusedResourceStore.toggleEnabled is wired correctly (verified via spy)
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref, computed, nextTick } from 'vue'
import StatusBar from '@/components/layout/StatusBar.vue'

// Track store method calls via spyable wrapper
const mockToggleEnabled = vi.fn()
const mockTogglePanel = vi.fn()
const mockIsEnabled = ref(true)

// Mock focusedResourceStore
vi.mock('@/stores/focusedResourceStore', () => ({
  useFocusedResourceStore: () => ({
    isEnabled: mockIsEnabled,
    toggleEnabled: mockToggleEnabled,
  }),
}))

// Mock bottomPanelStore
vi.mock('@/stores/bottomPanelStore', () => ({
  useBottomPanelStore: () => ({
    isExpanded: ref(false),
    hasAnyTabs: ref(false),
    toggle: mockTogglePanel,
    openClusterShell: vi.fn(),
  }),
}))

// Mock clustersStore
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({
    getCluster: () => null,
  }),
}))

// Mock vue-router
vi.mock('vue-router', () => ({
  useRoute: () => ({
    params: {},
  }),
}))

// Mock hotkeyRegistry - return distinct labels so we can identify buttons
vi.mock('@/composables/keyboard/hotkeyRegistry', () => ({
  getHotkeyById: (id: string) => {
    // Rebound from Shift+S to Cmd+S (Ctrl modifier is the
    // cross-platform abstraction — Cmd on Mac, Ctrl on Win/Linux).
    if (id === 'global.clusterShell') return { keys: ['Ctrl', 'S'], id }
    if (id === 'global.togglePanel') return { keys: ['Ctrl', 'J'], id }
    if (id === 'global.quickAction') return { keys: ['`', '`'], id }
    return { keys: [], id }
  },
  formatHotkey: (hotkey: { id: string }) => {
    if (hotkey.id === 'global.clusterShell') return 'Ctrl+S'
    if (hotkey.id === 'global.togglePanel') return 'Ctrl+J'
    if (hotkey.id === 'global.quickAction') return '``'
    return '?'
  },
}))

// Mock useBulkSyncProgress
vi.mock('@/composables/useBulkSyncProgress', () => ({
  useBulkSyncProgress: () => ({
    activeSyncs: computed(() => []),
    hasActiveSyncs: computed(() => false),
  }),
  formatSyncProgressShort: () => '',
}))

// Stubs for components that need context.
// Button is stubbed as a native <button> that renders slot and passes attrs through.
const componentStubs = {
  NotificationBell: { template: '<div class="notification-bell"></div>' },
  // Stub the badge island so StatusBar tests stay isolated
  // from its store dependencies (filterStore / labelFilterStore / fieldFilterStore
  // / contextStore / route.query). Badge behaviour is covered by
  // FilterStatusBadges.test.ts.
  FilterStatusBadges: { template: '<div class="filter-status-badges-stub"></div>' },
  Tooltip: { template: '<div class="tooltip-stub"><slot /></div>' },
  TooltipTrigger: { template: '<div class="tooltip-trigger-stub"><slot /></div>', props: ['asChild'] },
  TooltipContent: { template: '<div class="tooltip-content-stub"><slot /></div>', props: ['side', 'sideOffset'] },
  // Stub Button as a simple native button — the @click is passed via $attrs
  Button: {
    template: '<button v-bind="$attrs"><slot /></button>',
    props: ['variant', 'disabled'],
  },
}

describe('StatusBar — QuickInfoBar toggle button', () => {
  beforeEach(() => {
    mockToggleEnabled.mockClear()
    mockTogglePanel.mockClear()
    mockIsEnabled.value = true
  })

  test('renders QuickInfoBar toggle button with backtick kbd', () => {
    const wrapper = mount(StatusBar, { global: { stubs: componentStubs } })
    // Button shows just ` as kbd hint, not "double tap `"
    const kbds = wrapper.findAll('kbd')
    const backtickKbd = kbds.find(k => k.text() === '`')
    expect(backtickKbd).toBeDefined()
  })

  test('tooltip shows double tap hint', () => {
    const wrapper = mount(StatusBar, { global: { stubs: componentStubs } })
    expect(wrapper.text()).toContain('double tap `')
  })

  test('calls focusedResourceStore.toggleEnabled on toggle button click', async () => {
    const wrapper = mount(StatusBar, { global: { stubs: componentStubs } })
    const buttons = wrapper.findAll('button')
    // Find the button that contains the backtick kbd (QuickInfoBar toggle)
    const toggleBtn = buttons.find(b => {
      const kbds = b.findAll('kbd')
      return kbds.some(k => k.text() === '`')
    })
    expect(toggleBtn).toBeDefined()

    await toggleBtn!.trigger('click')

    expect(mockToggleEnabled).toHaveBeenCalledTimes(1)
  })

  test('panel toggle button calls panelStore.toggle', async () => {
    const wrapper = mount(StatusBar, { global: { stubs: componentStubs } })
    const buttons = wrapper.findAll('button')
    const panelBtn = buttons.find(b => b.text().includes('Ctrl+J'))
    expect(panelBtn).toBeDefined()

    await panelBtn!.trigger('click')

    expect(mockTogglePanel).toHaveBeenCalledTimes(1)
  })

  test('tooltip shows "Hide info bar" when enabled', () => {
    mockIsEnabled.value = true
    const wrapper = mount(StatusBar, { global: { stubs: componentStubs } })
    expect(wrapper.text()).toContain('double tap ` — Hide info bar')
  })

  test('tooltip shows "Show info bar" when disabled', () => {
    mockIsEnabled.value = false
    const wrapper = mount(StatusBar, { global: { stubs: componentStubs } })
    expect(wrapper.text()).toContain('double tap ` — Show info bar')
  })

  test('renders without errors', () => {
    const wrapper = mount(StatusBar, { global: { stubs: componentStubs } })
    expect(wrapper.exists()).toBe(true)
    expect(wrapper.find('footer').exists()).toBe(true)
  })

  test('renders notification bell', () => {
    const wrapper = mount(StatusBar, { global: { stubs: componentStubs } })
    expect(wrapper.find('.notification-bell').exists()).toBe(true)
  })

  test('tooltip text updates reactively when isEnabled changes', async () => {
    mockIsEnabled.value = true
    const wrapper = mount(StatusBar, { global: { stubs: componentStubs } })
    expect(wrapper.text()).toContain('double tap ` — Hide info bar')

    mockIsEnabled.value = false
    await nextTick()
    expect(wrapper.text()).toContain('double tap ` — Show info bar')
  })
})
