/**
 * portForwardsRoute.test.ts - Unit tests for port-forwards route configuration.
 *
 * Locks in the meta contract of a report's route:
 *   - hasBackNav: true   → enables Esc / Backspace global keyboard binding.
 *   - isReport: true    → sidebar / report-active checks.
 *
 * Mirrors settingsRoute.test.ts (the existing precedent for route-meta tests).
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

describe('Port-forwards route configuration', () => {
  test('port-forwards route exists', () => {
    const route = router.getRoutes().find((r) => r.name === 'port-forwards')
    expect(route).toBeDefined()
  })

  test('port-forwards route has hasBackNav meta flag', () => {
    const route = router.getRoutes().find((r) => r.name === 'port-forwards')
    expect(route?.meta.hasBackNav).toBe(true)
  })

  test('port-forwards route has isReport meta flag', () => {
    const route = router.getRoutes().find((r) => r.name === 'port-forwards')
    expect(route?.meta.isReport).toBe(true)
  })
})
