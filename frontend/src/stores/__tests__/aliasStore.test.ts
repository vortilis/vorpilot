/**
 * aliasStore tests
 *
 * Tests custom alias management, merging with built-in aliases,
 * conflict detection, and localStorage persistence.
 *
 * Key coverage areas:
 * - Initial state (no custom aliases, built-ins present, no conflicts)
 * - setAlias (add, normalize, override, conflict warning, validation, persistence)
 * - removeAlias (delete by name, no-op if missing, persistence)
 * - removeAliasForResource (delete all for resourceKey, no-op if missing)
 * - mergedAliases computed (custom override built-in, new custom appears, built-in preserved)
 * - conflicts computed (detect conflict, no conflict for new/same-target)
 * - hasCustomAlias (true/false checks)
 * - localStorage persistence (load on init, survive re-creation, handle invalid JSON)
 */

import { describe, test, expect, beforeEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useAliasStore } from '../aliasStore'
import { RESOURCE_ALIASES } from '@/services/commandParser'

describe('aliasStore', () => {
  let store: ReturnType<typeof useAliasStore>

  beforeEach(() => {
    // Clear all localStorage before each test
    localStorage.clear()

    // Create store (which calls load() in init)
    store = useAliasStore()
  })

  describe('initial state', () => {
    test('starts with empty customAliases', () => {
      expect(store.customAliases).toEqual({})
    })

    test('mergedAliases includes all built-in aliases', () => {
      expect(store.mergedAliases).toEqual(RESOURCE_ALIASES)
    })

    test('conflicts is empty when no custom aliases', () => {
      expect(store.conflicts).toEqual([])
    })

    test('hasCustomAlias returns false for any resource', () => {
      expect(store.hasCustomAlias('pods')).toBe(false)
      expect(store.hasCustomAlias('deployments')).toBe(false)
      expect(store.hasCustomAlias('nonexistent')).toBe(false)
    })
  })

  describe('setAlias: basic operations', () => {
    test('adds a new custom alias', () => {
      store.setAlias('mypod', 'pods')

      expect(store.customAliases).toEqual({ mypod: 'pods' })
    })

    test('adds multiple different aliases', () => {
      store.setAlias('mypod', 'pods')
      store.setAlias('mydeploy', 'deployments')

      expect(store.customAliases).toEqual({
        mypod: 'pods',
        mydeploy: 'deployments',
      })
    })

    test('normalizes alias to lowercase', () => {
      store.setAlias('MyPod', 'pods')

      expect(store.customAliases).toEqual({ mypod: 'pods' })
    })

    test('trims whitespace from alias', () => {
      store.setAlias('  mypod  ', 'pods')

      expect(store.customAliases).toEqual({ mypod: 'pods' })
    })

    test('normalizes: lowercase + trim', () => {
      store.setAlias('  MyPod  ', 'pods')

      expect(store.customAliases).toEqual({ mypod: 'pods' })
    })

    test('overrides existing custom alias', () => {
      store.setAlias('mypod', 'pods')
      store.setAlias('mypod', 'deployments')

      expect(store.customAliases).toEqual({ mypod: 'deployments' })
    })
  })

  describe('setAlias: validation', () => {
    test('rejects empty string', () => {
      store.setAlias('', 'pods')

      expect(store.customAliases).toEqual({})
    })

    test('rejects whitespace-only string', () => {
      store.setAlias('   ', 'pods')

      expect(store.customAliases).toEqual({})
    })

    test('rejects alias longer than 20 chars', () => {
      store.setAlias('this-is-a-very-long-alias-name', 'pods')

      expect(store.customAliases).toEqual({})
    })

    test('allows alias exactly 20 chars', () => {
      // 20 chars: 'a' * 20
      const alias20 = 'aaaaaaaaaaaaaaaaaaaa'
      store.setAlias(alias20, 'pods')

      expect(store.customAliases).toEqual({ [alias20]: 'pods' })
    })

    test('rejects alias with spaces in the middle', () => {
      store.setAlias('my pod', 'pods')

      expect(store.customAliases).toEqual({})
    })

    test('rejects alias with spaces after trim would still have spaces', () => {
      // This is "my pod" with internal spaces (not leading/trailing)
      store.setAlias('my pod', 'pods')

      expect(store.customAliases).toEqual({})
    })

    test('allows alias with hyphens', () => {
      store.setAlias('my-pod', 'pods')

      expect(store.customAliases).toEqual({ 'my-pod': 'pods' })
    })

    test('allows alias with underscores', () => {
      store.setAlias('my_pod', 'pods')

      expect(store.customAliases).toEqual({ my_pod: 'pods' })
    })
  })

  describe('setAlias: conflict detection', () => {
    test('warns when custom alias overrides built-in with different target', () => {
      const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})

      // 'po' is built-in for 'pods', we're assigning it to 'deployments'
      store.setAlias('po', 'deployments')

      expect(warnSpy).toHaveBeenCalledWith(
        expect.stringContaining('Custom alias "po" overrides built-in alias for "pods"')
      )
      warnSpy.mockRestore()
    })

    test('does NOT warn when custom alias matches built-in target', () => {
      const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})

      // 'po' is built-in for 'pods', we're assigning it to 'pods' (same target)
      store.setAlias('po', 'pods')

      expect(warnSpy).not.toHaveBeenCalled()
      warnSpy.mockRestore()
    })

    test('does NOT warn when custom alias is new (not in built-in)', () => {
      const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})

      store.setAlias('customnewone', 'pods')

      expect(warnSpy).not.toHaveBeenCalled()
      warnSpy.mockRestore()
    })

    test('saves alias even when there is a conflict warning', () => {
      const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})

      store.setAlias('po', 'deployments')

      expect(store.customAliases).toEqual({ po: 'deployments' })
      expect(warnSpy).toHaveBeenCalled()
      warnSpy.mockRestore()
    })
  })

  describe('setAlias: localStorage persistence', () => {
    test('saves to localStorage on setAlias', () => {
      store.setAlias('mypod', 'pods')

      const stored = localStorage.getItem('vorp:custom-aliases')
      expect(stored).toBe(JSON.stringify({ mypod: 'pods' }))
    })

    test('updates localStorage when adding multiple aliases', () => {
      store.setAlias('mypod', 'pods')
      store.setAlias('mydeploy', 'deployments')

      const stored = localStorage.getItem('vorp:custom-aliases')
      expect(JSON.parse(stored!)).toEqual({
        mypod: 'pods',
        mydeploy: 'deployments',
      })
    })

    test('updates localStorage when overriding existing alias', () => {
      store.setAlias('mypod', 'pods')
      store.setAlias('mypod', 'deployments')

      const stored = localStorage.getItem('vorp:custom-aliases')
      expect(JSON.parse(stored!)).toEqual({ mypod: 'deployments' })
    })

    test('does NOT save to localStorage when validation fails', () => {
      store.setAlias('', 'pods')

      const stored = localStorage.getItem('vorp:custom-aliases')
      expect(stored).toBeNull()
    })
  })

  describe('removeAlias', () => {
    test('removes a custom alias by name', () => {
      store.setAlias('mypod', 'pods')
      store.setAlias('mydeploy', 'deployments')

      store.removeAlias('mypod')

      expect(store.customAliases).toEqual({ mydeploy: 'deployments' })
    })

    test('is a no-op when alias does not exist', () => {
      store.setAlias('mypod', 'pods')

      store.removeAlias('nonexistent')

      expect(store.customAliases).toEqual({ mypod: 'pods' })
    })

    test('removes the only alias', () => {
      store.setAlias('mypod', 'pods')

      store.removeAlias('mypod')

      expect(store.customAliases).toEqual({})
    })

    test('saves to localStorage after removal', () => {
      store.setAlias('mypod', 'pods')
      store.setAlias('mydeploy', 'deployments')

      store.removeAlias('mypod')

      const stored = localStorage.getItem('vorp:custom-aliases')
      expect(JSON.parse(stored!)).toEqual({ mydeploy: 'deployments' })
    })

    test('is case-sensitive by name', () => {
      store.setAlias('mypod', 'pods')

      // removeAlias does NOT normalize, so this is a no-op
      store.removeAlias('MyPod')

      expect(store.customAliases).toEqual({ mypod: 'pods' })
    })
  })

  describe('removeAliasForResource', () => {
    test('removes all aliases pointing to a resourceKey', () => {
      store.setAlias('p', 'pods')
      store.setAlias('pod', 'pods')
      store.setAlias('mydeploy', 'deployments')

      store.removeAliasForResource('pods')

      expect(store.customAliases).toEqual({ mydeploy: 'deployments' })
    })

    test('is a no-op when resourceKey is not aliased', () => {
      store.setAlias('mypod', 'pods')

      store.removeAliasForResource('deployments')

      expect(store.customAliases).toEqual({ mypod: 'pods' })
    })

    test('removes all aliases when resourceKey is the only target', () => {
      store.setAlias('p', 'pods')
      store.setAlias('pod', 'pods')

      store.removeAliasForResource('pods')

      expect(store.customAliases).toEqual({})
    })

    test('saves to localStorage after removal', () => {
      store.setAlias('p', 'pods')
      store.setAlias('mydeploy', 'deployments')

      store.removeAliasForResource('pods')

      const stored = localStorage.getItem('vorp:custom-aliases')
      expect(JSON.parse(stored!)).toEqual({ mydeploy: 'deployments' })
    })

    test('removes multiple aliases for same resourceKey', () => {
      store.setAlias('p', 'pods')
      store.setAlias('po', 'pods')
      store.setAlias('pod', 'pods')

      store.removeAliasForResource('pods')

      expect(store.customAliases).toEqual({})
    })
  })

  describe('hasCustomAlias', () => {
    test('returns true when resource has a custom alias', () => {
      store.setAlias('mypod', 'pods')

      expect(store.hasCustomAlias('pods')).toBe(true)
    })

    test('returns false when resource has no custom alias', () => {
      store.setAlias('mypod', 'pods')

      expect(store.hasCustomAlias('deployments')).toBe(false)
    })

    test('returns true when resource has multiple aliases', () => {
      store.setAlias('p', 'pods')
      store.setAlias('pod', 'pods')

      expect(store.hasCustomAlias('pods')).toBe(true)
    })

    test('returns false for empty store', () => {
      expect(store.hasCustomAlias('pods')).toBe(false)
    })

    test('returns false after alias is removed', () => {
      store.setAlias('mypod', 'pods')
      store.removeAlias('mypod')

      expect(store.hasCustomAlias('pods')).toBe(false)
    })
  })

  describe('mergedAliases computed', () => {
    test('includes all built-in aliases initially', () => {
      for (const [alias, target] of Object.entries(RESOURCE_ALIASES)) {
        expect(store.mergedAliases[alias]).toBe(target)
      }
    })

    test('custom alias overrides built-in with same key', () => {
      // 'po' is built-in for 'pods', override it
      store.setAlias('po', 'deployments')

      expect(store.mergedAliases.po).toBe('deployments')
    })

    test('custom alias adds new entry not in built-in', () => {
      store.setAlias('mynewalias', 'pods')

      expect(store.mergedAliases.mynewalias).toBe('pods')
    })

    test('preserves all built-in aliases when adding custom', () => {
      store.setAlias('mynewalias', 'pods')

      for (const [alias, target] of Object.entries(RESOURCE_ALIASES)) {
        expect(store.mergedAliases[alias]).toBe(target)
      }
    })

    test('removes built-in override when custom alias is deleted', () => {
      store.setAlias('po', 'deployments')
      expect(store.mergedAliases.po).toBe('deployments')

      store.removeAlias('po')

      expect(store.mergedAliases.po).toBe(RESOURCE_ALIASES['po'])
    })

    test('is reactive: updates when customAliases change', () => {
      expect(store.mergedAliases.mynewalias).toBeUndefined()

      store.setAlias('mynewalias', 'pods')

      expect(store.mergedAliases.mynewalias).toBe('pods')
    })
  })

  describe('conflicts computed', () => {
    test('detects conflict when custom alias overrides built-in with different target', () => {
      // 'po' is built-in for 'pods'
      store.setAlias('po', 'deployments')

      expect(store.conflicts).toEqual([
        {
          alias: 'po',
          builtInTarget: 'pods',
          customTarget: 'deployments',
        },
      ])
    })

    test('no conflict when custom alias matches built-in target', () => {
      // 'po' is built-in for 'pods'
      store.setAlias('po', 'pods')

      expect(store.conflicts).toEqual([])
    })

    test('no conflict when custom alias is new (not in built-in)', () => {
      store.setAlias('mynewalias', 'pods')

      expect(store.conflicts).toEqual([])
    })

    test('no conflict when only built-in aliases are used', () => {
      expect(store.conflicts).toEqual([])
    })

    test('detects multiple conflicts', () => {
      // 'po' is built-in for 'pods'
      // 'deploy' is built-in for 'deployments'
      store.setAlias('po', 'deployments')
      store.setAlias('deploy', 'pods')

      expect(store.conflicts).toHaveLength(2)
      expect(store.conflicts).toContainEqual({
        alias: 'po',
        builtInTarget: 'pods',
        customTarget: 'deployments',
      })
      expect(store.conflicts).toContainEqual({
        alias: 'deploy',
        builtInTarget: 'deployments',
        customTarget: 'pods',
      })
    })

    test('removes conflict when conflicting alias is deleted', () => {
      store.setAlias('po', 'deployments')
      expect(store.conflicts).toHaveLength(1)

      store.removeAlias('po')

      expect(store.conflicts).toEqual([])
    })

    test('is reactive: updates when customAliases change', () => {
      expect(store.conflicts).toEqual([])

      store.setAlias('po', 'deployments')

      expect(store.conflicts).toHaveLength(1)
    })
  })

  describe('localStorage persistence', () => {
    test('loads custom aliases from localStorage on store creation', () => {
      const customData = { mypod: 'pods', mydeploy: 'deployments' }
      localStorage.setItem('vorp:custom-aliases', JSON.stringify(customData))

      // Create new store instance (which calls load() in init)
      setActivePinia(createPinia())
      const newStore = useAliasStore()

      expect(newStore.customAliases).toEqual(customData)
    })

    test('survives store re-creation', () => {
      store.setAlias('mypod', 'pods')

      // Create new store instance with same localStorage
      setActivePinia(createPinia())
      const newStore = useAliasStore()

      expect(newStore.customAliases).toEqual({ mypod: 'pods' })
    })

    test('starts empty if localStorage has no stored data', () => {
      // Don't set any data in localStorage
      setActivePinia(createPinia())
      const newStore = useAliasStore()

      expect(newStore.customAliases).toEqual({})
    })

    test('gracefully handles invalid JSON in localStorage', () => {
      localStorage.setItem('vorp:custom-aliases', 'invalid json {')
      const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})

      setActivePinia(createPinia())
      const newStore = useAliasStore()

      // Should not crash, should have empty customAliases
      expect(newStore.customAliases).toEqual({})
      expect(errorSpy).toHaveBeenCalledWith(expect.stringContaining('[AliasStore] Failed to load:'), expect.any(Error))
      errorSpy.mockRestore()
    })

    test('logs error when save fails', () => {
      const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})

      // Mock localStorage.setItem to throw
      const setItemSpy = vi.spyOn(localStorage, 'setItem').mockImplementation(() => {
        throw new Error('Storage quota exceeded')
      })

      store.setAlias('mypod', 'pods')

      expect(errorSpy).toHaveBeenCalledWith(expect.stringContaining('[AliasStore] Failed to save:'), expect.any(Error))

      setItemSpy.mockRestore()
      errorSpy.mockRestore()
    })

    test('preserves other localStorage keys when saving', () => {
      localStorage.setItem('other:key', 'some-value')

      store.setAlias('mypod', 'pods')

      expect(localStorage.getItem('other:key')).toBe('some-value')
      expect(localStorage.getItem('vorp:custom-aliases')).toBe(JSON.stringify({ mypod: 'pods' }))
    })
  })

  describe('integration: combined operations', () => {
    test('add → override → remove → add', () => {
      store.setAlias('mypod', 'pods')
      expect(store.customAliases).toEqual({ mypod: 'pods' })

      store.setAlias('mypod', 'deployments')
      expect(store.customAliases).toEqual({ mypod: 'deployments' })

      store.removeAlias('mypod')
      expect(store.customAliases).toEqual({})

      store.setAlias('mypod', 'statefulsets')
      expect(store.customAliases).toEqual({ mypod: 'statefulsets' })
    })

    test('multiple aliases + conflicts', () => {
      store.setAlias('mypod', 'pods')
      store.setAlias('po', 'deployments') // conflict: po is built-in for pods
      store.setAlias('custom', 'jobs')

      expect(Object.keys(store.customAliases)).toHaveLength(3)
      expect(store.conflicts).toHaveLength(1)
      expect(store.hasCustomAlias('pods')).toBe(true)
      expect(store.hasCustomAlias('deployments')).toBe(true)
      expect(store.hasCustomAlias('jobs')).toBe(true)
    })

    test('removeAliasForResource with conflicting alias', () => {
      store.setAlias('p', 'pods')
      store.setAlias('mydeploy', 'deployments')
      store.setAlias('po', 'pods') // Built-in is also po→pods, no conflict

      expect(store.conflicts).toHaveLength(0)

      // Remove all aliases for pods
      store.removeAliasForResource('pods')

      expect(store.customAliases).toEqual({ mydeploy: 'deployments' })
      expect(store.conflicts).toEqual([])
    })

    test('conflict: custom po→deployments, then removeAliasForResource pods', () => {
      store.setAlias('po', 'pods') // Built-in alias, no conflict
      store.setAlias('mydeploy', 'deployments')
      store.setAlias('po', 'deployments') // Override po to point to deployments, creates conflict

      expect(store.conflicts).toHaveLength(1)

      // Remove all aliases for pods - po still points to deployments
      store.removeAliasForResource('pods')

      // After removal, po still points to deployments (conflict still exists)
      expect(store.customAliases).toEqual({ mydeploy: 'deployments', po: 'deployments' })
      expect(store.conflicts).toHaveLength(1) // po still conflicts: custom→deployments but built-in→pods
    })

    test('persistence across load→modify→reload', () => {
      store.setAlias('mypod', 'pods')
      store.setAlias('mydeploy', 'deployments')

      // Reload store
      setActivePinia(createPinia())
      const reloadedStore = useAliasStore()

      expect(reloadedStore.customAliases).toEqual({
        mypod: 'pods',
        mydeploy: 'deployments',
      })

      reloadedStore.setAlias('custom', 'jobs')

      // Reload again
      setActivePinia(createPinia())
      const finalStore = useAliasStore()

      expect(finalStore.customAliases).toEqual({
        mypod: 'pods',
        mydeploy: 'deployments',
        custom: 'jobs',
      })
    })
  })
})
