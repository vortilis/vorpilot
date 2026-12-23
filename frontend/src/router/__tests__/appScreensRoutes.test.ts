/**
 * appScreensRoutes.test.ts — every screen of lib/appScreens.ts is a route of
 * the app: an app screen's path, a cluster report's segment under /c/:cluster.
 * What's new and the sidebar link there; a renamed route would otherwise fall
 * through to a catch-all redirect without a word — home, or for an unknown
 * report the cluster's default screen — so a screen must resolve to a named
 * route that redirects nowhere.
 */
import { describe, test, expect, vi } from 'vitest'

vi.mock('@/stores/contextStore', () => ({ useContextStore: () => ({ setCluster: vi.fn(), setNamespace: vi.fn() }) }))
vi.mock('@/stores/recentViewsStore', () => ({ useRecentViewsStore: () => ({ addView: vi.fn(), updateViewPath: vi.fn() }) }))
vi.mock('@/stores/filterStore', () => ({
  useFilterStore: () => ({ consumeCarryDisabled: () => false, text: '', setText: vi.fn(), setActive: vi.fn() }),
}))
vi.mock('@/stores/labelFilterStore', () => ({ useLabelFilterStore: () => ({ setFromSelector: vi.fn() }) }))
vi.mock('@/stores/fieldFilterStore', () => ({ useFieldFilterStore: () => ({ setFromSelector: vi.fn() }) }))
vi.mock('@/config/resourceViewConfig', () => ({ getViewConfig: () => ({ label: 'Test', icon: 'Box' }) }))
vi.mock('@/lib/filterParser', () => ({ stripColumnTerms: (s: string) => s }))
vi.mock('@/lib/parseViewFilters', () => ({ buildEffectivePath: (p: string) => p }))
vi.mock('@/composables/usePlatform', () => ({
  consumeSavedRoute: () => null, isDesktopMode: () => true, isMac: () => false, isWindows: () => false,
}))

import { router } from '@/router/index'
import { APP_SCREENS } from '@/lib/appScreens'

describe('app screens', () => {
  test.each(Object.entries(APP_SCREENS))('%s is a route of the app', (_, screen) => {
    const path = screen.path ?? `/c/dev/reports/${screen.report}`
    const resolved = router.resolve(path)
    expect(resolved.matched.length, path).toBeGreaterThan(0)
    expect(resolved.name, path).toBeTruthy()
    expect(resolved.matched.some(r => r.redirect), path).toBe(false)
  })
})
