/**
 * ResourceView.unavailable.test.ts — the resource list of a cluster that does
 * not serve (Desktop): the cluster page's body in place of the table while the
 * slot never synced; the table (frozen data) once it did; the table for a
 * HEALTHY cluster; never on the Server. The StatusBar says "data is frozen"
 * only while there is data. The table's footer names the cluster, not its key.
 */
import { afterEach, describe, test, expect, beforeEach, vi } from 'vitest'
import { defineComponent, ref, nextTick } from 'vue'
import { mount } from '@vue/test-utils'

const lastUpdate = ref<Date | null>(null)
const connectionHealth = ref('unreachable')
const desktop = { value: true }
const cluster = ref<{ context: string; name?: string; status: string; provider: string } | undefined>()
const reported = vi.fn()
const isDiscoveryReady = ref(false)
const discoveryHasTypes = ref(false)
const typeNotServed = ref(false)
const isLoading = ref(true)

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
    data: ref([]), status: ref('loading'), lastUpdate, isLoading, refresh: vi.fn(),
    slotKey: ref('pods:*'), isNamespaced: ref(true), isDiscoveryReady, discoveryHasTypes, typeNotServed, error: ref(null),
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
  useClustersStore: () => ({ isLive: true, getCluster: () => cluster.value, get clusters() { return cluster.value ? [cluster.value] : [] } }),
}))
vi.mock('@/features/clusters/ClusterUnavailableBody.vue', () => ({
  default: defineComponent({ name: 'ClusterUnavailableBody', props: ['context'], template: '<div class="unavailable-body">{{ context }}</div>' }),
}))
vi.mock('@/features/resources/ResourceTable.vue', () => ({
  default: defineComponent({ name: 'ResourceTable', props: ['footerCluster'], template: '<div class="resource-table">{{ footerCluster }}</div>' }),
}))

import ResourceView from '../ResourceView.vue'

const unhealthy = { context: 'c1', status: 'CLUSTER_STATUS_UNHEALTHY', provider: 'CLUSTER_PROVIDER_DIRECT' }

describe('ResourceView — a cluster that does not serve', () => {
  beforeEach(() => {
    lastUpdate.value = null
    connectionHealth.value = 'unreachable'
    desktop.value = true
    cluster.value = unhealthy
    isDiscoveryReady.value = false
    discoveryHasTypes.value = false
    typeNotServed.value = false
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

describe('ResourceView — the cluster in the footer', () => {
  beforeEach(() => {
    desktop.value = false
    connectionHealth.value = 'live'
    isDiscoveryReady.value = true
    isLoading.value = false
  })
  afterEach(() => { isLoading.value = true })

  test.each([
    ['the display name of a remote cluster', 'CLUSTER_PROVIDER_REMOTE', 'Payments'],
    ['the context of a direct one', 'CLUSTER_PROVIDER_DIRECT', 'c1'],
  ])('%s', async (_label, provider, shown) => {
    cluster.value = { context: 'c1', name: 'Payments', status: 'CLUSTER_STATUS_HEALTHY', provider }
    const wrapper = mount(ResourceView)
    await nextTick()
    expect(wrapper.find('.resource-table').text()).toBe(shown)
  })
})

describe('ResourceView — not available instead of loading', () => {
  beforeEach(() => {
    desktop.value = false
    lastUpdate.value = null
    connectionHealth.value = 'live'
    isDiscoveryReady.value = false
    discoveryHasTypes.value = false
    typeNotServed.value = false
  })

  test.each([
    ['no discovery yet', false],
    ['an empty snapshot (embedded Scout)', true],
  ])('a cluster outside the catalog with %s says so, without Retry', async (_label, ready) => {
    cluster.value = undefined
    isDiscoveryReady.value = ready
    const wrapper = mount(ResourceView)
    await nextTick()
    expect(wrapper.find('.error-message').text()).toBe('Cluster c1 is not available')
    expect(wrapper.find('.error-detail').text()).toBe('It does not exist or is hidden from you.')
    expect(wrapper.find('.retry-btn').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Loading API discovery')
  })

  test('a type discovery does not list says so, with Retry', async () => {
    cluster.value = { ...unhealthy, status: 'CLUSTER_STATUS_HEALTHY' }
    isDiscoveryReady.value = true
    discoveryHasTypes.value = true
    typeNotServed.value = true
    const wrapper = mount(ResourceView)
    await nextTick()
    expect(wrapper.find('.error-message').text()).toBe('Cluster c1 does not serve Pods')
    expect(wrapper.find('.retry-btn').exists()).toBe(true)
  })
})
