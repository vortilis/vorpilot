/**
 * Tests for usePinAction composable
 *
 * Covers: pinType inference, isPinnable guard, isCurrentViewPinned,
 * togglePin (pin + unpin), buildPinLabel per type, isPinDisabled,
 * pinTooltip text.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { usePinAction } from '../usePinAction'

// --- Mock route ---
const mockRoute = {
  name: 'resource-list' as string | undefined,
  params: {} as Record<string, string>,
  query: {} as Record<string, string>,
  meta: {} as Record<string, unknown>,
  fullPath: '/c/prod/pods?ns=default',
}

vi.mock('vue-router', () => ({
  useRoute: () => mockRoute,
}))

// --- Mock pinnedViewsStore ---
const mockActivePinId = ref<string | null>(null)
const mockIsFull = ref(false)
const mockCanPin = vi.fn().mockReturnValue(true)
const mockPin = vi.fn()
const mockUnpin = vi.fn()

vi.mock('@/stores/pinnedViewsStore', () => ({
  usePinnedViewsStore: () => ({
    activePinId: mockActivePinId,
    isFull: mockIsFull,                  // kept for back-compat tests
    canPin: mockCanPin,
    maxPins: 20,
    pin: mockPin,
    unpin: mockUnpin,
  }),
}))

// --- Mock useNotificationStore (cap toast) ---
vi.mock('@/stores/notificationStore', () => ({
  useNotificationStore: () => ({
    addNotification: vi.fn(),
  }),
}))

// --- Mock contextStore ---
vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({
    namespace: 'default',
  }),
}))

// --- Mock filterStore ---
vi.mock('@/stores/filterStore', () => ({
  useFilterStore: () => ({
    text: '',
  }),
}))

// --- Mock getViewConfig ---
vi.mock('@/config/resourceViewConfig', () => ({
  getViewConfig: (resourceType: string) => ({
    label: resourceType === 'pods' ? 'Pods' : resourceType === 'apps.deployments' ? 'Deployments' : 'Unknown',
    icon: 'Box',
  }),
}))

// --- Mock parseViewFilters ---
vi.mock('@/lib/parseViewFilters', () => ({
  buildEffectivePath: (fullPath: string, _filterText: string) => fullPath,
  stripDrilldownParam: (path: string) => path,
}))

// --- Mock pinia storeToRefs ---
vi.mock('pinia', () => ({
  storeToRefs: (store: Record<string, unknown>) => store,
}))

describe('usePinAction', () => {
  beforeEach(() => {
    mockRoute.name = 'resource-list'
    mockRoute.params = { cluster: 'prod', resourceType: 'pods' }
    mockRoute.query = { ns: 'default' }
    mockRoute.meta = {}
    mockRoute.fullPath = '/c/prod/pods?ns=default'
    mockActivePinId.value = null
    mockIsFull.value = false
    mockCanPin.mockReturnValue(true)
    mockPin.mockClear()
    mockUnpin.mockClear()
  })

  // ===========================================================================
  // pinType
  // ===========================================================================

  describe('pinType', () => {
    test('returns "list" for resource list route', () => {
      const { pinType } = usePinAction()
      expect(pinType.value).toBe('list')
    })

    test('returns "detail" for resource-detail route (meta.isDetail=true)', () => {
      mockRoute.name = 'resource-detail'
      mockRoute.meta = { isDetail: true }
      mockRoute.params = { cluster: 'prod', resourceType: 'pods', name: 'nginx-abc' }

      const { pinType } = usePinAction()
      expect(pinType.value).toBe('detail')
    })

    test('returns "topology" for resource-topology route (despite meta.isDetail=true)', () => {
      mockRoute.name = 'resource-topology'
      mockRoute.meta = { isDetail: true }
      mockRoute.params = { cluster: 'prod', resourceType: 'pods', name: 'nginx-abc' }

      const { pinType } = usePinAction()
      expect(pinType.value).toBe('topology')
    })

    test('returns "all-resources" for resource-all-resources route (despite meta.isDetail=true)', () => {
      mockRoute.name = 'resource-all-resources'
      mockRoute.meta = { isDetail: true }
      mockRoute.params = { cluster: 'prod', resourceType: 'namespaces', name: 'default' }

      const { pinType } = usePinAction()
      expect(pinType.value).toBe('all-resources')
    })
  })

  // ===========================================================================
  // isPinnable
  // ===========================================================================

  describe('isPinnable', () => {
    test('returns false when no resourceType param', () => {
      mockRoute.params = { cluster: 'prod' }

      const { isPinnable } = usePinAction()
      expect(isPinnable.value).toBe(false)
    })

    test('returns true for list view with resourceType', () => {
      const { isPinnable } = usePinAction()
      expect(isPinnable.value).toBe(true)
    })

    test('returns true for detail view with resourceType + name', () => {
      mockRoute.name = 'resource-detail'
      mockRoute.meta = { isDetail: true }
      mockRoute.params = { cluster: 'prod', resourceType: 'pods', name: 'nginx-abc' }

      const { isPinnable } = usePinAction()
      expect(isPinnable.value).toBe(true)
    })

    test('returns false for detail view without name', () => {
      mockRoute.name = 'resource-detail'
      mockRoute.meta = { isDetail: true }
      mockRoute.params = { cluster: 'prod', resourceType: 'pods' }

      const { isPinnable } = usePinAction()
      expect(isPinnable.value).toBe(false)
    })

    test('returns true for topology view with resourceType + name', () => {
      mockRoute.name = 'resource-topology'
      mockRoute.meta = { isDetail: true }
      mockRoute.params = { cluster: 'prod', resourceType: 'pods', name: 'nginx-abc' }

      const { isPinnable } = usePinAction()
      expect(isPinnable.value).toBe(true)
    })

    test('returns false for non-resource routes (settings)', () => {
      mockRoute.name = 'settings'
      mockRoute.params = {}

      const { isPinnable } = usePinAction()
      expect(isPinnable.value).toBe(false)
    })

    test('returns true for all-resources view with resourceType + name', () => {
      mockRoute.name = 'resource-all-resources'
      mockRoute.meta = { isDetail: true }
      mockRoute.params = { cluster: 'prod', resourceType: 'namespaces', name: 'default' }

      const { isPinnable } = usePinAction()
      expect(isPinnable.value).toBe(true)
    })
  })

  // ===========================================================================
  // togglePin
  // ===========================================================================

  describe('togglePin', () => {
    test('creates pin with type "list" on list view', () => {
      const { togglePin } = usePinAction()
      togglePin()

      expect(mockPin).toHaveBeenCalledWith(expect.objectContaining({
        type: 'list',
        label: 'Pods',
      }))
    })

    test('creates pin with type "detail" on detail view', () => {
      mockRoute.name = 'resource-detail'
      mockRoute.meta = { isDetail: true }
      mockRoute.params = { cluster: 'prod', resourceType: 'pods', name: 'nginx-abc' }
      mockRoute.fullPath = '/c/prod/pods/nginx-abc?ns=default'

      const { togglePin } = usePinAction()
      togglePin()

      expect(mockPin).toHaveBeenCalledWith(expect.objectContaining({
        type: 'detail',
        label: 'Details',
      }))
    })

    test('creates pin with type "topology" on topology view', () => {
      mockRoute.name = 'resource-topology'
      mockRoute.meta = { isDetail: true }
      mockRoute.params = { cluster: 'prod', resourceType: 'pods', name: 'nginx-abc' }
      mockRoute.fullPath = '/c/prod/pods/nginx-abc/topology?ns=default'

      const { togglePin } = usePinAction()
      togglePin()

      expect(mockPin).toHaveBeenCalledWith(expect.objectContaining({
        type: 'topology',
        label: 'Topology',
      }))
    })

    test('unpins when activePinId is set', () => {
      mockActivePinId.value = 'pin-123'

      const { togglePin } = usePinAction()
      togglePin()

      expect(mockUnpin).toHaveBeenCalledWith('pin-123')
      expect(mockPin).not.toHaveBeenCalled()
    })

    test('pin label is viewConfig.label for list type', () => {
      mockRoute.params = { cluster: 'prod', resourceType: 'apps.deployments' }

      const { togglePin } = usePinAction()
      togglePin()

      expect(mockPin).toHaveBeenCalledWith(expect.objectContaining({
        label: 'Deployments',
      }))
    })

    test('no-op when cluster is missing', () => {
      mockRoute.params = { resourceType: 'pods' }

      const { togglePin } = usePinAction()
      togglePin()

      expect(mockPin).not.toHaveBeenCalled()
    })

    test('no-op when resourceType is missing', () => {
      mockRoute.params = { cluster: 'prod' }

      const { togglePin } = usePinAction()
      togglePin()

      expect(mockPin).not.toHaveBeenCalled()
    })

    test('creates pin with type "all-resources" on all-resources view', () => {
      mockRoute.name = 'resource-all-resources'
      mockRoute.meta = { isDetail: true }
      mockRoute.params = { cluster: 'prod', resourceType: 'namespaces', name: 'default' }
      mockRoute.fullPath = '/c/prod/namespaces/default/all-resources'

      const { togglePin } = usePinAction()
      togglePin()

      expect(mockPin).toHaveBeenCalledWith(expect.objectContaining({
        type: 'all-resources',
        label: 'All Resources',
      }))
    })

    test('pin captures full path for all-resources route', () => {
      // Distinct from the "type + label" test above: asserts the persisted
      // path matches the full route URL (so PinnedViewsBar can navigate back).
      mockRoute.name = 'resource-all-resources'
      mockRoute.meta = { isDetail: true }
      mockRoute.params = { cluster: 'prod', resourceType: 'namespaces', name: 'default' }
      mockRoute.fullPath = '/c/prod/namespaces/default/all-resources'

      const { togglePin } = usePinAction()
      togglePin()

      expect(mockPin).toHaveBeenCalledWith(expect.objectContaining({
        path: '/c/prod/namespaces/default/all-resources',
        cluster: 'prod',
      }))
    })
  })

  // ===========================================================================
  // isPinDisabled
  // ===========================================================================

  describe('isPinDisabled', () => {
    test('returns true when canPin returns false and not pinned', () => {
      // isPinDisabled reads pinnedStore.canPin().
      mockCanPin.mockReturnValue(false)
      mockActivePinId.value = null

      const { isPinDisabled } = usePinAction()
      expect(isPinDisabled.value).toBe(true)
    })

    test('returns false when canPin=false but view is pinned (unpin always allowed)', () => {
      mockCanPin.mockReturnValue(false)
      mockActivePinId.value = 'pin-123'

      const { isPinDisabled } = usePinAction()
      expect(isPinDisabled.value).toBe(false)
    })

    test('returns false when canPin=true', () => {
      mockCanPin.mockReturnValue(true)

      const { isPinDisabled } = usePinAction()
      expect(isPinDisabled.value).toBe(false)
    })
  })

  // ===========================================================================
  // pinTooltip
  // ===========================================================================

  describe('pinTooltip', () => {
    test('shows "Maximum pins reached" at the cap (one cap for everyone)', () => {
      mockCanPin.mockReturnValue(false)

      const { pinTooltip } = usePinAction()
      expect(pinTooltip.value).toBe('Maximum pins reached (20)')
    })

    test('all-resources pins like any other view (no tier gate)', () => {
      mockRoute.name = 'resource-all-resources'
      mockRoute.meta = { isDetail: true }
      mockRoute.params = { cluster: 'prod', resourceType: 'namespaces', name: 'default' }

      const { pinTooltip, isPinDisabled } = usePinAction()
      expect(isPinDisabled.value).toBe(false)
      expect(pinTooltip.value).toBe('Pin this view')
    })

    test('shows "Unpin view" when currently pinned', () => {
      mockActivePinId.value = 'pin-123'

      const { pinTooltip } = usePinAction()
      expect(pinTooltip.value).toBe('Unpin view')
    })

    test('shows "Pin this view" by default', () => {
      const { pinTooltip } = usePinAction()
      expect(pinTooltip.value).toBe('Pin this view')
    })
  })
})
