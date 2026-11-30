/**
 * Tests for pinnedViewsStore
 *
 * Covers: pin(), unpin(), updateActivePin(), reorderPins(),
 * setActivePinId(), localStorage persistence,
 * MAX_PINS guard, validation on load.
 */
import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'

// These tests exercise persistence mechanics on the shared key a Desktop or
// CE profile uses; per-user keying is covered by pinnedViewsStore.userScope.test.ts.
vi.mock('@/composables/useUserScopedKey', async () => {
  const { computed } = await import('vue')
  return { useUserScopedKey: (base: string) => computed(() => base) }
})

import { usePinnedViewsStore } from '../pinnedViewsStore'
import type { PinnedView } from '../pinnedViewsStore'

function createPinData(overrides: Partial<Omit<PinnedView, 'id' | 'pinnedAt'>> = {}) {
  return {
    type: 'list' as const,
    path: '/c/prod/pods?ns=default',
    cluster: 'prod',
    namespace: 'default',
    label: 'Pods',
    icon: 'Box',
    ...overrides,
  }
}

describe('pinnedViewsStore', () => {
  let store: ReturnType<typeof usePinnedViewsStore>

  beforeEach(() => {
    localStorage.clear()
    store = usePinnedViewsStore()
  })

  afterEach(() => {
    localStorage.clear()
    vi.restoreAllMocks()
  })

  // =============================================================================
  // pin()
  // =============================================================================

  describe('pin()', () => {
    test('adds a new pin to pinnedViews', () => {
      store.pin(createPinData())

      expect(store.pinnedViews).toHaveLength(1)
      expect(store.pinnedViews[0].label).toBe('Pods')
      expect(store.pinnedViews[0].cluster).toBe('prod')
      expect(store.pinnedViews[0].namespace).toBe('default')
    })

    test('returns the created PinnedView with generated id and pinnedAt', () => {
      const before = Date.now()
      const pin = store.pin(createPinData())

      expect(pin).not.toBeNull()
      expect(typeof pin!.id).toBe('string')
      expect(pin!.id.length).toBeGreaterThan(0)
      expect(pin!.pinnedAt).toBeGreaterThanOrEqual(before)
    })

    test('sets activePinId to new pin id', () => {
      const pin = store.pin(createPinData())

      expect(store.activePinId).toBe(pin!.id)
    })

    test('does not exceed MAX_PINS (returns null when full)', () => {
      // Fill up to MAX_PINS (20)
      for (let i = 0; i < 20; i++) {
        const result = store.pin(createPinData({ path: `/c/prod/pods?ns=ns${i}` }))
        expect(result).not.toBeNull()
      }

      expect(store.pinnedViews).toHaveLength(20)

      // 21st pin should be rejected
      const overflow = store.pin(createPinData({ path: '/c/prod/pods?ns=overflow' }))
      expect(overflow).toBeNull()
      expect(store.pinnedViews).toHaveLength(20)
    })

    test('saves to localStorage after pin', () => {
      store.pin(createPinData())

      const stored = localStorage.getItem('vorp:pinned-views')
      expect(stored).not.toBeNull()
      const parsed = JSON.parse(stored!)
      expect(parsed).toHaveLength(1)
      expect(parsed[0].label).toBe('Pods')
    })

    test('appends pins in insertion order', () => {
      store.pin(createPinData({ label: 'Pods', path: '/c/prod/pods' }))
      store.pin(createPinData({ label: 'Deployments', path: '/c/prod/deployments' }))

      expect(store.pinnedViews[0].label).toBe('Pods')
      expect(store.pinnedViews[1].label).toBe('Deployments')
    })
  })

  // =============================================================================
  // unpin()
  // =============================================================================

  describe('unpin()', () => {
    test('removes pin by id', () => {
      const pin = store.pin(createPinData())!
      store.pin(createPinData({ label: 'Deployments', path: '/c/prod/deployments' }))

      store.unpin(pin.id)

      expect(store.pinnedViews).toHaveLength(1)
      expect(store.pinnedViews[0].label).toBe('Deployments')
    })

    test('clears activePinId if removed pin was active', () => {
      const pin = store.pin(createPinData())!
      // activePinId is set to the new pin after pin()

      store.unpin(pin.id)

      expect(store.activePinId).toBeNull()
    })

    test('does NOT clear activePinId if a different pin was removed', () => {
      const pin1 = store.pin(createPinData({ label: 'Pods', path: '/c/prod/pods' }))!
      const pin2 = store.pin(createPinData({ label: 'Deployments', path: '/c/prod/deployments' }))!
      // activePinId is now pin2.id

      store.unpin(pin1.id)

      expect(store.activePinId).toBe(pin2.id)
    })

    test('no-op for unknown id', () => {
      store.pin(createPinData())

      store.unpin('non-existent-id')

      expect(store.pinnedViews).toHaveLength(1)
    })

    test('saves to localStorage after unpin', () => {
      const pin = store.pin(createPinData())!
      store.unpin(pin.id)

      const stored = localStorage.getItem('vorp:pinned-views')
      const parsed = JSON.parse(stored!)
      expect(parsed).toHaveLength(0)
    })
  })

  // =============================================================================
  // updateActivePin()
  // =============================================================================

  describe('updateActivePin()', () => {
    test('updates path and namespace of active pin', () => {
      const pin = store.pin(createPinData())!
      store.setActivePinId(pin.id)

      store.updateActivePin('/c/prod/pods?ns=kube-system&filter=nginx', 'kube-system')

      const updated = store.pinnedViews.find(p => p.id === pin.id)!
      expect(updated.path).toBe('/c/prod/pods?ns=kube-system&filter=nginx')
      expect(updated.namespace).toBe('kube-system')
    })

    test('no-op when activePinId is null', () => {
      store.pin(createPinData())
      store.setActivePinId(null)

      const originalPath = store.pinnedViews[0].path
      store.updateActivePin('/c/prod/pods?ns=new', 'new')

      expect(store.pinnedViews[0].path).toBe(originalPath)
    })

    test('no-op when path and namespace are unchanged', () => {
      const pin = store.pin(createPinData({ path: '/c/prod/pods?ns=default' }))!
      store.setActivePinId(pin.id)

      const saveSpy = vi.spyOn(store, 'save')
      store.updateActivePin('/c/prod/pods?ns=default', 'default')

      expect(saveSpy).not.toHaveBeenCalled()
    })

    test('no-op when activePinId does not match any pin', () => {
      store.pin(createPinData())
      store.setActivePinId('phantom-id')

      const originalPath = store.pinnedViews[0].path
      store.updateActivePin('/c/prod/pods?ns=new', 'new')

      expect(store.pinnedViews[0].path).toBe(originalPath)
    })

    test('saves to localStorage after update', () => {
      const pin = store.pin(createPinData())!
      store.setActivePinId(pin.id)
      store.updateActivePin('/c/prod/pods?ns=staging', 'staging')

      const stored = localStorage.getItem('vorp:pinned-views')
      const parsed = JSON.parse(stored!)
      expect(parsed[0].namespace).toBe('staging')
    })
  })

  // =============================================================================
  // reorderPins()
  // =============================================================================

  describe('reorderPins()', () => {
    test('replaces pinnedViews with new order', () => {
      const pin1 = store.pin(createPinData({ label: 'Pods', path: '/c/prod/pods' }))!
      const pin2 = store.pin(createPinData({ label: 'Deployments', path: '/c/prod/deployments' }))!

      store.reorderPins([
        store.pinnedViews[1],
        store.pinnedViews[0],
      ])

      expect(store.pinnedViews[0].id).toBe(pin2.id)
      expect(store.pinnedViews[1].id).toBe(pin1.id)
    })

    test('saves to localStorage', () => {
      store.pin(createPinData({ label: 'A', path: '/c/prod/a' }))
      store.pin(createPinData({ label: 'B', path: '/c/prod/b' }))

      store.reorderPins([store.pinnedViews[1], store.pinnedViews[0]])

      const stored = localStorage.getItem('vorp:pinned-views')
      const parsed = JSON.parse(stored!)
      expect(parsed[0].label).toBe('B')
      expect(parsed[1].label).toBe('A')
    })
  })

  // =============================================================================
  // setActivePinId()
  // =============================================================================

  describe('setActivePinId()', () => {
    test('sets activePinId to given id', () => {
      const pin = store.pin(createPinData())!

      store.setActivePinId(pin.id)

      expect(store.activePinId).toBe(pin.id)
    })

    test('sets activePinId to null', () => {
      const pin = store.pin(createPinData())!
      store.setActivePinId(pin.id)

      store.setActivePinId(null)

      expect(store.activePinId).toBeNull()
    })
  })

  // =============================================================================
  // localStorage persistence
  // =============================================================================

  describe('localStorage persistence', () => {
    test('loads existing pins from localStorage on init', () => {
      const existingPins: PinnedView[] = [
        {
          id: 'test-id-1',
          type: 'list',
          path: '/c/prod/pods',
          cluster: 'prod',
          namespace: 'default',
          label: 'Pods',
          icon: 'Box',
          pinnedAt: 1000,
        },
      ]
      localStorage.setItem('vorp:pinned-views', JSON.stringify(existingPins))

      // Reload from localStorage explicitly (store already created in beforeEach)
      store.load()

      expect(store.pinnedViews).toHaveLength(1)
      expect(store.pinnedViews[0].id).toBe('test-id-1')
      expect(store.pinnedViews[0].label).toBe('Pods')
    })

    test('discards entries missing required fields on load', () => {
      const invalidPins = [
        { id: 'valid-id', path: '/c/prod/pods', cluster: 'prod', namespace: 'default', label: 'Pods', icon: 'Box', pinnedAt: 1000 },
        { path: '/c/prod/deployments', cluster: 'prod', namespace: 'default', label: 'Deployments', icon: 'Layers', pinnedAt: 1000 }, // missing id
        { id: 'missing-path', cluster: 'prod', namespace: 'default', label: 'Jobs', icon: 'Play', pinnedAt: 1000 },  // missing path
        { id: 'missing-namespace', path: '/c/prod/nodes', cluster: 'prod', label: 'Nodes', icon: 'Server', pinnedAt: 1000 }, // missing namespace
        null,
        'invalid-string',
        42,
      ]
      localStorage.setItem('vorp:pinned-views', JSON.stringify(invalidPins))

      // Reload from localStorage explicitly
      store.load()

      // Only the first entry is valid
      expect(store.pinnedViews).toHaveLength(1)
      expect(store.pinnedViews[0].id).toBe('valid-id')
    })

    test('handles malformed JSON in localStorage gracefully', () => {
      localStorage.setItem('vorp:pinned-views', 'not-valid-json{{{')

      // Should not throw
      expect(() => store.load()).not.toThrow()
      expect(store.pinnedViews).toHaveLength(0)
    })

    test('activePinId is NOT persisted (starts null after load)', () => {
      const existingPins: PinnedView[] = [
        { id: 'existing', type: 'list', path: '/c/prod/pods', cluster: 'prod', namespace: 'default', label: 'Pods', icon: 'Box', pinnedAt: 1000 },
      ]
      localStorage.setItem('vorp:pinned-views', JSON.stringify(existingPins))

      // Reload from localStorage explicitly
      store.load()

      // activePinId should be null even though pins were loaded
      expect(store.activePinId).toBeNull()
    })

    test('backfills pinnedAt=0 for entries missing the field', () => {
      const legacyPins = [
        { id: 'legacy', path: '/c/prod/pods', cluster: 'prod', namespace: 'default', label: 'Pods', icon: 'Box' },
        // no pinnedAt field
      ]
      localStorage.setItem('vorp:pinned-views', JSON.stringify(legacyPins))

      // Reload from localStorage explicitly
      store.load()

      expect(store.pinnedViews[0].pinnedAt).toBe(0)
    })

    test('handles non-array stored value gracefully', () => {
      localStorage.setItem('vorp:pinned-views', JSON.stringify({ id: 'single-obj' }))

      store.load()
      expect(store.pinnedViews).toHaveLength(0)
    })
  })

  // =============================================================================
  // isEmpty / isFull computed
  // =============================================================================

  describe('isEmpty / isFull computed', () => {
    test('isEmpty is true when no pins', () => {
      expect(store.isEmpty).toBe(true)
    })

    test('isEmpty is false when pins exist', () => {
      store.pin(createPinData())

      expect(store.isEmpty).toBe(false)
    })

    test('isFull is false when below MAX_PINS', () => {
      store.pin(createPinData())

      expect(store.isFull).toBe(false)
    })

    test('isFull is true when MAX_PINS reached', () => {
      for (let i = 0; i < 20; i++) {
        store.pin(createPinData({ path: `/c/prod/pods?ns=ns${i}` }))
      }

      expect(store.isFull).toBe(true)
    })
  })

  // =============================================================================
  // Multiple pins interaction
  // =============================================================================

  describe('multiple pins interaction', () => {
    test('pin() increments pinnedViews length correctly', () => {
      store.pin(createPinData({ path: '/c/prod/pods' }))
      store.pin(createPinData({ path: '/c/prod/deployments' }))
      store.pin(createPinData({ path: '/c/prod/services' }))

      expect(store.pinnedViews).toHaveLength(3)
    })

    test('each pin gets a unique id', () => {
      store.pin(createPinData({ path: '/c/prod/pods' }))
      store.pin(createPinData({ path: '/c/prod/deployments' }))

      const ids = store.pinnedViews.map(p => p.id)
      expect(new Set(ids).size).toBe(2)
    })

    test('unpin all pins one by one', () => {
      const pin1 = store.pin(createPinData({ path: '/c/prod/pods' }))!
      const pin2 = store.pin(createPinData({ path: '/c/prod/deployments' }))!

      store.unpin(pin1.id)
      expect(store.pinnedViews).toHaveLength(1)

      store.unpin(pin2.id)
      expect(store.pinnedViews).toHaveLength(0)
      expect(store.isEmpty).toBe(true)
    })
  })

  // =============================================================================
  // type field migration
  // =============================================================================

  describe('type field migration', () => {
    test('backfills type: "list" for legacy pins without type', () => {
      const legacyPin = {
        id: 'legacy-1',
        path: '/c/prod/pods?ns=default',
        cluster: 'prod',
        namespace: 'default',
        label: 'Pods',
        icon: 'Box',
        pinnedAt: 1234567890,
        // NO type field
      }
      localStorage.setItem('vorp:pinned-views', JSON.stringify([legacyPin]))

      store.load()
      expect(store.pinnedViews[0].type).toBe('list')
    })

    test('preserves explicit type on load', () => {
      const detailPin = {
        id: 'detail-1',
        type: 'detail',
        path: '/c/prod/pods/nginx-abc?ns=default',
        cluster: 'prod',
        namespace: 'default',
        label: 'Details',
        icon: 'Box',
        pinnedAt: 1234567890,
      }
      localStorage.setItem('vorp:pinned-views', JSON.stringify([detailPin]))

      store.load()
      expect(store.pinnedViews[0].type).toBe('detail')
    })

    test('pin() stores type in localStorage', () => {
      store.pin({
        type: 'topology',
        path: '/c/prod/pods/nginx/topology?ns=default',
        cluster: 'prod',
        namespace: 'default',
        label: 'Topology',
        icon: 'Box',
      })
      const stored = JSON.parse(localStorage.getItem('vorp:pinned-views')!)
      expect(stored[0].type).toBe('topology')
    })

    test('preserves explicit type "all-resources" on load', () => {
      // Icon: 'Folder' matches what usePinAction writes today
      // (getViewConfig('namespaces').icon === 'Folder' — the all-resources route
      // does NOT have its own viewConfig entry, so the namespace-list icon is reused).
      const allResourcesPin = {
        id: 'all-resources-1',
        type: 'all-resources',
        path: '/c/prod/namespaces/default/all-resources',
        cluster: 'prod',
        namespace: 'default',
        label: 'All Resources',
        icon: 'Folder',
        pinnedAt: 1234567890,
      }
      localStorage.setItem('vorp:pinned-views', JSON.stringify([allResourcesPin]))

      store.load()
      expect(store.pinnedViews[0].type).toBe('all-resources')
    })

    test('pin() stores type "all-resources" in localStorage', () => {
      store.pin({
        type: 'all-resources',
        path: '/c/prod/namespaces/default/all-resources',
        cluster: 'prod',
        namespace: 'default',
        label: 'All Resources',
        icon: 'Folder',
      })
      const stored = JSON.parse(localStorage.getItem('vorp:pinned-views')!)
      expect(stored[0].type).toBe('all-resources')
      expect(stored[0].label).toBe('All Resources')
    })

    test('legacy pins without type still backfill to "list" (regression guard)', () => {
      // Sanity: ensure widening the union did not change the backfill default.
      // Intentionally duplicates the first test in this block by design — the
      // assertion is the contract we lock in after PinnedViewType widening.
      const legacyPin = {
        id: 'legacy-pre-typed',
        path: '/c/prod/pods?ns=default',
        cluster: 'prod',
        namespace: 'default',
        label: 'Pods',
        icon: 'Box',
        pinnedAt: 0,
      }
      localStorage.setItem('vorp:pinned-views', JSON.stringify([legacyPin]))

      store.load()
      expect(store.pinnedViews[0].type).toBe('list')
    })
  })

  // ───────────────────────────────────────────────────────────────────────
  // No licence tiers: every pin type, one cap for everyone.
  // ───────────────────────────────────────────────────────────────────────

  describe('pinning without licence tiers', () => {
    test('all-resources pins like any other type', () => {
      const pins = (['list', 'detail', 'topology', 'all-resources'] as const).map((type) =>
        store.pin(createPinData({ type, path: `/c/prod/${type}` })),
      )
      expect(pins.every((p) => p !== null)).toBe(true)
      expect(store.pinnedViews.map((p) => p.type)).toEqual(['list', 'detail', 'topology', 'all-resources'])
    })

    test('the cap is MAX_PINS for everyone', () => {
      for (let i = 0; i < store.maxPins; i++) store.pin(createPinData({ path: `/c/prod/p${i}` }))
      expect(store.isFull).toBe(true)
      expect(store.canPin()).toBe(false)
      expect(store.pin(createPinData({ path: '/c/prod/one-more' }))).toBeNull()
    })
  })
})
