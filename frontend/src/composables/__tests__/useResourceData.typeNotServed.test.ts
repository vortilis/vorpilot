/**
 * useResourceData.typeNotServed.test.ts — a type the routed cluster's
 * discovery does not list: the view learns it (typeNotServed) instead of
 * loading forever, Retry reads discovery again, and the type coming back gets
 * its slot and subscribes. Harness as in useResourceData.release.test.ts.
 */
import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import { defineComponent, h, nextTick, reactive, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'

const DEBOUNCE_MS = 210 // > SUBSCRIBE_DEBOUNCE (200)

vi.mock('../useClusterSubscriptionGate', async () => {
  const { ref, computed } = await import('vue')
  return {
    useClusterSubscriptionGate: () => ({
      status: ref(undefined),
      reason: ref(undefined),
      canSubscribe: ref(true),
      needsAuth: ref(false),
      unreachable: ref(false),
      degraded: ref(false),
      degradedSummary: computed(() => undefined),
    }),
  }
})

vi.mock('@/composables/useRouteContext', async () => {
  const { ref } = await import('vue')
  return {
    useRouteContext: () => ({
      clusterId: ref('test-cluster'),
      namespace: ref('default'),
      resourceType: ref('example.com.widgets'),
      label: ref(undefined),
    }),
  }
})

// Discovery of test-cluster; `served` decides whether it lists the widgets.
const discovery = reactive({
  isReady: true,
  currentClusterId: 'test-cluster' as string | null,
  served: false,
  resourceCount: 40,
  error: null as string | null,
})
const retryNow = vi.fn()
vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => ({
    get isReady() { return discovery.isReady },
    get currentClusterId() { return discovery.currentClusterId },
    get resourceCount() { return discovery.resourceCount },
    get error() { return discovery.error },
    getGVR: (rt: string) => (discovery.served ? { group: 'example.com', version: 'v1', resource: rt.split('.').pop() } : null),
    isNamespaced: () => true,
    retryNow,
  }),
}))

const watchResourcesMock = vi.fn((..._args: unknown[]) => vi.fn())
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ watchResources: watchResourcesMock }),
}))
vi.mock('@/stores/clusterCache', async () => {
  const { vi: v } = await import('vitest')
  return {
    useClusterCacheStore: () => ({
      getSlotIfExists: v.fn(() => undefined),
      getResourceSlot: v.fn(() => ({ data: [] })),
      setSlotSubscription: v.fn(),
      releaseSlotSubscription: v.fn(),
      forceRefreshSlot: v.fn(),
      cancelBulkSync: v.fn(),
      cacheVersion: 0,
    }),
  }
})
vi.mock('@/config/resourceViewConfig', () => ({
  getViewConfig: vi.fn(() => ({ eventHandler: 'genericCells' })),
  getEventHandlerByType: vi.fn(() => vi.fn()),
}))
vi.mock('@/stores/labelFilterStore', () => ({
  useLabelFilterStore: () => ({ labelSelector: '', debouncedLabelSelector: '', setFromSelector: vi.fn() }),
}))
vi.mock('@/stores/fieldFilterStore', () => ({
  useFieldFilterStore: () => ({ fieldSelector: '', debouncedFieldSelector: '' }),
}))
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({
    reportSubscribe: vi.fn(),
    reportStaleEvent: vi.fn(),
    markForUnsubscribe: vi.fn(),
    confirmUnsubscribe: vi.fn(),
  }),
}))

import { useResourceData } from '../useResourceData'

let result: ReturnType<typeof useResourceData> | undefined
const List = defineComponent({
  setup() {
    result = useResourceData({ active: ref(true) })
    return () => h('div')
  },
})

describe('useResourceData — a type discovery does not list', () => {
  let wrapper: ReturnType<typeof mount> | undefined

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
    watchResourcesMock.mockClear()
    retryNow.mockClear()
    Object.assign(discovery, { isReady: true, currentClusterId: 'test-cluster', served: false, resourceCount: 40, error: null })
  })
  afterEach(() => {
    wrapper?.unmount()
    wrapper = undefined
    vi.useRealTimers()
  })

  test('is reported, nothing subscribes, and Retry reads discovery again', async () => {
    wrapper = mount(List)
    await nextTick()
    vi.advanceTimersByTime(DEBOUNCE_MS)

    expect(result!.typeNotServed.value).toBe(true)
    expect(watchResourcesMock).not.toHaveBeenCalled()

    result!.refresh()
    expect(retryNow).toHaveBeenCalledTimes(1)
  })

  test('the type coming back clears it and subscribes', async () => {
    wrapper = mount(List)
    await nextTick()
    discovery.served = true
    await nextTick()
    vi.advanceTimersByTime(DEBOUNCE_MS)

    expect(result!.typeNotServed.value).toBe(false)
    expect(watchResourcesMock).toHaveBeenCalledTimes(1)
  })

  test('not while discovery is loading or belongs to the cluster being left', async () => {
    wrapper = mount(List)
    discovery.isReady = false
    await nextTick()
    expect(result!.typeNotServed.value).toBe(false)

    discovery.isReady = true
    discovery.currentClusterId = 'previous-cluster'
    await nextTick()
    expect(result!.typeNotServed.value).toBe(false)
  })

  test('not on an empty snapshot (a cluster Scout has not reached): that says nothing about the type', async () => {
    discovery.resourceCount = 0
    wrapper = mount(List)
    await nextTick()
    expect(result!.discoveryHasTypes.value).toBe(false)
    expect(result!.typeNotServed.value).toBe(false)
  })
})
