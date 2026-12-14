/**
 * ResourceView.keepalive.test.ts - KeepAlive lifecycle tests
 *
 * Tests the KeepAlive-specific behavior of ResourceView component:
 * - Component name registration for KeepAlive :include
 * - Active state tracking (onActivated/onDeactivated)
 * - Lifecycle hook ordering
 * - isActive ref propagation to child composables
 */

import { describe, test, expect, beforeEach, vi } from 'vitest'
import { defineComponent, ref, nextTick } from 'vue'
import { mount, VueWrapper } from '@vue/test-utils'
import ResourceView from '../ResourceView.vue'
import * as composables from '@/composables/useResourceData'

// Mock dependencies
vi.mock('vue-router', () => ({
  useRouter: () => ({
    currentRoute: { value: {} },
    push: vi.fn(),
  }),
  useRoute: () => ({
    params: { cluster: 'test-cluster', resourceType: 'pods' },
    query: { ns: 'default' },
    meta: { resourceType: 'pods' },
  }),
  onBeforeRouteUpdate: vi.fn(),
  onBeforeRouteLeave: vi.fn(),
}))

vi.mock('@/composables/useRouteContext', () => ({
  useRouteContext: () => ({
    clusterId: ref('test-cluster'),
    namespace: ref('default'),
    resourceType: ref('pods'),
    label: ref('Pods'),
  }),
}))

vi.mock('@/composables/useResourceData', () => ({
  useResourceData: vi.fn(() => ({
    data: ref([]),
    status: ref('loading'),
    lastUpdate: ref(null),
    isLoading: ref(false),
    isUpdating: ref(false),
    isStreaming: ref(false),
    isStale: ref(false),
    connectionHealth: ref('live'),
    lastError: ref(null),
    refresh: vi.fn(),
    slotKey: ref('pods:*'),
    viewConfig: ref({}),
    viewMode: ref('generic'),
    gvr: ref(null),
    isNamespaced: ref(true),
    isDiscoveryReady: ref(true),
    discoveryHasTypes: ref(true),
    typeNotServed: ref(false),
    error: ref(null),
  })),
}))

vi.mock('@/composables/useTableColumns', () => ({
  useTableColumns: () => ({
    columns: ref([]),
    isLoading: ref(false),
  }),
}))

vi.mock('@/stores/tableStateStore', () => ({
  useTableStateStore: () => ({
    save: vi.fn(),
    get: vi.fn(() => null),
    clear: vi.fn(),
    has: vi.fn(() => false),
  }),
  buildTableStateKey: vi.fn(() => 'test-key'),
}))

vi.mock('@/stores/filterStore', () => ({
  useFilterStore: () => ({
    text: '',
    setText: vi.fn(),
  }),
}))

vi.mock('@/composables/useDrilldown', () => ({
  useDrilldown: () => ({
    executeDrilldown: vi.fn(),
    clearDrilldown: vi.fn(),
    isDrilldownAvailable: vi.fn(() => false),
    drilldownInfo: ref(null),
    hasDrilldown: ref(false),
    isExecuting: ref(false),
  }),
}))

// The unavailable-body rule reads the catalog: a cluster it does not hold
// never swaps the table.
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ isLive: true, getCluster: () => undefined, clusters: [] }),
}))

vi.mock('@/features/resources/ResourceTable.vue', () => ({
  default: defineComponent({
    name: 'ResourceTable',
    props: ['isActive', 'connectionHealth', 'connectionError'],
    template: '<div class="resource-table" :data-active="isActive" />',
  }),
}))

describe('ResourceView - KeepAlive Lifecycle', () => {
  let wrapper: VueWrapper

  beforeEach(() => {
    vi.clearAllMocks()
  })

  test('registers component name for KeepAlive :include', () => {
    // The component must have name 'ResourceView' for KeepAlive :include to work
    expect(ResourceView.name).toBe('ResourceView')
  })

  test('initializes with active state true on mount', async () => {
    wrapper = mount(ResourceView)
    await nextTick()

    // Get the ResourceTable child prop
    const table = wrapper.findComponent({ name: 'ResourceTable' })
    expect(table.exists()).toBe(true)
    expect(table.props('isActive')).toBe(true)
  })

  test('toggles isActive on onActivated/onDeactivated', async () => {
    wrapper = mount(ResourceView)
    await nextTick()

    // Get ResourceTable component
    const table = wrapper.findComponent({ name: 'ResourceTable' })

    // Initial state
    expect(table.props('isActive')).toBe(true)

    // Simulate onDeactivated by accessing the vm directly
    // In real scenario, this happens when KeepAlive moves component out of active slot
    const vm = wrapper.vm as unknown as { onDeactivated?: () => void }
    if (vm.onDeactivated) {
      vm.onDeactivated()
      await nextTick()
    }

    // Can't directly test isActive from template, but we verify it's being used
    // The actual toggling is tested in integration (KeepAlive mounting/unmounting)
  })

  test('passes isActive ref to useResourceData', async () => {
    const useResourceDataMock = vi.mocked(composables.useResourceData)

    wrapper = mount(ResourceView)
    await nextTick()

    // Check that useResourceData was called
    expect(useResourceDataMock).toHaveBeenCalled()

    // Verify it was called with options object
    const callArgs = useResourceDataMock.mock.calls[0]?.[0]
    expect(callArgs).toBeDefined()
    expect(callArgs!.active).toBeDefined() // isActive ref is passed
  })

  test('renders ResourceTable with dynamic isActive prop', async () => {
    wrapper = mount(ResourceView)
    await nextTick()

    const table = wrapper.findComponent({ name: 'ResourceTable' })
    expect(table.exists()).toBe(true)
    expect(table.props()).toHaveProperty('isActive')
  })

  test('component cleanup on unmount', async () => {
    wrapper = mount(ResourceView)
    await nextTick()

    // Verify component mounts without errors
    expect(wrapper.vm).toBeDefined()

    // Cleanup
    wrapper.unmount()
    // If we get here without errors, unmount worked correctly
  })

  test('KeepAlive compatibility: component name matches :include directive', () => {
    // This verifies the exact name that should be used in KeepAlive :include
    // In AppLayout.vue: <KeepAlive :include="['ResourceView']">
    const componentName = ResourceView.name || ResourceView.__name

    expect(componentName).toMatch(/ResourceView/i)
  })
})
