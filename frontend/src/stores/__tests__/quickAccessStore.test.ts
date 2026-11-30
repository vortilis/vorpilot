/**
 * quickAccessStore.test.ts - Tests for display mode functionality
 *
 * Tests the displayMode state management: default value, cycling,
 * localStorage persistence, and invalid value handling.
 * Verifies display mode uses separate localStorage key from favorites.
 *
 * Also covers first-run default-preset seeding (Bug A from Wave C smoke
 * round 1): empty key vs absent key distinction.
 */
import { describe, test, expect, beforeEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useQuickAccessStore } from '../quickAccessStore'

describe('quickAccessStore - displayMode', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  test('defaults to full mode when no stored value', () => {
    const store = useQuickAccessStore()
    expect(store.displayMode).toBe('full')
  })

  test('cycles through modes: full -> grid -> badges -> full', () => {
    const store = useQuickAccessStore()

    store.cycleDisplayMode()
    expect(store.displayMode).toBe('grid')

    store.cycleDisplayMode()
    expect(store.displayMode).toBe('badges')

    store.cycleDisplayMode()
    expect(store.displayMode).toBe('hidden')

    store.cycleDisplayMode()
    expect(store.displayMode).toBe('full')
  })

  test('persists display mode to localStorage on cycle', () => {
    const store = useQuickAccessStore()
    store.cycleDisplayMode()

    expect(localStorage.getItem('vorp:quick-access-mode')).toBe('grid')
  })

  test('restores display mode from localStorage on store creation', () => {
    localStorage.setItem('vorp:quick-access-mode', 'badges')

    const store = useQuickAccessStore()
    expect(store.displayMode).toBe('badges')
  })

  test('falls back to full for invalid stored value', () => {
    localStorage.setItem('vorp:quick-access-mode', 'invalid')

    const store = useQuickAccessStore()
    expect(store.displayMode).toBe('full')
  })

  test('does not affect favorites localStorage key', () => {
    const existingFavorites = JSON.stringify([{ slot: 1, name: 'pods', key: 'pods', gvr: 'core/v1/pods' }])
    localStorage.setItem('vorp:quick-access', existingFavorites)

    const store = useQuickAccessStore()
    store.cycleDisplayMode()

    // Favorites should be unchanged
    expect(localStorage.getItem('vorp:quick-access')).toBe(existingFavorites)
    // Display mode stored separately
    expect(localStorage.getItem('vorp:quick-access-mode')).toBe('grid')
  })
})

describe('quickAccessStore - first-run default seeding', () => {
  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
  })

  test('load() seeds 3 presets on first run (key absent)', () => {
    // No prior key — fresh install.
    expect(localStorage.getItem('vorp:quick-access')).toBeNull()

    const store = useQuickAccessStore()

    expect(store.favorites.length).toBe(3)
    expect(store.favorites.map((f) => f.name)).toEqual(['pods', 'deployments', 'services'])
    // Persisted immediately so next load sees the array.
    const stored = localStorage.getItem('vorp:quick-access')
    expect(stored).not.toBeNull()
    expect(stored).not.toBe('[]')
  })

  test('load() does NOT re-seed if user cleared favorites (key === "[]")', () => {
    localStorage.setItem('vorp:quick-access', '[]')

    const store = useQuickAccessStore()

    expect(store.favorites.length).toBe(0)
    expect(localStorage.getItem('vorp:quick-access')).toBe('[]')
  })

  test('load() restores existing favorites without re-seeding', () => {
    const existing = JSON.stringify([
      { slot: 1, name: 'configmaps', key: 'configmaps', gvr: 'core/v1/configmaps' },
    ])
    localStorage.setItem('vorp:quick-access', existing)

    const store = useQuickAccessStore()

    expect(store.favorites.length).toBe(1)
    expect(store.favorites[0].name).toBe('configmaps')
  })

  test('all nine slots are open to everyone (no licence tiers)', () => {
    setActivePinia(createPinia())
    const store = useQuickAccessStore()
    expect(store.sortedFavorites.map((s) => s.name)).toEqual(['pods', 'deployments', 'services'])
    for (let i = 4; i <= 9; i++) {
      expect(store.add(`res${i}`, `core.res${i}`, `core/v1/res${i}`)).toBe(true)
    }
    expect(store.favorites.length).toBe(9)
    expect(store.canAddSlot()).toBe(false)
    expect(store.add('one-more', 'core.one-more', 'core/v1/one-more')).toBe(false)
  })
})
