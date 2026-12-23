/**
 * useResourceData.release.test.ts — leaving a list hands its
 * cache slot back (releaseSlotSubscription) with the very handle registered
 * by setSlotSubscription — on unmount, and also after the stream had already
 * ended on its own (currentUnsubscribe is null by then, yet the slot still
 * points at the dead handle and must not stay 'active'). A gate close only
 * pauses: the stream closes but the slot and its data stay with the
 * view still on screen ("data may be stale") until it leaves. The
 * heartbeat watchdog reopens a live list's stream without clearing the slot;
 * only Retry clears it.
 * Harness as in useResourceData.subscriptionGate.test.ts; the cache is a mock.
 */
import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import { defineComponent, h, nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'

const DEBOUNCE_MS = 210 // > SUBSCRIBE_DEBOUNCE (200)
const KEY = 'core/v1/pods/ns:*'

const gate = vi.hoisted(() => ({ canSubscribe: null as unknown as { value: boolean } }))
vi.mock('../useClusterSubscriptionGate', async () => {
  const { ref, computed } = await import('vue')
  gate.canSubscribe = ref(true)
  return {
    useClusterSubscriptionGate: () => ({
      status: ref(undefined),
      reason: ref(undefined),
      canSubscribe: gate.canSubscribe,
      needsAuth: ref(false),
      unreachable: ref(false),
      degraded: ref(false),
      degradedSummary: computed(() => undefined),
    }),
  }
})

const route = vi.hoisted(() => ({ resourceType: null as unknown as { value: string } }))
vi.mock('@/composables/useRouteContext', async () => {
  const { ref } = await import('vue')
  route.resourceType = ref('pods')
  return {
    useRouteContext: () => ({
      clusterId: ref('test-cluster'),
      namespace: ref('default'),
      resourceType: route.resourceType,
      label: ref('Pods'),
    }),
  }
})

vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => ({
    isReady: true,
    getGVR: vi.fn((resource: string) => ({ group: '', version: 'v1', resource })),
    isNamespaced: vi.fn(() => true),
    error: null,
  }),
}))

const streamHandle = vi.fn()
const watchResourcesMock = vi.fn((..._args: unknown[]) => streamHandle)
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ watchResources: watchResourcesMock }),
}))

