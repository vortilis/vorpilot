/**
 * useGlobalKeyboard.test.ts - Unit tests for useGlobalKeyboard composable.
 *
 * Tests all global keyboard handlers:
 * 1. global.back (Backspace) - navigates back on detail/hasBackNav pages
 * 2. global.escape (Escape) - context-dependent close/cancel
 * 3. global.commandMode (:) - opens command mode
 * 4. global.filterMode (/) - opens filter mode, navigates from detail first
 * 5. global.help (F1) - toggles help modal
 * 6. global.toggleSidebar (Ctrl+B) - toggles sidebar
 * 7. global.togglePanel (Ctrl+J) - toggles bottom panel
 * 8. global.quickAction (`) - double-tap toggles QuickInfoBar
 * 9. global.clearDrilldown (Shift+Backspace) - clears drilldown navigation
 * 10. global.clusterShell (Cmd+S) - opens cluster shell (desktop only)
 * 11. global.deployManifest (Ctrl+Shift+N) - navigates to deploy view
 */

import { describe, test, expect, vi, beforeEach } from 'vitest'
import { reactive } from 'vue'

// ─────────────────────────────────────────────────────────────────────────
// Mocks - set up before importing the composable
// ─────────────────────────────────────────────────────────────────────────

// Captured handlers from useKeyboardLayer
let capturedHandlers: Record<string, (...args: unknown[]) => boolean | void> = {}

vi.mock('@/composables/keyboard/useKeyboardLayer', () => ({
  useKeyboardLayer: (options: { handlers: Record<string, (...args: unknown[]) => boolean | void> }) => {
    capturedHandlers = options.handlers
    return { enable: vi.fn(), disable: vi.fn(), isRegistered: () => true }
  },
}))

// Mock router
const mockBack = vi.fn()
const mockPush = vi.fn()
const mockRoute = reactive({
  params: {} as Record<string, string>,
  query: {} as Record<string, string>,
  meta: {} as Record<string, unknown>,
})

vi.mock('vue-router', () => ({
  useRouter: () => ({ back: mockBack, push: mockPush }),
  useRoute: () => mockRoute,
}))

// Mock stores - extracted to variables for assertions
const mockCommandInputStore = reactive({
  isActive: false,
  activateCommandMode: vi.fn(),
  activateFilterMode: vi.fn(),
  deactivate: vi.fn(),
})

const mockHelpModalStore = reactive({
  isOpen: false,
  close: vi.fn(),
  toggle: vi.fn(),
})

const mockBottomPanelStore = reactive({
  toggle: vi.fn(),
  openClusterShell: vi.fn(),
})

const mockFocusedResourceStore = reactive({
  toggleEnabled: vi.fn(),
})

const mockClustersStore = reactive({
  getCluster: vi.fn(),
})

const mockToggleSidebar = vi.fn()

const mockClearDrilldownNavigation = vi.fn()

vi.mock('@/stores/commandInputStore', () => ({
  useCommandInputStore: () => mockCommandInputStore,
}))

vi.mock('@/stores/bottomPanelStore', () => ({
  useBottomPanelStore: () => mockBottomPanelStore,
}))

vi.mock('@/stores/helpModalStore', () => ({
  useHelpModalStore: () => mockHelpModalStore,
}))

vi.mock('@/stores/focusedResourceStore', () => ({
  useFocusedResourceStore: () => mockFocusedResourceStore,
}))

vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => mockClustersStore,
}))

vi.mock('@/components/ui/sidebar/utils', () => ({
  useSidebar: () => ({
    toggleSidebar: mockToggleSidebar,
  }),
}))

vi.mock('@/composables/useDrilldown', () => ({
  clearDrilldownNavigation: (...args: unknown[]) => mockClearDrilldownNavigation(...args),
}))

// Mock Vue lifecycle hooks (composable is not inside a component instance)
vi.mock('vue', async () => {
  const actual = await vi.importActual<typeof import('vue')>('vue')
  return {
    ...actual,
    onMounted: vi.fn(),
    onUnmounted: vi.fn(),
  }
})

// Import AFTER mocks
import { useGlobalKeyboard } from '../useGlobalKeyboard'

// ─────────────────────────────────────────────────────────────────────────
// Setup
// ─────────────────────────────────────────────────────────────────────────

