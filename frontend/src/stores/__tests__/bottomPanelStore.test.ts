/**
 * bottomPanelStore tests — bulk-close store actions + tabFilters persistence
 *
 * Covers: removeAllTabs, removeOtherTabs, removeTab refactor regression,
 * tabFilters get/update/cleanup lifecycle
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { useBottomPanelStore } from '../bottomPanelStore'

vi.mock('../shellSessionStore', () => ({
  useShellSessionStore: () => ({ destroySession: vi.fn() }),
}))
vi.mock('../execSessionStore', () => ({
  useExecSessionStore: () => ({ destroySession: vi.fn() }),
}))
vi.mock('../xtermStore', () => ({
  useXtermStore: () => ({ destroy: vi.fn() }),
}))

describe('bottomPanelStore', () => {
  let store: ReturnType<typeof useBottomPanelStore>

  beforeEach(() => {
    store = useBottomPanelStore()
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('removeAllTabs', () => {
    test('clears all tabs and collapses panel', () => {
      store.addTab({ type: 'logs', label: 'Logs: nginx', icon: 'ScrollText' })
      store.addTab({ type: 'logs', label: 'Logs: redis', icon: 'ScrollText' })
      expect(store.tabs).toHaveLength(2)
      expect(store.isExpanded).toBe(true)

      store.removeAllTabs()

      expect(store.tabs).toHaveLength(0)
      expect(store.activeTabId).toBeNull()
      expect(store.isExpanded).toBe(false)
    })

    test('is a no-op when no tabs exist', () => {
      store.removeAllTabs()
      expect(store.tabs).toHaveLength(0)
      expect(store.isExpanded).toBe(false)
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('removeOtherTabs', () => {
    test('removes all tabs except the specified one', () => {
      store.addTab({ type: 'logs', label: 'Logs: A', icon: 'ScrollText' })
      const id2 = store.addTab({ type: 'logs', label: 'Logs: B', icon: 'ScrollText' })!
      store.addTab({ type: 'logs', label: 'Logs: C', icon: 'ScrollText' })

      store.removeOtherTabs(id2)

      expect(store.tabs).toHaveLength(1)
      expect(store.tabs[0].id).toBe(id2)
    })

    test('activates the kept tab', () => {
      const id1 = store.addTab({ type: 'logs', label: 'Logs: A', icon: 'ScrollText' })!
      store.addTab({ type: 'logs', label: 'Logs: B', icon: 'ScrollText' })

      store.removeOtherTabs(id1)

      expect(store.activeTabId).toBe(id1)
    })

    test('does nothing if keepId not found', () => {
      store.addTab({ type: 'logs', label: 'Logs: A', icon: 'ScrollText' })

      store.removeOtherTabs('nonexistent-id')

      expect(store.tabs).toHaveLength(1)
    })

    test('does not collapse panel when one tab remains', () => {
      const id1 = store.addTab({ type: 'logs', label: 'Logs: A', icon: 'ScrollText' })!
      store.addTab({ type: 'logs', label: 'Logs: B', icon: 'ScrollText' })

      store.removeOtherTabs(id1)

      expect(store.isExpanded).toBe(true)
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('removeTab (regression after _cleanupTab extraction)', () => {
    test('removes a tab and collapses panel when last tab', () => {
      const id = store.addTab({ type: 'logs', label: 'Logs: test', icon: 'ScrollText' })!

      store.removeTab(id)

      expect(store.tabs).toHaveLength(0)
      expect(store.isExpanded).toBe(false)
    })

    test('activates previous tab after removal', () => {
      const id1 = store.addTab({ type: 'logs', label: 'Logs: A', icon: 'ScrollText' })!
      const id2 = store.addTab({ type: 'logs', label: 'Logs: B', icon: 'ScrollText' })!

      store.removeTab(id2)

      expect(store.activeTabId).toBe(id1)
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('tabFilters', () => {
    test('getTabFilters returns undefined for unknown tab', () => {
      expect(store.getTabFilters('nonexistent')).toBeUndefined()
    })

    test('updateTabFilters creates entry if not exists', () => {
      const tabId = store.addTab({ type: 'logs', label: 'Logs: test', icon: 'ScrollText' })!
      store.updateTabFilters(tabId, { containerFilter: 'nginx', timeRange: 15 })

      const filters = store.getTabFilters(tabId)
      expect(filters).toBeDefined()
      expect(filters?.containerFilter).toBe('nginx')
      expect(filters?.timeRange).toBe(15)
    })

    test('updateTabFilters merges partial updates without losing existing fields', () => {
      const tabId = store.addTab({ type: 'logs', label: 'Logs: test', icon: 'ScrollText' })!
      store.updateTabFilters(tabId, { containerFilter: 'nginx' })
      store.updateTabFilters(tabId, { timeRange: 30 })

      const filters = store.getTabFilters(tabId)
      expect(filters?.containerFilter).toBe('nginx')
      expect(filters?.timeRange).toBe(30)
    })

    test('updateTabFilters overwrites existing field values', () => {
      const tabId = store.addTab({ type: 'logs', label: 'Logs: test', icon: 'ScrollText' })!
      store.updateTabFilters(tabId, { containerFilter: 'nginx' })
      store.updateTabFilters(tabId, { containerFilter: 'redis' })

      const filters = store.getTabFilters(tabId)
      expect(filters?.containerFilter).toBe('redis')
    })

    test('removeTab cleans up tabFilters entry', () => {
      const tabId = store.addTab({ type: 'logs', label: 'Logs: test', icon: 'ScrollText' })!
      store.updateTabFilters(tabId, { wrapLines: false })
      expect(store.getTabFilters(tabId)).toBeDefined()

      store.removeTab(tabId)
      expect(store.getTabFilters(tabId)).toBeUndefined()
    })

    test('removeAllTabs cleans up all tabFilters entries', () => {
      const id1 = store.addTab({ type: 'logs', label: 'Logs: a', icon: 'ScrollText' })!
      const id2 = store.addTab({ type: 'logs', label: 'Logs: b', icon: 'ScrollText' })!
      store.updateTabFilters(id1, { timeRange: 5 })
      store.updateTabFilters(id2, { timeRange: 15 })

      store.removeAllTabs()
      expect(store.getTabFilters(id1)).toBeUndefined()
      expect(store.getTabFilters(id2)).toBeUndefined()
    })

    test('removeOtherTabs cleans up filters for removed tabs only', () => {
      const id1 = store.addTab({ type: 'logs', label: 'Logs: keep', icon: 'ScrollText' })!
      const id2 = store.addTab({ type: 'logs', label: 'Logs: remove', icon: 'ScrollText' })!
      store.updateTabFilters(id1, { bufferLimit: 500 })
      store.updateTabFilters(id2, { bufferLimit: 5000 })

      store.removeOtherTabs(id1)
      expect(store.getTabFilters(id1)?.bufferLimit).toBe(500)
      expect(store.getTabFilters(id2)).toBeUndefined()
    })

    test('updateTabFilters for exec panel fields', () => {
      const tabId = store.addTab({ type: 'exec', label: 'Exec: test', icon: 'SquareTerminal' })!
      store.updateTabFilters(tabId, { selectedShell: '/bin/sh', selectedContainer: 'sidecar' })

      const filters = store.getTabFilters(tabId)
      expect(filters?.selectedShell).toBe('/bin/sh')
      expect(filters?.selectedContainer).toBe('sidecar')
    })
  })
})
