/**
 * ResourceView.unavailable.test.ts — the resource list of a cluster that does
 * not serve (Desktop): the cluster page's body in place of the table while the
 * slot never synced; the table (frozen data) once it did; the table for a
 * HEALTHY cluster; never on the Server. The StatusBar says "data is frozen"
 * only while there is data.
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { defineComponent, ref, nextTick } from 'vue'
import { mount } from '@vue/test-utils'

const lastUpdate = ref<Date | null>(null)
const connectionHealth = ref('unreachable')
const desktop = { value: true }
const cluster = ref<{ context: string; status: string; provider: string } | undefined>()
const reported = vi.fn()

vi.mock('vue-router', () => ({
  useRouter: () => ({ currentRoute: { value: {} }, push: vi.fn() }),
  useRoute: () => ({ params: { cluster: 'c1', resourceType: 'pods' }, query: {}, meta: {} }),
  onBeforeRouteUpdate: vi.fn(),
  onBeforeRouteLeave: vi.fn(),
}))
vi.mock('@/composables/useRouteContext', () => ({
  useRouteContext: () => ({ clusterId: ref('c1'), namespace: ref(null), resourceType: ref('pods'), label: ref('Pods') }),
}))
vi.mock('@/composables/useResourceData', () => ({
  useResourceData: () => ({
    data: ref([]), status: ref('loading'), lastUpdate, isLoading: ref(true), refresh: vi.fn(),
    slotKey: ref('pods:*'), isNamespaced: ref(true), isDiscoveryReady: ref(false), error: ref(null),
    connectionHealth, degradedSummary: ref(undefined), lastError: ref(null),
  }),
}))
vi.mock('@/composables/useTableColumns', () => ({ useTableColumns: () => ({ columns: ref([]) }) }))
vi.mock('@/stores/tableStateStore', () => ({
  useTableStateStore: () => ({ save: vi.fn(), get: vi.fn(() => null), clear: vi.fn(), has: vi.fn(() => false) }),
  buildTableStateKey: vi.fn(() => 'k'),
  FOCUS_RESET_SENTINEL: '__reset__',
}))
vi.mock('@/stores/filterStore', () => ({ useFilterStore: () => ({ text: '', setText: vi.fn() }) }))
vi.mock('@/composables/useDrilldown', () => ({
  useDrilldown: () => ({ executeDrilldown: vi.fn(), isDrilldownAvailable: vi.fn(() => false), drilldownInfo: ref(null), isDeploymentToPodsDrilldown: ref(false) }),
}))
vi.mock('@/composables/useConnectionStatusReporter', () => ({
  useConnectionStatusReporter: (_key: string, _cluster: unknown, message: { value: string | null }) => reported(message),
}))
vi.mock('@/composables/usePlatform', () => ({ isDesktopMode: () => desktop.value }))
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ isLive: true, getCluster: () => cluster.value }),
}))
vi.mock('@/features/clusters/ClusterUnavailableBody.vue', () => ({
  default: defineComponent({ name: 'ClusterUnavailableBody', props: ['context'], template: '<div class="unavailable-body">{{ context }}</div>' }),
}))
vi.mock('@/features/resources/ResourceTable.vue', () => ({
  default: defineComponent({ name: 'ResourceTable', template: '<div class="resource-table" />' }),
}))

import ResourceView from '../ResourceView.vue'

const unhealthy = { context: 'c1', status: 'CLUSTER_STATUS_UNHEALTHY', provider: 'CLUSTER_PROVIDER_DIRECT' }

describe('ResourceView — a cluster that does not serve', () => {
  beforeEach(() => {
    lastUpdate.value = null
    connectionHealth.value = 'unreachable'
    desktop.value = true
    cluster.value = unhealthy
    reported.mockClear()
  })

  test('shows the body while the slot never synced, and no "frozen" status', async () => {
    const wrapper = mount(ResourceView)
    await nextTick()
    expect(wrapper.find('.unavailable-body').text()).toBe('c1')
    expect(wrapper.find('.resource-table').exists()).toBe(false)
    expect(reported.mock.calls[0][0].value).toBeNull()
  })

  test('keeps the table (frozen data) once the slot synced', async () => {
    lastUpdate.value = new Date()
    const wrapper = mount(ResourceView)
    await nextTick()
    expect(wrapper.find('.unavailable-body').exists()).toBe(false)
    expect(reported.mock.calls[0][0].value).toBe('Cluster unreachable — data is frozen')
  })

  test('never swaps for a HEALTHY cluster or on the Server', async () => {
    cluster.value = { ...unhealthy, status: 'CLUSTER_STATUS_HEALTHY' }
    expect(mount(ResourceView).find('.unavailable-body').exists()).toBe(false)
    cluster.value = unhealthy
    desktop.value = false
    expect(mount(ResourceView).find('.unavailable-body').exists()).toBe(false)
  })
})
