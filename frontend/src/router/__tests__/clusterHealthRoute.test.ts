/**
 * clusterHealthRoute.test.ts - Unit tests for cluster-health route configuration.
 *
 * Locks in the meta contract added in Roadmap B (TASK-B1.1):
 *   - hasBackNav: true     → enables Esc / Backspace global keyboard binding.
 *   - isReport: true       → sidebar / report-active checks.
 *   - feature === undefined → cluster-health does NOT use the `feature` gate;
 *     it uses the `beforeEnter` admin-gate instead. Accidental addition of a
 *     feature key would shadow the admin gate and warrants a guard.
 *   - beforeEnter is a function → regression guard for the admin-gate being
 *     accidentally dropped while expanding the meta object (silent drop would
 *     leave cluster-health accessible to non-admins).
 *
 * Mirrors portForwardsRoute.test.ts (Roadmap A precedent). Also the admin gate
 * and the cluster redirects over the identity seam. The tabs are child routes
 * of one parent holding the meta and the gate, each with its own link.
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
import { CLUSTER_HEALTH_ROUTE_NAMES } from '@/features/reports/clusterHealthTabs'
import type { RouteLocationNormalized } from 'vue-router'
import { fakeIdentity, useExtension } from '@/test/extension'

// The tabs are child routes of one parent that holds the meta and the gate
// (the default tab shares its path, so the parent is the one with children);
// a resolved route merges the meta of everything it matched.
const parent = () => router.getRoutes().find((r) => r.path === '/c/:cluster/reports/cluster-health' && r.children.length > 0)!
const resolvedMeta = (name: string) => router.resolve({ name, params: { cluster: 'prod' } }).meta

describe('Cluster-health route configuration', () => {
  test('cluster-health route exists', () => {
    const route = router.getRoutes().find((r) => r.name === 'cluster-health')
    expect(route).toBeDefined()
  })

  test.each(CLUSTER_HEALTH_ROUTE_NAMES)('%s has the hasBackNav and isReport meta', (name) => {
    expect(resolvedMeta(name).hasBackNav).toBe(true)
    expect(resolvedMeta(name).isReport).toBe(true)
  })

  test('cluster-health route has NO feature meta key', () => {
    // Regression guard: cluster-health uses beforeEnter admin-gate, not the
    // `feature` gate. Accidental addition would shadow the admin gate.
    expect(resolvedMeta('cluster-health').feature).toBeUndefined()
  })

  test('cluster-health route preserves beforeEnter admin-gate', () => {
    // Regression guard for the implementation-guard scenario:
    // expanding meta to add hasBackNav MUST NOT drop the beforeEnter hook.
    // Silent drop would leave cluster-health accessible to non-admins.
    expect(typeof parent().beforeEnter).toBe('function')
  })

  test('every tab is a child route a link opens, under the gate', () => {
    expect(parent().children.map((c) => c.name)).toEqual([...CLUSTER_HEALTH_ROUTE_NAMES])
    const upgrade = router.resolve('/c/prod/reports/cluster-health/upgrade?target=1.33')
    expect(upgrade.name).toBe('cluster-health-upgrade')
    expect(upgrade.query.target).toBe('1.33')
    expect(upgrade.matched.some((r) => typeof r.beforeEnter === 'function')).toBe(true)
    expect(router.resolve('/c/prod/reports/cluster-health').name).toBe('cluster-health')
  })
})

// The admin gate reads the identity seam (useIdentity): a known
// non-administrator is sent to pods; an administrator, the core alone and a
// user whose role is not known yet go to Cluster Health.
describe('Cluster-health admin gate and redirects', () => {
  const identity = fakeIdentity({ isAdmin: false, known: true })
  useExtension({ identity: identity.source })

  const to = { params: { cluster: 'prod', clusterId: 'prod' } } as unknown as RouteLocationNormalized
  const redirectOf = (path: string) => {
    const record = router.getRoutes().find((r) => r.path === path && typeof r.redirect === 'function')
    expect(record, path).toBeDefined()
    return (record!.redirect as (to: RouteLocationNormalized) => string)(to)
  }
  const gate = () => (parent().beforeEnter as (to: RouteLocationNormalized) => string | undefined)(to)

  test.each(['/c/:cluster', '/c/:cluster/overview'])('%s sends a known non-admin to pods', (path) => {
    identity.facts.isAdmin = false
    expect(redirectOf(path)).toBe('/c/prod/pods')
    identity.facts.isAdmin = null // not known yet: no redirect away from the admin page
    expect(redirectOf(path)).toBe('/c/prod/reports/cluster-health')
    identity.facts.isAdmin = true
    expect(redirectOf(path)).toBe('/c/prod/reports/cluster-health')
  })

  // Off Desktop the cluster page's path keeps the legacy redirect, from its guard.
  test('/clusters/:context outside Desktop sends a known non-admin to pods', () => {
    const page = router.getRoutes().find((r) => r.name === 'cluster-page')!
    const legacy = () => (page.beforeEnter as (to: RouteLocationNormalized) => string | undefined)(
      { params: { context: 'prod' } } as unknown as RouteLocationNormalized,
    )
    identity.facts.isAdmin = false
    expect(legacy()).toBe('/c/prod/pods')
    identity.facts.isAdmin = null
    expect(legacy()).toBe('/c/prod/reports/cluster-health')
    identity.facts.isAdmin = true
    expect(legacy()).toBe('/c/prod/reports/cluster-health')
  })

  test('cluster-health refuses a known non-admin only', () => {
    identity.facts.isAdmin = false
    expect(gate()).toBe('/c/prod/pods')
    identity.facts.isAdmin = true
    expect(gate()).toBeUndefined()
  })
})

describe('Cluster-health admin gate — the core alone', () => {
  test('one anonymous administrator: Cluster Health', () => {
    const to = { params: { cluster: 'prod' } } as unknown as RouteLocationNormalized
    expect((parent().beforeEnter as (to: RouteLocationNormalized) => string | undefined)(to)).toBeUndefined()
  })
})