const cacheMock = vi.hoisted(() => ({
  setSlotSubscription: null as unknown as ReturnType<typeof vi.fn>,
  releaseSlotSubscription: null as unknown as ReturnType<typeof vi.fn>,
  forceRefreshSlot: null as unknown as ReturnType<typeof vi.fn>,
  /** What getSlotIfExists returns (undefined: no slot cached) */
  slot: undefined as unknown,
}))
vi.mock('@/stores/clusterCache', async () => {
  const { vi: v } = await import('vitest')
  cacheMock.setSlotSubscription = v.fn()
  cacheMock.releaseSlotSubscription = v.fn()
  cacheMock.forceRefreshSlot = v.fn()
  return {
    useClusterCacheStore: () => ({
      getSlotIfExists: v.fn(() => cacheMock.slot),
      getResourceSlot: v.fn(() => ({ data: [] })),
      setSlotSubscription: cacheMock.setSlotSubscription,
      releaseSlotSubscription: cacheMock.releaseSlotSubscription,
      forceRefreshSlot: cacheMock.forceRefreshSlot,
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

const active = ref(true)
let result: ReturnType<typeof useResourceData> | undefined

const List = defineComponent({
  setup() {
    result = useResourceData({ active })
    return () => h('div')
  },
})

/** A cached slot whose stream looks dead to the heartbeat watchdog. */
function staleCachedSlot() {
  return {
    data: [{ uid: 'a' }],
    syncCompleted: true,
    subscriptionStatus: 'active',
    connectionHealth: 'live',
    lastHeartbeatAt: new Date(Date.now() - 10 * 60_000),
    reconnectingSince: null,
    lastError: null,
  }
}

const mounted: Array<ReturnType<typeof mount>> = []

async function subscribedList() {
  const wrapper = mount(List)
  mounted.push(wrapper)
  await nextTick()
  vi.advanceTimersByTime(DEBOUNCE_MS)
  expect(watchResourcesMock).toHaveBeenCalledTimes(1)
  expect(cacheMock.setSlotSubscription).toHaveBeenCalledWith('test-cluster', KEY, streamHandle)
  return wrapper
}

describe('useResourceData — slot release', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
    watchResourcesMock.mockClear()
    streamHandle.mockClear()
    cacheMock.setSlotSubscription.mockClear()
    cacheMock.releaseSlotSubscription.mockClear()
    cacheMock.forceRefreshSlot.mockClear()
    cacheMock.slot = undefined
    active.value = true
    gate.canSubscribe.value = true
    route.resourceType.value = 'pods'
  })
  afterEach(() => {
    // A list left mounted would resubscribe in the next test's beforeEach
    for (const wrapper of mounted.splice(0)) {
      try { wrapper.unmount() } catch { /* already unmounted by the test */ }
    }
    vi.useRealTimers()
  })

  test('unmounting the list closes the stream and hands the slot back with its handle', async () => {
    const wrapper = await subscribedList()
    wrapper.unmount()
    expect(streamHandle).toHaveBeenCalled()
    expect(cacheMock.releaseSlotSubscription).toHaveBeenCalledWith('test-cluster', KEY, streamHandle)
  })

  test('a gate close only pauses: the stream closes, the slot and its data stay with the view', async () => {
    const wrapper = await subscribedList()
    gate.canSubscribe.value = false
    await nextTick()
    expect(streamHandle).toHaveBeenCalled()
    expect(cacheMock.releaseSlotSubscription).not.toHaveBeenCalled()

    // Still held after any retention window — the view is on screen
    vi.advanceTimersByTime(10 * 60_000)
    expect(cacheMock.releaseSlotSubscription).not.toHaveBeenCalled()

    wrapper.unmount()
    expect(cacheMock.releaseSlotSubscription).toHaveBeenCalledWith('test-cluster', KEY, streamHandle)
  })

  test('reopening after a pause re-registers on the held slot without releasing it', async () => {
    await subscribedList()
    gate.canSubscribe.value = false
    await nextTick()
    const reopened = vi.fn()
    watchResourcesMock.mockReturnValueOnce(reopened)
    gate.canSubscribe.value = true
    await nextTick()
    vi.advanceTimersByTime(DEBOUNCE_MS)

    expect(cacheMock.setSlotSubscription).toHaveBeenLastCalledWith('test-cluster', KEY, reopened)
    expect(cacheMock.releaseSlotSubscription).not.toHaveBeenCalled()
  })

  test('the slot is handed back even after the stream ended on its own', async () => {
    const wrapper = await subscribedList()
    const onStreamEnd = watchResourcesMock.mock.calls[0][2] as (reason: 'error' | 'closed') => void
    onStreamEnd('closed') // currentUnsubscribe → null; a reconnect is scheduled

    wrapper.unmount() // before the reconnect fires
    expect(streamHandle).not.toHaveBeenCalled() // the stream was already gone
    expect(cacheMock.releaseSlotSubscription).toHaveBeenCalledWith('test-cluster', KEY, streamHandle)
  })

  test('moving to another resource type hands the previous slot back', async () => {
    await subscribedList()
    route.resourceType.value = 'services'
    await nextTick()

    expect(cacheMock.releaseSlotSubscription).toHaveBeenCalledWith('test-cluster', KEY, streamHandle)
    vi.advanceTimersByTime(DEBOUNCE_MS)
    expect(cacheMock.setSlotSubscription).toHaveBeenLastCalledWith('test-cluster', 'core/v1/services/ns:*', streamHandle)
  })

  test('the heartbeat watchdog never wipes a paused view, also after a KeepAlive round trip', async () => {
    cacheMock.slot = staleCachedSlot()
    await subscribedList()
    gate.canSubscribe.value = false
    await nextTick()

    // To a pod detail and back: the KeepAlive'd list deactivates and reactivates
    active.value = false
    await nextTick()
    active.value = true
    await nextTick()
    vi.advanceTimersByTime(200_000)

    expect(cacheMock.forceRefreshSlot).not.toHaveBeenCalled()
    expect(watchResourcesMock).toHaveBeenCalledTimes(1) // no stream opened behind the pause
  })

  test('the heartbeat watchdog reopens a live list keeping its rows and its slot (Desktop sleep check)', async () => {
    const slot = staleCachedSlot()
    cacheMock.slot = slot
    await subscribedList()
    const reopened = vi.fn()
    watchResourcesMock.mockReturnValueOnce(reopened)

    // Woken up: no heartbeat since the subscribe, past INITIAL_LOAD_TIMEOUT (70 s)
    vi.advanceTimersByTime(80_000)

    expect(watchResourcesMock).toHaveBeenCalledTimes(2)
    expect(streamHandle).toHaveBeenCalled() // the suspect stream is closed
    expect(cacheMock.forceRefreshSlot).not.toHaveBeenCalled()
    expect(slot.data).toEqual([{ uid: 'a' }])
    expect(cacheMock.setSlotSubscription).toHaveBeenLastCalledWith('test-cluster', KEY, reopened)
    expect(cacheMock.releaseSlotSubscription).not.toHaveBeenCalled()
  })

  test('Retry on a live list still clears the slot and resubscribes', async () => {
    cacheMock.slot = staleCachedSlot()
    await subscribedList()

    result!.refresh()

    expect(cacheMock.forceRefreshSlot).toHaveBeenCalledWith('test-cluster', KEY)
    expect(watchResourcesMock).toHaveBeenCalledTimes(2)
  })

  test('Retry while paused keeps the data', async () => {
    cacheMock.slot = staleCachedSlot()
    await subscribedList()
    gate.canSubscribe.value = false
    await nextTick()

    result!.refresh()

    expect(cacheMock.forceRefreshSlot).not.toHaveBeenCalled()
  })

  test('a view opened while paused claims the cached slot and reads it as cached / stale', async () => {
    gate.canSubscribe.value = false
    cacheMock.slot = staleCachedSlot() // e.g. the pods slot Cluster Dashboard just released
    const wrapper = mount(List)
    mounted.push(wrapper)
    await nextTick()

    expect(watchResourcesMock).not.toHaveBeenCalled()
    const call = cacheMock.setSlotSubscription.mock.calls.at(-1)!
    expect(call.slice(0, 2)).toEqual(['test-cluster', KEY])
    const placeholder = call[2]
    expect(result!.status.value).toBe('cached')
    expect(result!.connectionHealth.value).toBe('stale')

    wrapper.unmount()
    expect(cacheMock.releaseSlotSubscription).toHaveBeenCalledWith('test-cluster', KEY, placeholder)
  })

  test('a view opened while paused claims nothing when no slot is cached', async () => {
    gate.canSubscribe.value = false
    const wrapper = mount(List)
    mounted.push(wrapper)
    await nextTick()
    wrapper.unmount()

    expect(cacheMock.setSlotSubscription).not.toHaveBeenCalled()
    expect(cacheMock.releaseSlotSubscription).not.toHaveBeenCalled()
  })

  test('releases once', async () => {
    const wrapper = await subscribedList()
    gate.canSubscribe.value = false
    await nextTick()
    wrapper.unmount()
    expect(cacheMock.releaseSlotSubscription).toHaveBeenCalledTimes(1)
  })
})
