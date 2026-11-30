import { describe, test, expect, beforeEach } from 'vitest'
import { computed } from 'vue'
import { storeToRefs } from 'pinia'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import type { ResourceRef } from '@/stores/bottomPanelStore'
import { parseResourceKey } from '@/stores/discoveryStore'

/**
 * LogsPanel unit tests - keyboard layer reactivity fix
 *
 * Tests verify that:
 * 1. Routed view mode (compact=false): keyboard layer always enabled
 * 2. Panel mode (compact=true) with tabId: keyboard layer computed from store
 * 3. Keyboard layer becomes inactive when tab changes
 * 4. Backward compatibility: panel mode without tabId uses isActive prop
 */

describe('LogsPanel keyboard layer reactivity', () => {
  let store: ReturnType<typeof useBottomPanelStore>
  let activeTabId: { value: string | null }

  beforeEach(() => {
    store = useBottomPanelStore()
    const refs = storeToRefs(store)
    activeTabId = refs.activeTabId as { value: string | null }
  })

  /**
   * Helper: typed addTab wrapper. Wave C made addTab return `string | null`
   * (null = gated). With panel-view: 'full' seeded, the return is always
   * a string — assert non-null for ergonomic test code.
   */
  function addTab(tab: Parameters<typeof store.addTab>[0]): string {
    const id = store.addTab(tab)
    if (id === null) throw new Error('addTab returned null in test (gate seed missing?)')
    return id
  }

  /**
   * Helper: Create a resource reference for testing
   */
  function createResource(name: string = 'test-pod'): ResourceRef {
    return {
      clusterId: 'cluster-1',
      namespace: 'default',
      name,
      kind: 'pods',
    }
  }

  /**
   * Helper: Simulate LogsPanel's effectiveIsActive computed property
   */
  function createEffectiveIsActive(props: {
    tabId?: string
    isActive?: boolean
  }) {
    return computed(() => {
      if (props.tabId) {
        return props.tabId === activeTabId.value
      }
      return props.isActive ?? true
    })
  }

  /**
   * Helper: Simulate LogsPanel's layerEnabled computed property
   */
  function createLayerEnabled(props: {
    compact?: boolean
    tabId?: string
    isActive?: boolean
  }) {
    const effectiveIsActive = createEffectiveIsActive({
      tabId: props.tabId,
      isActive: props.isActive,
    })

    return computed(() => {
      if (!props.compact) return true
      return effectiveIsActive.value
    })
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Test Group 1: Routed View Mode (compact=false)
  // ═══════════════════════════════════════════════════════════════════════════

  describe('routed view mode (compact=false)', () => {
    test('should always enable keyboard layer when compact=false', () => {
      const layerEnabled = createLayerEnabled({ compact: false })

      expect(layerEnabled.value).toBe(true)
    })

    test('should ignore isActive prop when compact=false', () => {
      const layerEnabled = createLayerEnabled({
        compact: false,
        isActive: false,
      })

      expect(layerEnabled.value).toBe(true)
    })

    test('should ignore tabId when compact=false', () => {
      // Create a tab and make it active
      addTab({
        type: 'logs',
        label: 'Logs: test',
        icon: 'ScrollText',
        resourceRef: createResource(),
      })

      // Create another tab but don't make it active
      addTab({
        type: 'logs',
        label: 'Logs: other',
        icon: 'ScrollText',
        resourceRef: createResource('other-pod'),
      })

      // activeTabId should have some value
      expect(activeTabId.value).toBeTruthy()

      // Even with different tabId, routed view should have layer enabled
      const layerEnabled = createLayerEnabled({
        compact: false,
        tabId: 'some-other-tab-id',
      })

      expect(layerEnabled.value).toBe(true)
    })
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Test Group 2: Panel Mode with tabId - Active Tab
  // ═══════════════════════════════════════════════════════════════════════════

  describe('panel mode with tabId - active tab', () => {
    test('should enable layer when tabId matches activeTabId', () => {
      const tab1 = addTab({
        type: 'logs',
        label: 'Logs: pod-1',
        icon: 'ScrollText',
        resourceRef: createResource('pod-1'),
      })

      const effectiveIsActive = createEffectiveIsActive({
        tabId: tab1,
      })

      expect(activeTabId.value).toBe(tab1)
      expect(effectiveIsActive.value).toBe(true)
    })

    test('should have layerEnabled=true when active tab is in panel mode', () => {
      const tab1 = addTab({
        type: 'logs',
        label: 'Logs: pod-1',
        icon: 'ScrollText',
        resourceRef: createResource('pod-1'),
      })

      const layerEnabled = createLayerEnabled({
        compact: true,
        tabId: tab1,
      })

      expect(activeTabId.value).toBe(tab1)
      expect(layerEnabled.value).toBe(true)
    })

    test('should reflect store changes reactively when tab becomes active', () => {
      const tab1 = addTab({
        type: 'logs',
        label: 'Logs: pod-1',
        icon: 'ScrollText',
        resourceRef: createResource('pod-1'),
      })

      const tab2 = addTab({
        type: 'logs',
        label: 'Logs: pod-2',
        icon: 'ScrollText',
        resourceRef: createResource('pod-2'),
      })

      // tab2 is currently active (last added), switch to tab1
      store.setActiveTab(tab1)
      expect(activeTabId.value).toBe(tab1)

      const effectiveIsActive = createEffectiveIsActive({
        tabId: tab1,
      })

      // Initially tab1 is active
      expect(effectiveIsActive.value).toBe(true)

      // Switch to tab2
      store.setActiveTab(tab2)
      expect(activeTabId.value).toBe(tab2)

      // After switching, tab1 should be inactive
      expect(effectiveIsActive.value).toBe(false)
    })
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Test Group 3: Panel Mode with tabId - Inactive Tab
  // ═══════════════════════════════════════════════════════════════════════════

  describe('panel mode with tabId - inactive tab', () => {
    test('should disable layer when tabId does not match activeTabId', () => {
      const tab1 = addTab({
        type: 'logs',
        label: 'Logs: pod-1',
        icon: 'ScrollText',
        resourceRef: createResource('pod-1'),
      })

      const tab2 = addTab({
        type: 'logs',
        label: 'Logs: pod-2',
        icon: 'ScrollText',
        resourceRef: createResource('pod-2'),
      })

      // tab1 is initially active (first tab added)
      // tab2 is made active (last tab added)
      expect(activeTabId.value).toBe(tab2)

      // Create layer for tab1 (which is not active)
      const effectiveIsActive = createEffectiveIsActive({
        tabId: tab1,
      })

      expect(effectiveIsActive.value).toBe(false)
    })

    test('should have layerEnabled=false for inactive tabs in panel mode', () => {
      const tab1 = addTab({
        type: 'logs',
        label: 'Logs: pod-1',
        icon: 'ScrollText',
        resourceRef: createResource('pod-1'),
      })

      const tab2 = addTab({
        type: 'logs',
        label: 'Logs: pod-2',
        icon: 'ScrollText',
        resourceRef: createResource('pod-2'),
      })

      // tab2 is now active (last tab added)
      expect(activeTabId.value).toBe(tab2)

      const layerEnabled = createLayerEnabled({
        compact: true,
        tabId: tab1,
      })

      expect(layerEnabled.value).toBe(false)
    })

    test('should activate keyboard layer when switching to inactive tab', () => {
      const tab1 = addTab({
        type: 'logs',
        label: 'Logs: pod-1',
        icon: 'ScrollText',
        resourceRef: createResource('pod-1'),
      })

      const tab2 = addTab({
        type: 'logs',
        label: 'Logs: pod-2',
        icon: 'ScrollText',
        resourceRef: createResource('pod-2'),
      })

      // tab2 is currently active, switch to tab1
      store.setActiveTab(tab1)
      expect(activeTabId.value).toBe(tab1)

      const layerEnabled = createLayerEnabled({
        compact: true,
        tabId: tab2,
      })

      // tab2 is now inactive
      expect(layerEnabled.value).toBe(false)

      // Switch to tab2
      store.setActiveTab(tab2)

      // After switching, tab2 should be active
      expect(layerEnabled.value).toBe(true)
    })

    test('should deactivate keyboard layer when switching away from tab', () => {
      const tab1 = addTab({
        type: 'logs',
        label: 'Logs: pod-1',
        icon: 'ScrollText',
        resourceRef: createResource('pod-1'),
      })

      const tab2 = addTab({
        type: 'logs',
        label: 'Logs: pod-2',
        icon: 'ScrollText',
        resourceRef: createResource('pod-2'),
      })

      // tab2 is currently active, switch to tab1
      store.setActiveTab(tab1)
      expect(activeTabId.value).toBe(tab1)

      const layerEnabled = createLayerEnabled({
        compact: true,
        tabId: tab1,
      })

      // tab1 is now active
      expect(layerEnabled.value).toBe(true)

      // Switch away to tab2
      store.setActiveTab(tab2)
      expect(activeTabId.value).toBe(tab2)

      // After switching, tab1 should be inactive
      expect(layerEnabled.value).toBe(false)
    })
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Test Group 4: Panel Mode without tabId (Fallback)
  // ═══════════════════════════════════════════════════════════════════════════

  describe('panel mode without tabId - backward compatibility', () => {
    test('should use isActive prop when tabId is not provided', () => {
      const effectiveIsActive = createEffectiveIsActive({
        tabId: undefined,
        isActive: true,
      })

      expect(effectiveIsActive.value).toBe(true)
    })

    test('should respect isActive=false when tabId is not provided', () => {
      const effectiveIsActive = createEffectiveIsActive({
        tabId: undefined,
        isActive: false,
      })

      expect(effectiveIsActive.value).toBe(false)
    })

    test('should use default isActive=true when neither tabId nor isActive provided', () => {
      const effectiveIsActive = createEffectiveIsActive({})

      expect(effectiveIsActive.value).toBe(true)
    })

    test('should ignore store changes when tabId not provided (prop-based)', () => {
      addTab({
        type: 'logs',
        label: 'Logs: pod-1',
        icon: 'ScrollText',
        resourceRef: createResource('pod-1'),
      })

      // Create a computed without using tabId
      const effectiveIsActive = createEffectiveIsActive({
        tabId: undefined,
        isActive: true,
      })

      expect(effectiveIsActive.value).toBe(true)

      // Switch to different tab in store
      addTab({
        type: 'logs',
        label: 'Logs: pod-2',
        icon: 'ScrollText',
        resourceRef: createResource('pod-2'),
      })

      // Without tabId, prop should still be true (not reactive to store)
      expect(effectiveIsActive.value).toBe(true)
    })

    test('should enable layer in panel mode when isActive=true and no tabId', () => {
      const layerEnabled = createLayerEnabled({
        compact: true,
        tabId: undefined,
        isActive: true,
      })

      expect(layerEnabled.value).toBe(true)
    })

    test('should disable layer in panel mode when isActive=false and no tabId', () => {
      const layerEnabled = createLayerEnabled({
        compact: true,
        tabId: undefined,
        isActive: false,
      })

      expect(layerEnabled.value).toBe(false)
    })
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Test Group 5: Edge Cases
  // ═══════════════════════════════════════════════════════════════════════════

  describe('edge cases', () => {
    test('should handle rapid tab switches', () => {
      const tabs = Array.from({ length: 5 }, (_, i) =>
        addTab({
          type: 'logs',
          label: `Logs: pod-${i}`,
          icon: 'ScrollText',
          resourceRef: createResource(`pod-${i}`),
        })
      )

      // Last tab (tabs[4]) is initially active
      expect(activeTabId.value).toBe(tabs[4])

      const layerEnabled = createLayerEnabled({
        compact: true,
        tabId: tabs[0],
      })

      expect(layerEnabled.value).toBe(false)

      // Switch to tabs[0]
      store.setActiveTab(tabs[0])
      expect(layerEnabled.value).toBe(true)

      // Rapid switches away and back
      store.setActiveTab(tabs[1])
      expect(layerEnabled.value).toBe(false)

      store.setActiveTab(tabs[2])
      expect(layerEnabled.value).toBe(false)

      store.setActiveTab(tabs[0])
      expect(layerEnabled.value).toBe(true)
    })

    test('should handle tab removal preserving other tab state', () => {
      const tab1 = addTab({
        type: 'logs',
        label: 'Logs: pod-1',
        icon: 'ScrollText',
        resourceRef: createResource('pod-1'),
      })

      const tab2 = addTab({
        type: 'logs',
        label: 'Logs: pod-2',
        icon: 'ScrollText',
        resourceRef: createResource('pod-2'),
      })

      const tab3 = addTab({
        type: 'logs',
        label: 'Logs: pod-3',
        icon: 'ScrollText',
        resourceRef: createResource('pod-3'),
      })

      const layerEnabledTab1 = createLayerEnabled({
        compact: true,
        tabId: tab1,
      })

      const layerEnabledTab3 = createLayerEnabled({
        compact: true,
        tabId: tab3,
      })

      expect(activeTabId.value).toBe(tab3)
      expect(layerEnabledTab1.value).toBe(false)
      expect(layerEnabledTab3.value).toBe(true)

      // Remove middle tab
      store.removeTab(tab2)

      // State should be preserved
      expect(layerEnabledTab1.value).toBe(false)
      expect(layerEnabledTab3.value).toBe(true)
    })

    test('should handle empty activeTabId (null)', () => {
      // Direct test: when activeTabId is null, comparison should always be false
      // Manually set activeTabId to null for this test edge case
      const refs = storeToRefs(store)
      refs.activeTabId.value = null

      expect(activeTabId.value).toBeNull()

      // When activeTabId is null, any tabId check should be false
      const effectiveIsActive = createEffectiveIsActive({
        tabId: 'some-tab',
        isActive: true,
      })

      // Even though isActive is true, tabId doesn't match null
      expect(effectiveIsActive.value).toBe(false)
    })

    test('should handle mismatched tabId types', () => {
      const tab1 = addTab({
        type: 'logs',
        label: 'Logs: pod-1',
        icon: 'ScrollText',
        resourceRef: createResource('pod-1'),
      })

      const effectiveIsActive = createEffectiveIsActive({
        tabId: 'wrong-tab-id',
        isActive: true,
      })

      expect(activeTabId.value).toBe(tab1)
      expect(effectiveIsActive.value).toBe(false)
    })
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Test Group 6: Integration Scenarios
  // ═══════════════════════════════════════════════════════════════════════════

  describe('integration scenarios', () => {
    test('should support multiple LogsPanels with different activeStatus', () => {
      const tab1 = addTab({
        type: 'logs',
        label: 'Logs: pod-1',
        icon: 'ScrollText',
        resourceRef: createResource('pod-1'),
      })

      const tab2 = addTab({
        type: 'logs',
        label: 'Logs: pod-2',
        icon: 'ScrollText',
        resourceRef: createResource('pod-2'),
      })

      // tab2 is now active (last added), switch to tab1
      store.setActiveTab(tab1)
      expect(activeTabId.value).toBe(tab1)

      const layerPod1 = createLayerEnabled({
        compact: true,
        tabId: tab1,
      })

      const layerPod2 = createLayerEnabled({
        compact: true,
        tabId: tab2,
      })

      expect(layerPod1.value).toBe(true)
      expect(layerPod2.value).toBe(false)

      // Only one layer should be active at a time
      expect(layerPod1.value && layerPod2.value).toBe(false)
    })

    test('should ensure exactly one layer is active across multiple tabs', () => {
      const tabs = Array.from({ length: 5 }, (_, i) =>
        addTab({
          type: 'logs',
          label: `Logs: pod-${i}`,
          icon: 'ScrollText',
          resourceRef: createResource(`pod-${i}`),
        })
      )

      const layers = tabs.map(tabId =>
        createLayerEnabled({
          compact: true,
          tabId,
        })
      )

      // Count active layers
      let activeCount = layers.filter(l => l.value).length
      expect(activeCount).toBe(1)

      // Switch to another tab
      store.setActiveTab(tabs[2])

      activeCount = layers.filter(l => l.value).length
      expect(activeCount).toBe(1)
    })

    test('should handle switching between routed and panel modes', () => {
      const layerRoutedMode = createLayerEnabled({
        compact: false,
      })

      const layerPanelModeActive = createLayerEnabled({
        compact: true,
        tabId: undefined,
        isActive: true,
      })

      const layerPanelModeInactive = createLayerEnabled({
        compact: true,
        tabId: undefined,
        isActive: false,
      })

      // Routed mode always active
      expect(layerRoutedMode.value).toBe(true)

      // Panel mode depends on isActive prop (when tabId not used)
      expect(layerPanelModeActive.value).toBe(true)
      expect(layerPanelModeInactive.value).toBe(false)
    })
  })
})

/**
 * Controller detection with qualified discovery keys.
 *
 * Verifies that parseResourceKey extracts the simple resource name
 * from qualified keys (e.g. "apps.deployments" -> "deployments"),
 * and that CONTROLLER_KINDS / CONTROLLER_TYPE_MAP produce correct
 * results for both simple and qualified formats.
 *
 * Note: parseResourceKey itself is tested in discoveryStore.test.ts.
 * These tests focus on the LogsPanel integration logic.
 */
describe('LogsPanel controller detection with qualified keys', () => {
  // Mirrors constants from LogsPanel.vue
  const CONTROLLER_KINDS = ['deployments', 'statefulsets', 'daemonsets', 'replicasets', 'jobs']

  const CONTROLLER_TYPE_MAP: Record<string, string> = {
    deployments: 'Deployment',
    statefulsets: 'StatefulSet',
    daemonsets: 'DaemonSet',
    replicasets: 'ReplicaSet',
    jobs: 'Job',
  }

  test.each([
    ['apps.deployments', true, 'Deployment'],
    ['apps.statefulsets', true, 'StatefulSet'],
    ['apps.daemonsets', true, 'DaemonSet'],
    ['apps.replicasets', true, 'ReplicaSet'],
    ['batch.jobs', true, 'Job'],
    ['deployments', true, 'Deployment'],
    ['statefulsets', true, 'StatefulSet'],
    ['pods', false, undefined],
    ['services', false, undefined],
    ['', false, undefined],
  ])('kind=%s => isController=%s, controllerType=%s', (kind, expectedIsController, expectedType) => {
    const resourceName = parseResourceKey(kind).name
    const isController = CONTROLLER_KINDS.includes(resourceName)
    expect(isController).toBe(expectedIsController)
    if (expectedIsController) {
      expect(CONTROLLER_TYPE_MAP[resourceName]).toBe(expectedType)
    }
  })
})

/**
 * Request-flag policy for startSubscription.
 *
 * Mirrors LogsPanel.vue's startSubscription request-build logic (the file's
 * established logic-mirroring convention — see "controller detection" block
 * above). includeTerminated:true for ALL controller kinds (the
 * jobs-only TERMINATED_KINDS gate is retired) and includePrevious:true on both
 * the controller and pod request builds. Legacy `previous` is never co-set.
 */
describe('LogsPanel request flags', () => {
  const CONTROLLER_KINDS = ['deployments', 'statefulsets', 'daemonsets', 'replicasets', 'jobs']

  // Mirror of LogsPanel.vue startSubscription request build.
  function buildRequest(kind: string): { isController: boolean; includeTerminated?: boolean; includePrevious: boolean; previous?: boolean } {
    const resourceName = parseResourceKey(kind).name
    const isController = CONTROLLER_KINDS.includes(resourceName)
    return isController
      ? { isController, includeTerminated: true, includePrevious: true }
      : { isController, includePrevious: true }
  }

  test('controller request includes includePrevious AND includeTerminated for Deployment', () => {
    const req = buildRequest('apps.deployments')
    expect(req.isController).toBe(true)
    expect(req.includePrevious).toBe(true)
    expect(req.includeTerminated).toBe(true)
  })

  test.each(['statefulsets', 'daemonsets', 'replicasets'])(
    'controller request sets includeTerminated for %s (not jobs-only)',
    (kind) => {
      expect(buildRequest(kind).includeTerminated).toBe(true)
    },
  )

  test('pod request includes includePrevious:true', () => {
    const req = buildRequest('pods')
    expect(req.isController).toBe(false)
    expect(req.includePrevious).toBe(true)
  })

  test('neither request sets legacy previous:true', () => {
    expect(buildRequest('apps.deployments').previous).toBeFalsy()
    expect(buildRequest('pods').previous).toBeFalsy()
  })
})
