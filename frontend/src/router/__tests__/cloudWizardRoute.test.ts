/**
 * cloudWizardRoute.test.ts — the add-from-cloud wizard's route:
 * /kubeconfig/cloud, outside /c/:cluster, with keyboard back-navigation;
 * Desktop only — in a browser (the Server) it goes home.
 */
import { describe, test, expect, vi } from 'vitest'
import type { NavigationGuardWithThis, RouteLocationNormalized } from 'vue-router'

vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({ setCluster: vi.fn(), setNamespace: vi.fn() }),
}))
vi.mock('@/stores/recentViewsStore', () => ({
  useRecentViewsStore: () => ({ addView: vi.fn(), updateViewPath: vi.fn() }),
}))
vi.mock('@/stores/filterStore', () => ({
  useFilterStore: () => ({ consumeCarryDisabled: () => false, text: '', setText: vi.fn(), setActive: vi.fn() }),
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
let desktop = true
vi.mock('@/composables/usePlatform', () => ({
  consumeSavedRoute: () => null,
  isDesktopMode: () => desktop,
  isMac: () => false,
}))

import { router } from '@/router/index'

function wizardRoute() {
  return router.getRoutes().find(r => r.name === 'kubeconfig-cloud')!
}

function enter(): unknown {
  const guard = wizardRoute().beforeEnter as NavigationGuardWithThis<undefined>
  const to = {} as RouteLocationNormalized
  return guard.call(undefined, to, to, () => {})
}

describe('add-from-cloud route', () => {
  test('is /kubeconfig/cloud, outside the cluster routes, with back-navigation', () => {
    expect(wizardRoute().path).toBe('/kubeconfig/cloud')
    expect(wizardRoute().meta.hasBackNav).toBe(true)
  })

  test('enters on Desktop', () => {
    desktop = true
    expect(enter()).toBeUndefined()
  })

  test('goes home outside Desktop', () => {
    desktop = false
    expect(enter()).toBe('/')
  })
})
