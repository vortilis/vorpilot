/**
 * labelMappingsStore tests
 *
 * Tests CRUD operations for per-resource-type label-to-column mappings,
 * type normalization, duplicate prevention, cleanup of empty arrays,
 * and localStorage persistence.
 */

import { describe, test, expect, beforeEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useLabelMappingsStore } from '../labelMappingsStore'

describe('labelMappingsStore', () => {
  let store: ReturnType<typeof useLabelMappingsStore>

  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
    store = useLabelMappingsStore()
  })

  // ──────────────────────────────────────────
  // Initial state
  // ──────────────────────────────────────────
  describe('initial state', () => {
    test('starts with empty mappings', () => {
      expect(store.mappings).toEqual({})
    })

    test('getConfiguredTypes returns empty array', () => {
      expect(store.getConfiguredTypes()).toEqual([])
    })

    test('getMappings returns empty array for unknown type', () => {
      expect(store.getMappings('pods')).toEqual([])
    })
  })

  // ──────────────────────────────────────────
  // addMapping
  // ──────────────────────────────────────────
  describe('addMapping', () => {
    test('adds a mapping for a resource type', () => {
      store.addMapping('pods', { labelKey: 'app', header: 'App' })

      expect(store.getMappings('pods')).toEqual([
        { labelKey: 'app', header: 'App' },
      ])
    })

    test('adds multiple mappings for same type', () => {
      store.addMapping('pods', { labelKey: 'app', header: 'App' })
      store.addMapping('pods', { labelKey: 'env', header: 'Environment' })

      expect(store.getMappings('pods')).toHaveLength(2)
    })

    test('prevents duplicate labelKey for same resource type', () => {
      store.addMapping('pods', { labelKey: 'app', header: 'App' })
      store.addMapping('pods', { labelKey: 'app', header: 'Application' })

      expect(store.getMappings('pods')).toHaveLength(1)
      // First mapping wins
      expect(store.getMappings('pods')[0].header).toBe('App')
    })

    test('allows same labelKey for different resource types', () => {
      store.addMapping('pods', { labelKey: 'app', header: 'App' })
      store.addMapping('deployments', { labelKey: 'app', header: 'App' })

      expect(store.getMappings('pods')).toHaveLength(1)
      expect(store.getMappings('deployments')).toHaveLength(1)
    })
  })

  // ──────────────────────────────────────────
  // removeMapping
  // ──────────────────────────────────────────
  describe('removeMapping', () => {
    test('removes a mapping by labelKey', () => {
      store.addMapping('pods', { labelKey: 'app', header: 'App' })
      store.addMapping('pods', { labelKey: 'env', header: 'Env' })

      store.removeMapping('pods', 'app')

      expect(store.getMappings('pods')).toEqual([
        { labelKey: 'env', header: 'Env' },
      ])
    })

    test('cleans up empty arrays after last mapping removed', () => {
      store.addMapping('pods', { labelKey: 'app', header: 'App' })
      store.removeMapping('pods', 'app')

      // Key should be removed entirely, not left as empty array
      expect(store.mappings).toEqual({})
    })

    test('no-op when removing from nonexistent type', () => {
      store.removeMapping('pods', 'app')
      expect(store.mappings).toEqual({})
    })

    test('no-op when removing nonexistent labelKey', () => {
      store.addMapping('pods', { labelKey: 'app', header: 'App' })
      store.removeMapping('pods', 'nonexistent')

      expect(store.getMappings('pods')).toHaveLength(1)
    })
  })

  // ──────────────────────────────────────────
  // getMappings
  // ──────────────────────────────────────────
  describe('getMappings', () => {
    test('returns mappings for existing type', () => {
      store.addMapping('pods', { labelKey: 'app', header: 'App' })

      expect(store.getMappings('pods')).toEqual([
        { labelKey: 'app', header: 'App' },
      ])
    })

    test('returns empty array for type with no mappings', () => {
      expect(store.getMappings('services')).toEqual([])
    })
  })

  // ──────────────────────────────────────────
  // getConfiguredTypes
  // ──────────────────────────────────────────
  describe('getConfiguredTypes', () => {
    test('returns types that have mappings', () => {
      store.addMapping('pods', { labelKey: 'app', header: 'App' })
      store.addMapping('deployments', { labelKey: 'env', header: 'Env' })

      const types = store.getConfiguredTypes()
      expect(types).toContain('pods')
      expect(types).toContain('deployments')
      expect(types).toHaveLength(2)
    })

    test('excludes types with empty mappings array', () => {
      store.addMapping('pods', { labelKey: 'app', header: 'App' })
      store.removeMapping('pods', 'app')

      expect(store.getConfiguredTypes()).toEqual([])
    })
  })

  // ──────────────────────────────────────────
  // hasMapping
  // ──────────────────────────────────────────
  describe('hasMapping', () => {
    test('returns false when no mappings exist', () => {
      expect(store.hasMapping('pods', 'app')).toBe(false)
    })

    test('returns true after addMapping', () => {
      store.addMapping('pods', { labelKey: 'app', header: 'app' })
      expect(store.hasMapping('pods', 'app')).toBe(true)
    })

    test('returns false for different key', () => {
      store.addMapping('pods', { labelKey: 'app', header: 'app' })
      expect(store.hasMapping('pods', 'other')).toBe(false)
    })

    test('works with normalizeType (dotted resource types)', () => {
      store.addMapping('apps.deployments', { labelKey: 'app', header: 'app' })
      expect(store.hasMapping('deployments', 'app')).toBe(true)
      expect(store.hasMapping('apps.deployments', 'app')).toBe(true)
    })
  })

  // ──────────────────────────────────────────
  // setMappings
  // ──────────────────────────────────────────
  describe('setMappings', () => {
    test('replaces all mappings for a type', () => {
      store.addMapping('pods', { labelKey: 'old', header: 'Old' })
      store.setMappings('pods', [
        { labelKey: 'new1', header: 'New 1' },
        { labelKey: 'new2', header: 'New 2' },
      ])

      expect(store.getMappings('pods')).toEqual([
        { labelKey: 'new1', header: 'New 1' },
        { labelKey: 'new2', header: 'New 2' },
      ])
    })
  })

  // ──────────────────────────────────────────
  // Type normalization
  // ──────────────────────────────────────────
  describe('type normalization', () => {
    test('normalizes dotted types: apps.deployments -> deployments', () => {
      store.addMapping('apps.deployments', { labelKey: 'app', header: 'App' })

      expect(store.getMappings('deployments')).toEqual([
        { labelKey: 'app', header: 'App' },
      ])
    })

    test('normalizes to lowercase', () => {
      store.addMapping('Pods', { labelKey: 'app', header: 'App' })

      expect(store.getMappings('pods')).toEqual([
        { labelKey: 'app', header: 'App' },
      ])
    })

    test('normalizes dotted + uppercase: Apps.Deployments -> deployments', () => {
      store.addMapping('Apps.Deployments', { labelKey: 'app', header: 'App' })

      expect(store.getMappings('apps.deployments')).toEqual([
        { labelKey: 'app', header: 'App' },
      ])
      expect(store.getMappings('deployments')).toEqual([
        { labelKey: 'app', header: 'App' },
      ])
    })

    test('removeMapping uses normalized type', () => {
      store.addMapping('apps.deployments', { labelKey: 'app', header: 'App' })
      store.removeMapping('Apps.Deployments', 'app')

      expect(store.getMappings('deployments')).toEqual([])
    })
  })

  // ──────────────────────────────────────────
  // localStorage persistence
  // ──────────────────────────────────────────
  describe('localStorage persistence', () => {
    test('loads from localStorage on init', () => {
      const data = { pods: [{ labelKey: 'app', header: 'App' }] }
      localStorage.setItem('vorp-label-mappings', JSON.stringify(data))

      // Re-create pinia to force fresh store initialization
      setActivePinia(createPinia())
      const freshStore = useLabelMappingsStore()

      expect(freshStore.getMappings('pods')).toEqual([
        { labelKey: 'app', header: 'App' },
      ])
    })

    test('handles invalid JSON in localStorage gracefully', () => {
      localStorage.setItem('vorp-label-mappings', '{invalid json}')

      const consoleSpy = vi.spyOn(console, 'error').mockImplementation(() => {})

      // Re-create pinia to force fresh store initialization
      setActivePinia(createPinia())
      const freshStore = useLabelMappingsStore()

      expect(freshStore.mappings).toEqual({})
      consoleSpy.mockRestore()
    })

    test('handles missing localStorage key gracefully', () => {
      // localStorage is already clear from beforeEach
      expect(store.mappings).toEqual({})
    })
  })
})
