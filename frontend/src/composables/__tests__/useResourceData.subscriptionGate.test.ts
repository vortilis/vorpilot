/**
 * useResourceData.subscriptionGate.test.ts — the gate on the resource watch.
 *
 * Exercises the watch-deps + guard + teardown pattern (shared by the orchestrators and the
 * detail/embedded consumers): no subscribe while the gate is closed, subscribe when it opens,
 * and tear down the open stream when it closes again with the same cluster/key.
 *
 * The gate itself is mocked with a controllable reactive ref so the test drives the
 * subscribable-state without standing up clustersStore.
 */
import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import { ref, nextTick } from 'vue'
import { setActivePinia, createPinia } from 'pinia'

const DEBOUNCE_MS = 210 // > SUBSCRIBE_DEBOUNCE (200)

// Controllable gate — shared reactive refs created in the (lazy) async mock factory.
const gate = vi.hoisted(() => ({
  canSubscribe: null as unknown as { value: boolean },
  needsAuth: null as unknown as { value: boolean },
  unreachable: null as unknown as { value: boolean },
  degraded: null as unknown as { value: boolean },
}))
vi.mock('../useClusterSubscriptionGate', async () => {
  const { ref, computed } = await import('vue')
  gate.canSubscribe = ref(true)
  gate.needsAuth = ref(false)
  gate.unreachable = ref(false)
  gate.degraded = ref(false)
  return {
    useClusterSubscriptionGate: () => ({
      status: ref(undefined),
      reason: ref(undefined),
      canSubscribe: gate.canSubscribe,
      needsAuth: gate.needsAuth,
      unreachable: gate.unreachable,
      degraded: gate.degraded,
      degradedSummary: computed(() => (gate.degraded.value ? 'Degraded · tunnel unavailable' : undefined)),
    }),
  }
})

// Controllable slot — drives an INACTIVE slot + FRESH heartbeat to lock the connectionHealth precedence.
const slotState = vi.hoisted(() => ({ slot: undefined as unknown }))

vi.mock('@/composables/useRouteContext', async () => {
  const { ref } = await import('vue')
  return {
    useRouteContext: () => ({
      clusterId: ref('test-cluster'),
      namespace: ref('default'),
      resourceType: ref('pods'),
      label: ref('Pods'),
    }),
  }
})

vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => ({
    isReady: true,
    getGVR: vi.fn(() => ({ group: '', version: 'v1', resource: 'pods' })),
    isNamespaced: vi.fn(() => true),
    error: null,
  }),
}))

const watchResourcesUnsub = vi.fn()
const watchResourcesMock = vi.fn(() => watchResourcesUnsub)
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ watchResources: watchResourcesMock }),
}))

vi.mock('@/stores/clusterCache', () => ({
  useClusterCacheStore: () => ({
    getSlotIfExists: vi.fn(() => slotState.slot),
    getResourceSlot: vi.fn(() => ({ data: [] })),
    setSlotSubscription: vi.fn(),
    releaseSlotSubscription: vi.fn(),
    forceRefreshSlot: vi.fn(),
    cancelBulkSync: vi.fn(),
    cacheVersion: 0,
  }),
}))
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
import { withSetup } from '@/test/withSetup'

/** useResourceData in a mounted component, so its onUnmounted registers. */
function setupResourceData(...args: Parameters<typeof useResourceData>) {
  return withSetup(() => useResourceData(...args)).result
}

