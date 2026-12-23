/**
 * clustersRoute.test.ts — the Clusters report and the cluster page: /clusters
 * and /clusters/:context, outside /c/:cluster (the page's parameter is not
 * `cluster`, so the router does not select it), Desktop only — a browser keeps
 * the legacy redirects; the cluster reports that show the page's body opt in
 * by meta, Port Forwards and the session views do not.
 */
import { describe, test, expect, vi } from 'vitest'
import type { NavigationGuardWithThis, RouteLocationNormalized } from 'vue-router'

const setCluster = vi.fn()
vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({ setCluster, setNamespace: vi.fn() }),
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
  isWindows: () => false,
}))

import { router } from '@/router/index'

function route(name: string) {
  return router.getRoutes().find(r => r.name === name)!
}

function enter(name: string, params: Record<string, string> = {}): unknown {
  const guard = route(name).beforeEnter as NavigationGuardWithThis<undefined>
  const to = { params } as unknown as RouteLocationNormalized
  return guard.call(undefined, to, to, () => {})
}

describe('clusters routes', () => {
  test('are /clusters and /clusters/:context, with back-navigation', () => {
    expect(route('clusters').path).toBe('/clusters')
    expect(route('cluster-page').path).toBe('/clusters/:context')
    expect(route('cluster-page').meta.hasBackNav).toBe(true)
  })

  test('enter on Desktop', () => {
    desktop = true
    expect(enter('clusters')).toBeUndefined()
    expect(enter('cluster-page', { context: 'prod' })).toBeUndefined()
  })

  test('keep the legacy redirects outside Desktop', () => {
    desktop = false
    expect(enter('clusters')).toBe('/')
    expect(enter('cluster-page', { context: 'arn:aws:eks:x:1:cluster/a' })).toBe('/c/arn%3Aaws%3Aeks%3Ax%3A1%3Acluster%2Fa/reports/cluster-dashboard')
    desktop = true
  })

  test('a page link encodes a context with a slash and does not select the cluster', async () => {
    const href = router.resolve({ name: 'cluster-page', params: { context: 'arn:aws:eks:x:1:cluster/a' } }).href
    expect(href).toContain('cluster%2Fa')
    setCluster.mockClear()
    await router.push({ name: 'cluster-page', params: { context: 'prod' } })
    expect(setCluster).not.toHaveBeenCalled()
  })

  test('only the polling cluster reports opt into the unavailable body', () => {
    for (const name of ['topology', 'permissions', 'helm-releases']) {
      expect(route(name).meta.unavailableBody, name).toBe(true)
    }
    // Cluster Dashboard's tabs inherit it from their parent route.
    for (const path of ['/c/prod/reports/cluster-dashboard', '/c/prod/reports/cluster-dashboard/upgrade']) {
      expect(router.resolve(path).meta.unavailableBody, path).toBe(true)
    }
    for (const name of ['port-forwards', 'helm-release', 'resource-list', 'cluster-deploy']) {
      expect(route(name).meta.unavailableBody, name).toBeFalsy()
    }
  })
})
