/**
 * useSidebarState.test.ts - Unit tests for sidebar expansion and active item state
 *
 * Covers:
 * - isItemActive: exact match, endsWith fallback (no collision), collision guard
 * - activeCategoryKey: full key match, name match, collision guard
 * - isCategoryOpen: manuallyExpanded, active category, userClosed override
 * - setCategoryOpen: add/remove, userClosed tracking
 *
 * Does NOT test: localStorage I/O, scrollToActiveItem (DOM), route watch side-effects
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { ref, computed } from 'vue'
import type { ComputedRef } from 'vue'
import type { NavCategory } from '../useNavigation'

// --- Mock useRouteContext ---
const mockResourceType = ref<string | undefined>(undefined)
vi.mock('@/composables/useRouteContext', () => ({
  useRouteContext: () => ({ resourceType: mockResourceType }),
}))

// --- Mock useDiscoveryStore ---
const mockCollisions = ref<Set<string>>(new Set())
vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => ({
    hasCollision: (name: string) => mockCollisions.value.has(name),
  }),
}))

// --- Mock localStorage ---
import { setupLocalStorageMock, localStorageMock } from '@/test/localStorage-mock'
setupLocalStorageMock()

// Import AFTER mocks are set up
import { useSidebarState } from '../useSidebarState'
import { withSetup } from '@/test/withSetup'

// --- Helpers ---

function makeCategories(
  defs: Array<{ catKey: string; items: Array<{ key: string; name: string }> }>
): ComputedRef<NavCategory[]> {
  const cats: NavCategory[] = defs.map((def, idx) => ({
    key: def.catKey,
    title: def.catKey,
    icon: '',
    order: idx,
    items: def.items.map(i => ({
      key: i.key,
      name: i.name,
      label: i.name,
      path: `/${i.key}`,
      namespaced: false,
      group: '',
      version: 'v1',
      apiGroup: undefined,
    })),
  }))
  return computed(() => cats)
}

function setup(defs: Array<{ catKey: string; items: Array<{ key: string; name: string }> }>) {
  const categories = makeCategories(defs)
  // In a mounted component: its onMounted (storage load, empty here) and
  // onUnmounted (the scroll timer) register; the global afterEach unmounts.
  return withSetup(() => useSidebarState(categories)).result
}

// ===========================
// isItemActive
// ===========================

describe('isItemActive', () => {
  beforeEach(() => {
    mockResourceType.value = undefined
    mockCollisions.value = new Set()
    localStorageMock.clear()
  })

  test('returns false when no active key', () => {
    const { isItemActive } = setup([])
    expect(isItemActive('pods')).toBe(false)
    expect(isItemActive('apps.deployments')).toBe(false)
  })

  test('returns true on exact key match (core resource)', () => {
    mockResourceType.value = 'pods'
    const { isItemActive } = setup([])
    expect(isItemActive('pods')).toBe(true)
  })

  test('returns true on exact key match (grouped resource)', () => {
    mockResourceType.value = 'apps.deployments'
    const { isItemActive } = setup([])
    expect(isItemActive('apps.deployments')).toBe(true)
  })

  test('returns false on non-matching key', () => {
    mockResourceType.value = 'pods'
    const { isItemActive } = setup([])
    expect(isItemActive('apps.deployments')).toBe(false)
  })

  test('returns true via endsWith fallback when no collision', () => {
    // Active key is simple name 'deployments', item key is 'apps.deployments'
    mockResourceType.value = 'deployments'
    mockCollisions.value = new Set() // no collision
    const { isItemActive } = setup([])
    expect(isItemActive('apps.deployments')).toBe(true)
  })

  test('returns false via endsWith when collision exists (regression: issue-33)', () => {
    // 'events' is ambiguous: exists in core and events.k8s.io
    mockResourceType.value = 'events'
    mockCollisions.value = new Set(['events'])
    const { isItemActive } = setup([])
    // Should NOT activate 'events.k8s.io.events' via suffix match
    expect(isItemActive('events.k8s.io.events')).toBe(false)
  })

  test('does not block exact match when collision exists', () => {
    // Even if a collision is registered, an exact key match wins
    mockResourceType.value = 'events'
    mockCollisions.value = new Set(['events'])
    const { isItemActive } = setup([])
    expect(isItemActive('events')).toBe(true)
  })

  test('does not activate wrong item on collision (full regression: issue-33)', () => {
    // Navigate to 'events' (core). Both 'events' and 'events.k8s.io.events' exist.
    mockResourceType.value = 'events'
    mockCollisions.value = new Set(['events'])
    const { isItemActive } = setup([])
    expect(isItemActive('events')).toBe(true)
    expect(isItemActive('events.k8s.io.events')).toBe(false)
  })

  test('returns false for unrelated suffixed key with no collision', () => {
    mockResourceType.value = 'jobs'
    mockCollisions.value = new Set()
    const { isItemActive } = setup([])
    // 'batch.jobs' ends with '.jobs' -- should match
    expect(isItemActive('batch.jobs')).toBe(true)
    // 'batch.cronjobs' does NOT end with '.jobs' -- should not match
    expect(isItemActive('batch.cronjobs')).toBe(false)
  })
})

// ===========================
// activeCategoryKey
// ===========================

describe('activeCategoryKey', () => {
  beforeEach(() => {
    mockResourceType.value = undefined
    mockCollisions.value = new Set()
    localStorageMock.clear()
  })

  test('returns undefined when no active key', () => {
    const cats = [{ catKey: 'workloads', items: [{ key: 'pods', name: 'pods' }] }]
    const { activeCategoryKey } = setup(cats)
    expect(activeCategoryKey.value).toBeUndefined()
  })

  test('matches category by full key (core resource)', () => {
    mockResourceType.value = 'pods'
    const cats = [
      { catKey: 'workloads', items: [{ key: 'pods', name: 'pods' }] },
      { catKey: 'network', items: [{ key: 'services', name: 'services' }] },
    ]
    const { activeCategoryKey } = setup(cats)
    expect(activeCategoryKey.value).toBe('workloads')
  })

  test('matches category by full key (grouped resource)', () => {
    mockResourceType.value = 'apps.deployments'
    const cats = [
      { catKey: 'workloads', items: [{ key: 'apps.deployments', name: 'deployments' }] },
    ]
    const { activeCategoryKey } = setup(cats)
    expect(activeCategoryKey.value).toBe('workloads')
  })

  test('matches category by simple name when no collision', () => {
    // URL uses 'deployments' (simple name), item key is 'apps.deployments'
    mockResourceType.value = 'deployments'
    mockCollisions.value = new Set()
    const cats = [
      { catKey: 'workloads', items: [{ key: 'apps.deployments', name: 'deployments' }] },
    ]
    const { activeCategoryKey } = setup(cats)
    expect(activeCategoryKey.value).toBe('workloads')
  })

  test('does not match by name when collision exists', () => {
    // 'events' is ambiguous -- both categories have an item named 'events'
    mockResourceType.value = 'events'
    mockCollisions.value = new Set(['events'])
    const cats = [
      { catKey: 'core', items: [{ key: 'events', name: 'events' }] },
      { catKey: 'k8s', items: [{ key: 'events.k8s.io.events', name: 'events' }] },
    ]
    const { activeCategoryKey } = setup(cats)
    // Only exact key 'events' matches -- should return 'core' (via key match), not 'k8s'
    expect(activeCategoryKey.value).toBe('core')
  })

  test('regression: events collision -- only correct category returned', () => {
    // Navigate to full key 'events.k8s.io.events' (not ambiguous)
    mockResourceType.value = 'events.k8s.io.events'
    mockCollisions.value = new Set(['events']) // collision registered on simple name
    const cats = [
      { catKey: 'core', items: [{ key: 'events', name: 'events' }] },
      { catKey: 'k8s', items: [{ key: 'events.k8s.io.events', name: 'events' }] },
    ]
    const { activeCategoryKey } = setup(cats)
    // Full key match wins -- 'k8s' category
    expect(activeCategoryKey.value).toBe('k8s')
  })

  test('returns undefined when no category contains active key', () => {
    mockResourceType.value = 'unknown-resource'
    const cats = [
      { catKey: 'workloads', items: [{ key: 'pods', name: 'pods' }] },
    ]
    const { activeCategoryKey } = setup(cats)
    expect(activeCategoryKey.value).toBeUndefined()
  })
})

// ===========================
// isCategoryOpen
// ===========================

describe('isCategoryOpen', () => {
  beforeEach(() => {
    mockResourceType.value = undefined
    mockCollisions.value = new Set()
    localStorageMock.clear()
  })

  test('returns false when no active resource and not manually expanded', () => {
    const { isCategoryOpen } = setup([{ catKey: 'workloads', items: [] }])
    expect(isCategoryOpen('workloads')).toBe(false)
  })

  test('returns true when manually expanded', () => {
    const cats = [{ catKey: 'workloads', items: [{ key: 'pods', name: 'pods' }] }]
    const { isCategoryOpen, setCategoryOpen } = setup(cats)
    setCategoryOpen('workloads', true)
    expect(isCategoryOpen('workloads')).toBe(true)
  })

  test('returns true when active category and not user-closed', () => {
    mockResourceType.value = 'pods'
    const cats = [{ catKey: 'workloads', items: [{ key: 'pods', name: 'pods' }] }]
    const { isCategoryOpen } = setup(cats)
    expect(isCategoryOpen('workloads')).toBe(true)
  })

  test('returns false when user closed active category', () => {
    mockResourceType.value = 'pods'
    const cats = [{ catKey: 'workloads', items: [{ key: 'pods', name: 'pods' }] }]
    const { isCategoryOpen, setCategoryOpen } = setup(cats)
    // User closes the active category
    setCategoryOpen('workloads', false)
    expect(isCategoryOpen('workloads')).toBe(false)
  })

  test('returns false for non-active unrelated category', () => {
    mockResourceType.value = 'pods'
    const cats = [
      { catKey: 'workloads', items: [{ key: 'pods', name: 'pods' }] },
      { catKey: 'network', items: [{ key: 'services', name: 'services' }] },
    ]
    const { isCategoryOpen } = setup(cats)
    expect(isCategoryOpen('network')).toBe(false)
  })
})

// ===========================
// setCategoryOpen
// ===========================

describe('setCategoryOpen', () => {
  beforeEach(() => {
    mockResourceType.value = undefined
    mockCollisions.value = new Set()
    localStorageMock.clear()
  })

  test('adds to manuallyExpanded when open=true', () => {
    const cats = [{ catKey: 'workloads', items: [] }]
    const { isCategoryOpen, setCategoryOpen } = setup(cats)
    expect(isCategoryOpen('workloads')).toBe(false)
    setCategoryOpen('workloads', true)
    expect(isCategoryOpen('workloads')).toBe(true)
  })

  test('removes from manuallyExpanded when open=false', () => {
    const cats = [{ catKey: 'workloads', items: [] }]
    const { isCategoryOpen, setCategoryOpen } = setup(cats)
    setCategoryOpen('workloads', true)
    expect(isCategoryOpen('workloads')).toBe(true)
    setCategoryOpen('workloads', false)
    expect(isCategoryOpen('workloads')).toBe(false)
  })

  test('tracks userClosed when closing active category', () => {
    mockResourceType.value = 'pods'
    const cats = [{ catKey: 'workloads', items: [{ key: 'pods', name: 'pods' }] }]
    const { isCategoryOpen, setCategoryOpen } = setup(cats)
    // Active category auto-opens
    expect(isCategoryOpen('workloads')).toBe(true)
    // User explicitly closes it
    setCategoryOpen('workloads', false)
    // Should stay closed even though it's still the active category
    expect(isCategoryOpen('workloads')).toBe(false)
  })

  test('clears userClosed tracking when re-opening', () => {
    mockResourceType.value = 'pods'
    const cats = [{ catKey: 'workloads', items: [{ key: 'pods', name: 'pods' }] }]
    const { isCategoryOpen, setCategoryOpen } = setup(cats)
    setCategoryOpen('workloads', false)
    expect(isCategoryOpen('workloads')).toBe(false)
    setCategoryOpen('workloads', true)
    // Now manuallyExpanded -- stays open regardless of userClosed
    expect(isCategoryOpen('workloads')).toBe(true)
  })

  test('does not track userClosed for non-active category close', () => {
    mockResourceType.value = 'pods'
    const cats = [
      { catKey: 'workloads', items: [{ key: 'pods', name: 'pods' }] },
      { catKey: 'network', items: [{ key: 'services', name: 'services' }] },
    ]
    const { isCategoryOpen, setCategoryOpen } = setup(cats)
    // Open then close a non-active category
    setCategoryOpen('network', true)
    setCategoryOpen('network', false)
    // workloads (active) is unaffected
    expect(isCategoryOpen('workloads')).toBe(true)
    expect(isCategoryOpen('network')).toBe(false)
  })
})
