/**
 * filterStore tests - Example Pinia store tests
 *
 * Demonstrates:
 * - Testing store state changes
 * - Testing computed properties
 * - Testing actions
 */
import { describe, test, expect, beforeEach } from 'vitest'
import { useFilterStore } from '../filterStore'

describe('filterStore', () => {
  let store: ReturnType<typeof useFilterStore>

  beforeEach(() => {
    // Fresh store for each test (Pinia is reset in setup.ts)
    store = useFilterStore()
  })

  describe('initial state', () => {
    test('starts with empty filter text', () => {
      expect(store.text).toBe('')
    })

    test('starts inactive', () => {
      expect(store.isActive).toBe(false)
    })

    test('has no filter stats initially', () => {
      expect(store.filteredCount).toBeNull()
      expect(store.totalCount).toBeNull()
    })
  })

  describe('setText / clear', () => {
    test('sets filter text', () => {
      store.setText('pods')
      expect(store.text).toBe('pods')
    })

    test('clears filter text', () => {
      store.setText('something')
      store.clear()
      expect(store.text).toBe('')
    })
  })

  describe('hasFilter computed', () => {
    test('returns false when empty', () => {
      expect(store.hasFilter).toBe(false)
    })

    test('returns false for whitespace only', () => {
      store.setText('   ')
      expect(store.hasFilter).toBe(false)
    })

    test('returns true when has text', () => {
      store.setText('nginx')
      expect(store.hasFilter).toBe(true)
    })
  })

  describe('setActive', () => {
    test('activates filter', () => {
      store.setActive(true)
      expect(store.isActive).toBe(true)
    })

    test('clears stats but preserves text when deactivated', () => {
      store.setActive(true)
      store.setText('test')
      store.setStats(5, 10)

      store.setActive(false)

      expect(store.isActive).toBe(false)
      // Text is preserved - only cleared explicitly via clear() or router hook
      expect(store.text).toBe('test')
      expect(store.filteredCount).toBeNull()
      expect(store.totalCount).toBeNull()
    })
  })

  describe('setStats / isFiltered', () => {
    test('sets filter statistics', () => {
      store.setStats(5, 10)
      expect(store.filteredCount).toBe(5)
      expect(store.totalCount).toBe(10)
    })

    test('isFiltered returns true when counts differ', () => {
      store.setStats(5, 10)
      expect(store.isFiltered).toBe(true)
    })

    test('isFiltered returns false when counts equal', () => {
      store.setStats(10, 10)
      expect(store.isFiltered).toBe(false)
    })

    test('isFiltered returns false when no stats', () => {
      expect(store.isFiltered).toBe(false)
    })

    test('clearStats resets counts', () => {
      store.setStats(5, 10)
      store.clearStats()
      expect(store.filteredCount).toBeNull()
      expect(store.totalCount).toBeNull()
    })
  })

  describe('disableCarry / consumeCarryDisabled', () => {
    test('consumeCarryDisabled returns false by default', () => {
      expect(store.consumeCarryDisabled()).toBe(false)
    })

    test('disableCarry + consumeCarryDisabled returns true once', () => {
      store.disableCarry()
      expect(store.consumeCarryDisabled()).toBe(true)
    })

    test('consumeCarryDisabled is one-shot (false on second call)', () => {
      store.disableCarry()
      store.consumeCarryDisabled() // consume
      expect(store.consumeCarryDisabled()).toBe(false)
    })

    test('disableCarry does not affect text or isActive', () => {
      store.setText('nginx')
      store.setActive(true)

      store.disableCarry()

      expect(store.text).toBe('nginx')
      expect(store.isActive).toBe(true)
    })

    test('multiple disableCarry calls still consumed by single consume', () => {
      store.disableCarry()
      store.disableCarry()
      expect(store.consumeCarryDisabled()).toBe(true)
      expect(store.consumeCarryDisabled()).toBe(false)
    })
  })
})
