/**
 * settingsRoute.test.ts - Unit tests for settings route configuration.
 *
 * Verifies that the settings route has the correct meta flags
 * (hasBackNav: true) to enable keyboard back-navigation.
 */

import { describe, test, expect, vi } from 'vitest'

// Mock all store imports used by router/index.ts
vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({ setCluster: vi.fn(), setNamespace: vi.fn() }),
}))
vi.mock('@/stores/recentViewsStore', () => ({
  useRecentViewsStore: () => ({ addView: vi.fn(), updateViewPath: vi.fn() }),
}))
vi.mock('@/stores/filterStore', () => ({
  useFilterStore: () => ({
    consumeCarryDisabled: () => false,
    text: '',
    setText: vi.fn(),
    setActive: vi.fn(),
  }),
}))
vi.mock('@/stores/labelFilterStore', () => ({
  useLabelFilterStore: () => ({ setFromSelector: vi.fn() }),
}))
vi.mock('@/stores/fieldFilterStore', () => ({
  useFieldFilterStore: () => ({ setFromSelector: vi.fn() }),
}))
vi.mock('@/config/resourceViewConfig', () => ({
  getViewConfig: () => ({ label: 'Test', icon: 'Box' }),
}))
vi.mock('@/lib/filterParser', () => ({
  stripColumnTerms: (s: string) => s,
}))
vi.mock('@/lib/parseViewFilters', () => ({
  buildEffectivePath: (p: string) => p,
}))
vi.mock('@/composables/usePlatform', () => ({
  consumeSavedRoute: () => null,
  isDesktopMode: () => false,
  isMac: () => false,
}))

// Import router after mocks
import { router } from '@/router/index'

describe('Settings route configuration', () => {
  test('settings route exists', () => {
    const settingsRoute = router.getRoutes().find((r) => r.name === 'settings')
    expect(settingsRoute).toBeDefined()
  })

  test('settings route has hasBackNav meta flag', () => {
    const settingsRoute = router.getRoutes().find((r) => r.name === 'settings')
    expect(settingsRoute?.meta.hasBackNav).toBe(true)
  })

  test('settings route does NOT have isDetail meta flag', () => {
    const settingsRoute = router.getRoutes().find((r) => r.name === 'settings')
    expect(settingsRoute?.meta.isDetail).toBeFalsy()
  })

  test('settings route path resolves to /settings', () => {
    const settingsRoute = router.getRoutes().find((r) => r.name === 'settings')
    expect(settingsRoute?.path).toBe('/settings')
  })
})
