/**
 * Tests for recentViewsStore
 *
 * Simple LRU-like store for recent navigation tabs.
 * Stores up to MAX_VIEWS (20) entries with automatic deduplication.
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { useRecentViewsStore } from '../recentViewsStore'
import type { RecentView } from '../recentViewsStore'

// Helper to create a view without timestamp
function createView(overrides: Partial<Omit<RecentView, 'timestamp'>> = {}): Omit<RecentView, 'timestamp'> {
  return {
    path: '/c/prod/pods?ns=default',
    cluster: 'prod',
    namespace: 'default',
    label: 'Pods',
    icon: 'Box',
    ...overrides,
  }
}

describe('recentViewsStore', () => {
  let store: ReturnType<typeof useRecentViewsStore>

  beforeEach(() => {
    store = useRecentViewsStore()
    // Mock Date.now for consistent timestamps
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2025-01-01T12:00:00Z'))
  })

  // =============================================================================
  // addView()
  // =============================================================================

  describe('addView', () => {
    test('adds view to beginning of list', () => {
      store.addView(createView({ path: '/first', label: 'First' }))
      store.addView(createView({ path: '/second', label: 'Second' }))

      expect(store.views).toHaveLength(2)
      expect(store.views[0].label).toBe('Second') // Most recent first
      expect(store.views[1].label).toBe('First')
    })

    test('adds timestamp automatically', () => {
      store.addView(createView())

      expect(store.views[0].timestamp).toBe(Date.now())
    })

    test('deduplicates by path (updates existing)', () => {
      store.addView(createView({ path: '/same', label: 'Old' }))
      vi.advanceTimersByTime(1000) // Advance time
      store.addView(createView({ path: '/same', label: 'New' }))

      expect(store.views).toHaveLength(1)
      expect(store.views[0].label).toBe('New')
      expect(store.views[0].timestamp).toBe(Date.now()) // Updated timestamp
    })

    test('moves duplicate to beginning on re-add', () => {
      store.addView(createView({ path: '/first', label: 'First' }))
      store.addView(createView({ path: '/second', label: 'Second' }))
      store.addView(createView({ path: '/first', label: 'First Updated' }))

      expect(store.views).toHaveLength(2)
      expect(store.views[0].path).toBe('/first')
      expect(store.views[0].label).toBe('First Updated')
      expect(store.views[1].path).toBe('/second')
    })

    test('respects MAX_VIEWS limit (trims old)', () => {
      // Add 22 views (MAX_VIEWS is now 20)
      for (let i = 0; i < 22; i++) {
        store.addView(createView({ path: `/path-${i}`, label: `View ${i}` }))
      }

      expect(store.views).toHaveLength(20)   // was: 10
      expect(store.views[0].path).toBe('/path-21')   // Most recent
      expect(store.views[19].path).toBe('/path-2')   // Oldest kept (was: views[9])
      // path-0 and path-1 should be trimmed
    })
  })

  // =============================================================================
  // removeView()
  // =============================================================================

  describe('removeView', () => {
    test('removes view by path', () => {
      store.addView(createView({ path: '/first' }))
      store.addView(createView({ path: '/second' }))
      store.addView(createView({ path: '/third' }))

      store.removeView('/second')

      expect(store.views).toHaveLength(2)
      expect(store.views.map(v => v.path)).toEqual(['/third', '/first'])
    })

    test('no-op for non-existent path', () => {
      store.addView(createView({ path: '/exists' }))

      store.removeView('/does-not-exist')

      expect(store.views).toHaveLength(1)
      expect(store.views[0].path).toBe('/exists')
    })

    test('handles empty list', () => {
      expect(store.views).toHaveLength(0)
      store.removeView('/any')
      expect(store.views).toHaveLength(0)
    })
  })

  // =============================================================================
  // getTabLabel()
  // =============================================================================

  describe('getTabLabel', () => {
    test('formats as cluster/namespace/label', () => {
      const view: RecentView = {
        path: '/c/prod/pods?ns=default',
        cluster: 'prod',
        namespace: 'default',
        label: 'Pods',
        icon: 'Box',
        timestamp: Date.now(),
      }

      expect(store.getTabLabel(view)).toBe('prod/default/Pods')
    })

    test('handles "All" namespace', () => {
      const view: RecentView = {
        path: '/c/dev/deployments',
        cluster: 'dev',
        namespace: 'All',
        label: 'Deployments',
        icon: 'Layers',
        timestamp: Date.now(),
      }

      expect(store.getTabLabel(view)).toBe('dev/All/Deployments')
    })
  })

  // =============================================================================
  // clearAll()
  // =============================================================================

  describe('clearAll', () => {
    test('empties the list', () => {
      store.addView(createView({ path: '/first' }))
      store.addView(createView({ path: '/second' }))
      store.addView(createView({ path: '/third' }))

      expect(store.views).toHaveLength(3)

      store.clearAll()

      expect(store.views).toHaveLength(0)
    })

    test('handles already empty list', () => {
      expect(store.views).toHaveLength(0)
      store.clearAll()
      expect(store.views).toHaveLength(0)
    })
  })
})
