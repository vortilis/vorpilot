/**
 * Tests for pinnedReportsStore
 *
 * Covers: load(), save(), toggle(), isPinned(), pinnedList
 * localStorage persistence with error handling.
 * Vue Set reactivity re-assignment on toggle.
 */
import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import { usePinnedReportsStore } from '../pinnedReportsStore'

const STORAGE_KEY = 'vorp:pinned-reports'

describe('pinnedReportsStore', () => {
  let store: ReturnType<typeof usePinnedReportsStore>

  beforeEach(() => {
    localStorage.clear()
    store = usePinnedReportsStore()
  })

  afterEach(() => {
    localStorage.clear()
    vi.restoreAllMocks()
  })

  // =============================================================================
  // load()
  // =============================================================================

  describe('load()', () => {
    test('initializes with empty Set when localStorage is empty', () => {
      expect(store.pinnedList).toEqual([])
    })

    test('restores pinned IDs from valid JSON array', () => {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(['permissions', 'cluster-health']))
      store.load()

      expect(store.pinnedList).toContain('permissions')
      expect(store.pinnedList).toContain('cluster-health')
      expect(store.pinnedList).toHaveLength(2)
    })

    test('handles malformed JSON without throwing', () => {
      localStorage.setItem(STORAGE_KEY, 'not-valid-json{')
      expect(() => store.load()).not.toThrow()
      expect(store.pinnedList).toEqual([])
    })

    test('ignores non-string entries in stored array', () => {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(['permissions', 42, null, true, 'port-forwards']))
      store.load()

      expect(store.pinnedList).toEqual(['permissions', 'port-forwards'])
    })

    test('handles non-array JSON value without restoring', () => {
      localStorage.setItem(STORAGE_KEY, JSON.stringify({ ids: ['permissions'] }))
      store.load()

      expect(store.pinnedList).toEqual([])
    })

    test('handles stored empty array', () => {
      localStorage.setItem(STORAGE_KEY, '[]')
      store.load()

      expect(store.pinnedList).toEqual([])
    })
  })

  // =============================================================================
  // toggle()
  // =============================================================================

  describe('toggle()', () => {
    test('adds id when not present', () => {
      store.toggle('permissions')

      expect(store.isPinned('permissions')).toBe(true)
    })

    test('removes id when already present', () => {
      store.toggle('permissions')
      store.toggle('permissions')

      expect(store.isPinned('permissions')).toBe(false)
    })

    test('pin then unpin returns to empty state', () => {
      store.toggle('topology')
      expect(store.pinnedList).toHaveLength(1)

      store.toggle('topology')
      expect(store.pinnedList).toHaveLength(0)
    })

    test('preserves insertion order for multiple IDs', () => {
      store.toggle('topology')
      store.toggle('permissions')
      store.toggle('port-forwards')

      expect(store.pinnedList).toEqual(['topology', 'permissions', 'port-forwards'])
    })

    test('persists to localStorage on each toggle', () => {
      store.toggle('permissions')
      const stored = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? '[]')
      expect(stored).toContain('permissions')

      store.toggle('permissions')
      const stored2 = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? '["x"]')
      expect(stored2).not.toContain('permissions')
    })

    test('triggers reactivity (pinnedList reflects change immediately)', () => {
      expect(store.pinnedList).toHaveLength(0)
      store.toggle('cluster-health')
      expect(store.pinnedList).toHaveLength(1)
    })
  })

  // =============================================================================
  // isPinned()
  // =============================================================================

  describe('isPinned()', () => {
    test('returns true for a pinned id', () => {
      store.toggle('topology')
      expect(store.isPinned('topology')).toBe(true)
    })

    test('returns false for an unknown id', () => {
      expect(store.isPinned('topology')).toBe(false)
    })

    test('returns false after unpinning', () => {
      store.toggle('permissions')
      store.toggle('permissions')
      expect(store.isPinned('permissions')).toBe(false)
    })
  })

  // =============================================================================
  // pinnedList
  // =============================================================================

  describe('pinnedList', () => {
    test('is empty initially', () => {
      expect(store.pinnedList).toEqual([])
    })

    test('reflects current pinned Set as an array', () => {
      store.toggle('permissions')
      store.toggle('cluster-health')

      expect(store.pinnedList).toHaveLength(2)
      expect(store.pinnedList).toContain('permissions')
      expect(store.pinnedList).toContain('cluster-health')
    })
  })

  // =============================================================================
  // save()
  // =============================================================================

  describe('save()', () => {
    test('writes current IDs as JSON array to localStorage', () => {
      store.toggle('permissions')
      store.toggle('port-forwards')
      store.save()

      const stored = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? '[]')
      expect(stored).toContain('permissions')
      expect(stored).toContain('port-forwards')
    })

    test('handles localStorage failure gracefully without throwing', () => {
      vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
        throw new Error('QuotaExceededError')
      })

      expect(() => store.save()).not.toThrow()
    })
  })
})
