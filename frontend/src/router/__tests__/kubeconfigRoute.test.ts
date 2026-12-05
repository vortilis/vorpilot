/**
 * kubeconfigRoute.test.ts — the kubeconfig page's route: /kubeconfig, outside
 * /c/:cluster, with keyboard back-navigation; Desktop only — in a browser
 * (the Server) it goes home.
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

function kubeconfigRoute() {
  return router.getRoutes().find(r => r.name === 'kubeconfig')!
}

function enter(): unknown {
  const guard = kubeconfigRoute().beforeEnter as NavigationGuardWithThis<undefined>
  const to = {} as RouteLocationNormalized
  return guard.call(undefined, to, to, () => {})
}

describe('kubeconfig route', () => {
  test('is /kubeconfig, outside the cluster routes, with back-navigation', () => {
    expect(kubeconfigRoute().path).toBe('/kubeconfig')
    expect(kubeconfigRoute().meta.hasBackNav).toBe(true)
    expect(kubeconfigRoute().meta.isReport).toBeFalsy()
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
