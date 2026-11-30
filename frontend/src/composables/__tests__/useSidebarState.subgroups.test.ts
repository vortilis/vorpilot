/**
 * useSidebarState.subgroups.test.ts - Unit tests for sub-group sidebar state
 *
 * Covers:
 * - isSubGroupOpen returns false by default (sub-groups collapsed)
 * - setSubGroupOpen toggles and persists state
 * - Auto-expand sub-group containing active resource
 * - User close override prevents re-expansion
 * - localStorage persistence (load + save)
 *
 * Does NOT test: scrollToActiveItem (DOM), route watch side-effects (async)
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
  defs: Array<{ catKey: string; items: Array<{ key: string; name: string; group?: string }> }>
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
      group: i.group ?? '',
      version: 'v1',
      apiGroup: undefined,
    })),
  }))
  return computed(() => cats)
}

function setup(defs: Array<{ catKey: string; items: Array<{ key: string; name: string; group?: string }> }>) {
  const categories = makeCategories(defs)
  // In a mounted component: its onMounted loads the stored state, its
  // onUnmounted clears the scroll timer; the global afterEach unmounts.
  return withSetup(() => useSidebarState(categories)).result
}

// ===========================
// isSubGroupOpen (default)
// ===========================

describe('isSubGroupOpen', () => {
  beforeEach(() => {
    mockResourceType.value = undefined
    mockCollisions.value = new Set()
    localStorageMock.clear()
  })

  test('returns false by default (sub-groups collapsed)', () => {
    const { isSubGroupOpen } = setup([
      { catKey: 'custom', items: [{ key: 'cert-manager.io.certs', name: 'certs', group: 'cert-manager.io' }] }
    ])
    expect(isSubGroupOpen('custom:cert-manager.io')).toBe(false)
  })

  test('returns true after setSubGroupOpen(key, true)', () => {
    const { isSubGroupOpen, setSubGroupOpen } = setup([
      { catKey: 'custom', items: [{ key: 'cert-manager.io.certs', name: 'certs', group: 'cert-manager.io' }] }
    ])
    setSubGroupOpen('custom:cert-manager.io', true)
    expect(isSubGroupOpen('custom:cert-manager.io')).toBe(true)
  })

  test('returns false after setSubGroupOpen(key, false)', () => {
    const { isSubGroupOpen, setSubGroupOpen } = setup([
      { catKey: 'custom', items: [{ key: 'cert-manager.io.certs', name: 'certs', group: 'cert-manager.io' }] }
    ])
    setSubGroupOpen('custom:cert-manager.io', true)
    expect(isSubGroupOpen('custom:cert-manager.io')).toBe(true)
    setSubGroupOpen('custom:cert-manager.io', false)
    expect(isSubGroupOpen('custom:cert-manager.io')).toBe(false)
  })
})

// ===========================
// Sub-group auto-expand
// ===========================

describe('sub-group auto-expand', () => {
  beforeEach(() => {
    mockResourceType.value = undefined
    mockCollisions.value = new Set()
    localStorageMock.clear()
  })

  test('auto-expands sub-group containing active CRD resource', () => {
    mockResourceType.value = 'cert-manager.io.certs'
    const { isSubGroupOpen } = setup([
      { catKey: 'custom', items: [
        { key: 'cert-manager.io.certs', name: 'certs', group: 'cert-manager.io' },
        { key: 'argoproj.io.apps', name: 'apps', group: 'argoproj.io' },
      ] }
    ])
    expect(isSubGroupOpen('custom:cert-manager.io')).toBe(true)
    expect(isSubGroupOpen('custom:argoproj.io')).toBe(false)
  })

  test('user can close auto-expanded sub-group', () => {
    mockResourceType.value = 'cert-manager.io.certs'
    const { isSubGroupOpen, setSubGroupOpen } = setup([
      { catKey: 'custom', items: [
        { key: 'cert-manager.io.certs', name: 'certs', group: 'cert-manager.io' },
      ] }
    ])
    expect(isSubGroupOpen('custom:cert-manager.io')).toBe(true)
    setSubGroupOpen('custom:cert-manager.io', false)
    expect(isSubGroupOpen('custom:cert-manager.io')).toBe(false)
  })

  test('does not auto-expand for non-custom categories', () => {
    mockResourceType.value = 'pods'
    const { isSubGroupOpen } = setup([
      { catKey: 'workloads', items: [{ key: 'pods', name: 'pods' }] }
    ])
    // workloads is not 'custom', so no sub-group auto-expand
    expect(isSubGroupOpen('workloads:core')).toBe(false)
  })
})

// ===========================
// localStorage persistence
// ===========================

describe('sub-group localStorage persistence', () => {
  beforeEach(() => {
    mockResourceType.value = undefined
    mockCollisions.value = new Set()
    localStorageMock.clear()
  })

  test('persists manually expanded sub-groups to localStorage', () => {
    const { setSubGroupOpen } = setup([
      { catKey: 'custom', items: [{ key: 'test.io.res', name: 'res', group: 'test.io' }] }
    ])
    setSubGroupOpen('custom:test.io', true)
    const stored = localStorageMock.getItem('vorp:sidebar:expandedSubGroups')
    expect(stored).toBe(JSON.stringify(['custom:test.io']))
  })

  test('removes localStorage key when no sub-groups expanded', () => {
    const { setSubGroupOpen } = setup([
      { catKey: 'custom', items: [{ key: 'test.io.res', name: 'res', group: 'test.io' }] }
    ])
    setSubGroupOpen('custom:test.io', true)
    expect(localStorageMock.getItem('vorp:sidebar:expandedSubGroups')).not.toBeNull()
    setSubGroupOpen('custom:test.io', false)
    expect(localStorageMock.getItem('vorp:sidebar:expandedSubGroups')).toBeNull()
  })

  test('loads expanded sub-groups from storage on mount', () => {
    localStorageMock.setItem('vorp:sidebar:expandedSubGroups', JSON.stringify(['custom:preloaded.io']))
    const { isSubGroupOpen } = setup([
      { catKey: 'custom', items: [{ key: 'preloaded.io.res', name: 'res', group: 'preloaded.io' }] }
    ])
    expect(isSubGroupOpen('custom:preloaded.io')).toBe(true)
  })
})