function setup() {
  capturedHandlers = {}
  mockBack.mockClear()
  mockPush.mockClear()
  mockCommandInputStore.isActive = false
  mockCommandInputStore.activateCommandMode.mockClear()
  mockCommandInputStore.activateFilterMode.mockClear()
  mockCommandInputStore.deactivate.mockClear()
  mockHelpModalStore.isOpen = false
  mockHelpModalStore.close.mockClear()
  mockHelpModalStore.toggle.mockClear()
  mockBottomPanelStore.toggle.mockClear()
  mockBottomPanelStore.openClusterShell.mockClear()
  mockFocusedResourceStore.toggleEnabled.mockClear()
  mockClustersStore.getCluster.mockClear()
  mockToggleSidebar.mockClear()
  mockClearDrilldownNavigation.mockClear()
  mockRoute.params = {}
  mockRoute.query = {}
  mockRoute.meta = {}

  useGlobalKeyboard()
}

// ─────────────────────────────────────────────────────────────────────────
// Tests: global.back (Backspace)
// ─────────────────────────────────────────────────────────────────────────

describe('global.back (Backspace)', () => {
  beforeEach(setup)

  test('navigates back on detail page (isDetail meta)', () => {
    mockRoute.meta = { isDetail: true }
    const result = capturedHandlers['global.back']()
    expect(mockBack).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('navigates back on page with hasBackNav meta', () => {
    mockRoute.meta = { hasBackNav: true }
    const result = capturedHandlers['global.back']()
    expect(mockBack).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('does NOT navigate back on regular list view (no meta flags)', () => {
    mockRoute.meta = {}
    const result = capturedHandlers['global.back']()
    expect(mockBack).not.toHaveBeenCalled()
    expect(result).toBe(false)
  })

  test('does NOT navigate back on report page (isReport meta only)', () => {
    mockRoute.meta = { isReport: true }
    const result = capturedHandlers['global.back']()
    expect(mockBack).not.toHaveBeenCalled()
    expect(result).toBe(false)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: global.escape (Escape)
// ─────────────────────────────────────────────────────────────────────────

describe('global.escape (Escape)', () => {
  beforeEach(setup)

  test('closes help modal first if open', () => {
    mockHelpModalStore.isOpen = true
    mockCommandInputStore.isActive = true
    mockRoute.meta = { hasBackNav: true }

    const result = capturedHandlers['global.escape']()
    expect(mockHelpModalStore.close).toHaveBeenCalledOnce()
    expect(mockCommandInputStore.deactivate).not.toHaveBeenCalled()
    expect(mockBack).not.toHaveBeenCalled()
    expect(result).toBe(true)
  })

  test('deactivates command input if active (and help modal closed)', () => {
    mockHelpModalStore.isOpen = false
    mockCommandInputStore.isActive = true
    mockRoute.meta = { hasBackNav: true }

    const result = capturedHandlers['global.escape']()
    expect(mockHelpModalStore.close).not.toHaveBeenCalled()
    expect(mockCommandInputStore.deactivate).toHaveBeenCalledOnce()
    expect(mockBack).not.toHaveBeenCalled()
    expect(result).toBe(true)
  })

  test('navigates back on detail page as fallback', () => {
    mockRoute.meta = { isDetail: true }
    const result = capturedHandlers['global.escape']()
    expect(mockBack).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('navigates back on page with hasBackNav as fallback', () => {
    mockRoute.meta = { hasBackNav: true }
    const result = capturedHandlers['global.escape']()
    expect(mockBack).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('returns false on regular page with nothing to close', () => {
    mockRoute.meta = {}
    const result = capturedHandlers['global.escape']()
    expect(mockBack).not.toHaveBeenCalled()
    expect(result).toBe(false)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: global.commandMode
// ─────────────────────────────────────────────────────────────────────────

describe('global.commandMode', () => {
  beforeEach(setup)

  test('activates command mode and returns true', () => {
    const result = capturedHandlers['global.commandMode']()
    expect(mockCommandInputStore.activateCommandMode).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: global.help
// ─────────────────────────────────────────────────────────────────────────

describe('global.help', () => {
  beforeEach(setup)

  test('toggles help modal and returns true', () => {
    const result = capturedHandlers['global.help']()
    expect(mockHelpModalStore.toggle).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: global.filterMode
// ─────────────────────────────────────────────────────────────────────────

describe('global.filterMode', () => {
  beforeEach(setup)

  test('activates filter mode on list page', () => {
    mockRoute.params = {}
    const result = capturedHandlers['global.filterMode']()
    expect(mockCommandInputStore.activateFilterMode).toHaveBeenCalledOnce()
    expect(mockPush).not.toHaveBeenCalled()
    expect(result).toBe(true)
  })

  test('navigates to list and activates filter mode from detail page', () => {
    mockRoute.params = { name: 'my-pod', cluster: 'prod', resourceType: 'pods' }
    mockRoute.query = { ns: 'default' }
    const result = capturedHandlers['global.filterMode']()
    expect(mockPush).toHaveBeenCalledWith('/c/prod/pods?ns=default')
    expect(mockCommandInputStore.activateFilterMode).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })

  test('navigates to list without namespace when ns not in query', () => {
    mockRoute.params = { name: 'my-pod', cluster: 'prod', resourceType: 'pods' }
    mockRoute.query = {}
    const result = capturedHandlers['global.filterMode']()
    expect(mockPush).toHaveBeenCalledWith('/c/prod/pods')
    expect(mockCommandInputStore.activateFilterMode).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: global.toggleSidebar
// ─────────────────────────────────────────────────────────────────────────

describe('global.toggleSidebar', () => {
  beforeEach(setup)

  test('toggles sidebar and returns true when sidebar context available', () => {
    const result = capturedHandlers['global.toggleSidebar']()
    expect(mockToggleSidebar).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: global.togglePanel
// ─────────────────────────────────────────────────────────────────────────

describe('global.togglePanel', () => {
  beforeEach(setup)

  test('toggles bottom panel and returns true', () => {
    const result = capturedHandlers['global.togglePanel']()
    expect(mockBottomPanelStore.toggle).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: global.quickAction (double-tap backquote)
// ─────────────────────────────────────────────────────────────────────────

describe('global.quickAction', () => {
  beforeEach(setup)

  test('single press returns true but does not toggle', () => {
    const result = capturedHandlers['global.quickAction']()
    expect(mockFocusedResourceStore.toggleEnabled).not.toHaveBeenCalled()
    expect(result).toBe(true)
  })

  test('double-tap toggles QuickInfoBar', () => {
    // First press
    capturedHandlers['global.quickAction']()
    // Second press immediately (within threshold)
    const result = capturedHandlers['global.quickAction']()
    expect(mockFocusedResourceStore.toggleEnabled).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: global.clearDrilldown
// ─────────────────────────────────────────────────────────────────────────

describe('global.clearDrilldown', () => {
  beforeEach(setup)

  test('returns false when no drilldownFrom query param', () => {
    mockRoute.query = {}
    const result = capturedHandlers['global.clearDrilldown']()
    expect(mockClearDrilldownNavigation).not.toHaveBeenCalled()
    expect(result).toBe(false)
  })

  test('clears drilldown navigation when drilldownFrom is present', () => {
    mockRoute.query = { drilldownFrom: 'pods' }
    const result = capturedHandlers['global.clearDrilldown']()
    expect(mockClearDrilldownNavigation).toHaveBeenCalledOnce()
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: global.clusterShell
// ─────────────────────────────────────────────────────────────────────────

describe('global.clusterShell', () => {
  beforeEach(setup)

  test('returns true and does not open shell when no cluster in route params (swallow)', () => {
    mockRoute.params = {}
    const result = capturedHandlers['global.clusterShell']()
    expect(mockBottomPanelStore.openClusterShell).not.toHaveBeenCalled()
    // Returns true so preventDefault fires and Cmd+S doesn't leak to the
    // browser-default "Save Page" handler in web mode.
    expect(result).toBe(true)
  })

  test('returns true and does not open shell when cluster missing from store (swallow)', () => {
    mockRoute.params = { cluster: 'prod' }
    mockClustersStore.getCluster.mockReturnValue(null)
    const result = capturedHandlers['global.clusterShell']()
    expect(mockBottomPanelStore.openClusterShell).not.toHaveBeenCalled()
    expect(result).toBe(true)
  })

  // Locks the handler-hardening contract: every no-op branch must
  // return true so `useKeyboardManager` fires preventDefault and Cmd+S does
  // not bubble to the browser-default "Save Page" handler in web mode.
  // If a future edit reverts any branch to `return false`, this fails first.
  test('returns true in web (non-Wails) mode without invoking openClusterShell', () => {
    // Default test environment is non-Wails (isWailsMode is false in tests).
    mockRoute.params = { cluster: 'prod' }
    const result = capturedHandlers['global.clusterShell']()
    expect(mockBottomPanelStore.openClusterShell).not.toHaveBeenCalled()
    expect(result).toBe(true) // swallow → preventDefault fires
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Tests: global.deployManifest
// ─────────────────────────────────────────────────────────────────────────

describe('global.deployManifest', () => {
  beforeEach(setup)

  test('returns false when no cluster in route params', () => {
    mockRoute.params = {}
    const result = capturedHandlers['global.deployManifest']()
    expect(mockPush).not.toHaveBeenCalled()
    expect(result).toBe(false)
  })

  test('navigates to deploy view for current cluster', () => {
    mockRoute.params = { cluster: 'prod' }
    const result = capturedHandlers['global.deployManifest']()
    expect(mockPush).toHaveBeenCalledWith('/c/prod/deploy')
    expect(result).toBe(true)
  })
})