describe('useResourceData — subscription gate', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
    watchResourcesMock.mockClear()
    watchResourcesMock.mockReturnValue(watchResourcesUnsub)
    watchResourcesUnsub.mockClear()
    gate.canSubscribe.value = true
    gate.needsAuth.value = false
    gate.unreachable.value = false
    gate.degraded.value = false
    slotState.slot = undefined
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  test('does NOT subscribe while the gate is closed', async () => {
    gate.canSubscribe.value = false
    setupResourceData({ active: true })
    await nextTick()
    vi.advanceTimersByTime(DEBOUNCE_MS)
    expect(watchResourcesMock).not.toHaveBeenCalled()
  })

  test('subscribes when the gate opens (UNVERIFIED → HEALTHY)', async () => {
    gate.canSubscribe.value = false
    setupResourceData({ active: true })
    await nextTick()
    vi.advanceTimersByTime(DEBOUNCE_MS)
    expect(watchResourcesMock).not.toHaveBeenCalled()

    gate.canSubscribe.value = true
    await nextTick()
    vi.advanceTimersByTime(DEBOUNCE_MS)
    expect(watchResourcesMock).toHaveBeenCalled()
  })

  test('tears down the open stream when the gate closes', async () => {
    setupResourceData({ active: true }) // gate open
    await nextTick()
    vi.advanceTimersByTime(DEBOUNCE_MS)
    expect(watchResourcesMock).toHaveBeenCalledTimes(1)

    gate.canSubscribe.value = false
    await nextTick()
    expect(watchResourcesUnsub).toHaveBeenCalled()
  })

  // Regression: the KeepAlive reactivation path reaches subscribe()
  // via scheduleSingleSubscribe('reactivate') and must NOT bypass the gate.
  test('does NOT subscribe via KeepAlive reactivation while the gate is closed', async () => {
    gate.canSubscribe.value = false
    const active = ref(true)
    setupResourceData({ active })
    await nextTick()
    vi.advanceTimersByTime(DEBOUNCE_MS)
    expect(watchResourcesMock).not.toHaveBeenCalled()

    // Deactivate, then reactivate while the cluster is still not subscribable.
    active.value = false
    await nextTick()
    active.value = true
    await nextTick()
    vi.advanceTimersByTime(DEBOUNCE_MS)
    expect(watchResourcesMock).not.toHaveBeenCalled()
  })

  // connectionHealth precedence (root-cause lock). The typed
  // needs-auth branch MUST precede the slot-inactive early-return: a fresh heartbeat
  // on an INACTIVE slot used to silently short-circuit to 'live' (the persistent
  // green dot). If the branch were placed AFTER the slot-check these tests fail.
  describe('connectionHealth needs-auth', () => {
    test("returns 'needs-auth' when needsAuth true, slot INACTIVE, heartbeat FRESH", async () => {
      gate.needsAuth.value = true
      slotState.slot = {
        subscriptionStatus: 'inactive',
        connectionHealth: 'live',
        lastHeartbeatAt: new Date(), // fresh, < HEARTBEAT_STALE_THRESHOLD
      }
      const { connectionHealth } = setupResourceData({ active: true })
      await nextTick()
      expect(connectionHealth.value).toBe('needs-auth')
    })

    test("falls back to 'live' when needsAuth false (same INACTIVE slot + FRESH heartbeat)", async () => {
      gate.needsAuth.value = false
      slotState.slot = {
        subscriptionStatus: 'inactive',
        connectionHealth: 'live',
        lastHeartbeatAt: new Date(),
      }
      const { connectionHealth } = setupResourceData({ active: true })
      await nextTick()
      expect(connectionHealth.value).toBe('live')
    })
  })

  // Control-plane unreachable precedence. Same shape as needs-auth:
  // the authoritative cluster-status signal MUST precede the slot checks, because on a
  // silent VPN cut the per-slot stream stays 'live' and the slot resets to green after
  // teardown. Otherwise the footer/StatusBar go silently green on frozen data.
  describe('connectionHealth unreachable', () => {
    test("returns 'unreachable' when the gate reports UNHEALTHY, even on an INACTIVE 'live' slot", async () => {
      gate.unreachable.value = true
      slotState.slot = {
        subscriptionStatus: 'inactive',   // torn down by the gate — slot would read green
        connectionHealth: 'live',
        lastHeartbeatAt: new Date(),      // fresh (false-liveness heartbeat)
      }
      const { connectionHealth } = setupResourceData({ active: true })
      await nextTick()
      expect(connectionHealth.value).toBe('unreachable')
    })

    test("needs-auth still outranks unreachable (both set → 'needs-auth')", async () => {
      gate.needsAuth.value = true
      gate.unreachable.value = true
      const { connectionHealth } = setupResourceData({ active: true })
      await nextTick()
      expect(connectionHealth.value).toBe('needs-auth')
    })
  })

  // Tunnel DEGRADED: cluster-status, so above the per-slot states, below
  // unreachable; and it never tears the stream down.
  describe('connectionHealth degraded', () => {
    test("returns 'degraded' over a reconnecting slot and keeps the stream open", async () => {
      gate.degraded.value = true
      slotState.slot = { subscriptionStatus: 'active', connectionHealth: 'reconnecting', lastHeartbeatAt: new Date() }
      const { connectionHealth, degradedSummary } = setupResourceData({ active: true })
      await nextTick()
      vi.advanceTimersByTime(DEBOUNCE_MS)
      expect(connectionHealth.value).toBe('degraded')
      expect(degradedSummary.value).toBe('Degraded · tunnel unavailable')
      expect(watchResourcesUnsub).not.toHaveBeenCalled()
    })

    test("unreachable outranks degraded", async () => {
      gate.degraded.value = true
      gate.unreachable.value = true
      const { connectionHealth } = setupResourceData({ active: true })
      await nextTick()
      expect(connectionHealth.value).toBe('unreachable')
    })
  })
})
