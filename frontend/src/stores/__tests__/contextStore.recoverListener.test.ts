/**
 * contextStore.recoverListener.test.ts - Unit tests for connection-recovery
 * event handling in the context store (vorp:connection-recover, reasons
 * 'wake', 'visible' and 'identity')
 *
 * Tests:
 * - Recover event listener is registered
 * - Recover event triggers namespace reconnect
 * - Recover event is no-op when no cluster selected
 * - Only 'visible' is freshness-guarded; 'identity' reopens a live stream
 */

import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'

// Mock the client with required exports
let mockIsWailsMode = true
const mockClient = {
  watchResources: vi.fn(() => () => {}), // Return unsubscribe function
}

vi.mock('@/services/scoutClient', () => ({
  isWailsMode: new Proxy({}, {
    get: () => mockIsWailsMode,
  }),
  useScoutClient: () => mockClient,
  createScoutClient: () => mockClient,
}))

// Mock cluster cache
vi.mock('@/stores/clusterCacheStore', () => ({
  useClusterCacheStore: () => ({
    getResourceSlot: vi.fn(() => ({ data: [] })),
  }),
}))

// Mock subscriptionDebugStore
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({
    reportSubscribe: vi.fn(),
    reportEvent: vi.fn(),
    confirmUnsubscribe: vi.fn(),
  }),
}))

// Stub the cluster-subscription gate (allow-all). Without this the gate would
// instantiate the real clustersStore, whose own vorp:connection-recover listener would
// register first and shift the listener this test grabs by index.
vi.mock('@/composables/useClusterSubscriptionGate', async () => {
  const { ref } = await import('vue')
  return {
    useClusterSubscriptionGate: () => ({ status: ref(undefined), canSubscribe: ref(true) }),
  }
})

import { useContextStore } from '../contextStore'
import type { ConnectionRecoverReason } from '@/composables/useNetworkState'

describe('contextStore — wake event listener', () => {
  const eventListeners: Map<string, Set<EventListener>> = new Map()

  beforeEach(() => {
    vi.useFakeTimers()
    mockIsWailsMode = true

    mockClient.watchResources.mockClear()
    mockClient.watchResources.mockReturnValue(() => {})

    eventListeners.clear()

    vi.spyOn(window, 'addEventListener').mockImplementation((event, listener) => {
      if (!eventListeners.has(event)) {
        eventListeners.set(event, new Set())
      }
      eventListeners.get(event)!.add(listener as EventListener)
    })
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  /**
   * Age the namespace stream past this store's RECOVER_GUARD_MS
   * (150s, wider than the other two stores because the namespace stream's only
   * guaranteed traffic is a 60s bulk sync) so the no-op guard lets a recover
   * event through. setSystemTime, not advanceTimersByTime: silence means the
   * wall clock moved while no events arrived.
   */
  function goSilent() {
    vi.setSystemTime(Date.now() + 200_000)
  }

  describe('setup', () => {
    test('registers wake listener on store creation', () => {
      const store = useContextStore()
      expect(eventListeners.has('vorp:connection-recover')).toBe(true)
    })

    test('wake listener exists in Wails mode', () => {
      mockIsWailsMode = true
      const store = useContextStore()
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      expect(wakeListeners.size).toBeGreaterThan(0)
    })
  })

  describe('wake event handling', () => {
    test('wake event with cluster selected triggers reconnect', () => {
      const unsubscribe = vi.fn()
      mockClient.watchResources.mockReturnValue(unsubscribe)

      const store = useContextStore()

      // Set a cluster
      store.setCluster('cluster-1')
      expect(store.cluster).toBe('cluster-1')

      mockClient.watchResources.mockClear()

      // Dispatch wake event
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      const listener = Array.from(wakeListeners)[0]

      listener(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))

      // Should call watchResources
      expect(mockClient.watchResources).toHaveBeenCalledWith(
        expect.objectContaining({ clusterId: 'cluster-1' }),
        expect.any(Function),
        expect.any(Function)
      )
    })

    test('wake event with no cluster is no-op', () => {
      mockClient.watchResources.mockReturnValue(() => {})

      const store = useContextStore()

      // Verify no cluster is set
      expect(store.cluster).toBeNull()

      mockClient.watchResources.mockClear()

      // Dispatch wake event
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      const listener = Array.from(wakeListeners)[0]

      listener(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))

      // Should NOT call watchResources
      expect(mockClient.watchResources).not.toHaveBeenCalled()
    })

    test('unsubscribes from old before resubscribing', () => {
      const oldUnsubscribe = vi.fn()
      const newUnsubscribe = vi.fn()

      mockClient.watchResources
        .mockReturnValueOnce(oldUnsubscribe)
        .mockReturnValueOnce(newUnsubscribe)

      const store = useContextStore()

      // Set cluster and subscribe
      store.setCluster('cluster-1')

      // Reset mocks
      mockClient.watchResources.mockClear()

      // Dispatch wake event
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      const listener = Array.from(wakeListeners)[0]

      listener(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))

      // Should have unsubscribed from old
      expect(oldUnsubscribe).toHaveBeenCalled()
      // And subscribed to new
      expect(mockClient.watchResources).toHaveBeenCalled()
    })

    test('reconnects to currently selected cluster', () => {
      mockClient.watchResources.mockReturnValue(() => {})

      const store = useContextStore()

      // Set cluster-1
      store.setCluster('cluster-1')

      // Switch to cluster-2
      store.setCluster('cluster-2')
      expect(store.cluster).toBe('cluster-2')

      mockClient.watchResources.mockClear()

      // Dispatch wake event
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      const listener = Array.from(wakeListeners)[0]

      listener(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))

      // Should reconnect to cluster-2
      expect(mockClient.watchResources).toHaveBeenCalledWith(
        expect.objectContaining({ clusterId: 'cluster-2' }),
        expect.any(Function),
        expect.any(Function)
      )
    })

    test('preserves namespace selection after wake reconnect', () => {
      mockClient.watchResources.mockReturnValue(() => {})

      const store = useContextStore()

      // Set cluster and namespace
      store.setCluster('cluster-1')
      store.setNamespace('default')
      expect(store.namespace).toBe('default')

      mockClient.watchResources.mockClear()

      // Dispatch wake event
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      const listener = Array.from(wakeListeners)[0]

      listener(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))

      // Namespace should still be selected
      expect(store.namespace).toBe('default')
    })
  })

  // The no-op guard. This store's namespace stream is the quietest
  // of the three, hence the wider window; the guard still has to stand aside
  // when there is no live subscription to be fresh.
  describe('no-op guard on stream freshness', () => {
    function fireRecover(reason: ConnectionRecoverReason = 'visible') {
      const listener = Array.from(eventListeners.get('vorp:connection-recover')!)[0]
      listener(new CustomEvent('vorp:connection-recover', { detail: { reason } }))
    }

    test('skips resubscribe while the namespace stream is fresh', () => {
      mockClient.watchResources.mockReturnValue(vi.fn())
      const store = useContextStore()
      store.setCluster('cluster-1')
      mockClient.watchResources.mockClear()

      fireRecover()

      expect(mockClient.watchResources).not.toHaveBeenCalled()
    })

    test('still skips just inside the window', () => {
      mockClient.watchResources.mockReturnValue(vi.fn())
      const store = useContextStore()
      store.setCluster('cluster-1')
      mockClient.watchResources.mockClear()

      // 149s — one second short of the 150s window, and well past the 60s used
      // by the other two stores. Pins the wider value deliberately.
      vi.setSystemTime(Date.now() + 149_000)
      fireRecover()

      expect(mockClient.watchResources).not.toHaveBeenCalled()
    })

    test('resubscribes once the stream has gone silent past the window', () => {
      mockClient.watchResources.mockReturnValue(vi.fn())
      const store = useContextStore()
      store.setCluster('cluster-1')
      mockClient.watchResources.mockClear()
      goSilent()

      fireRecover()

      expect(mockClient.watchResources).toHaveBeenCalled()
    })

    test('a delivered namespace event re-arms the guard', () => {
      mockClient.watchResources.mockReturnValue(vi.fn())
      const store = useContextStore()
      store.setCluster('cluster-1')

      // The mock is declared without parameter types, so its recorded call
      // tuple is empty as far as TS is concerned — widen before destructuring.
      const [, onEvent] = mockClient.watchResources.mock.calls[0] as unknown as [
        unknown,
        (e: unknown) => void,
      ]
      mockClient.watchResources.mockClear()

      // Stream falls silent past the window, then speaks again.
      goSilent()
      onEvent({ type: 'ADDED', resource: { name: 'default' } })

      fireRecover()

      expect(mockClient.watchResources).not.toHaveBeenCalled()
    })

    // See clustersStore for the smoke run this guards against: after a real
    // sleep the stream looks fresh but the cluster connections are dead.
    test('wake is never guarded, however fresh the stream looks', () => {
      mockClient.watchResources.mockReturnValue(vi.fn())
      const store = useContextStore()
      store.setCluster('cluster-1')
      mockClient.watchResources.mockClear()

      fireRecover('wake')

      expect(mockClient.watchResources).toHaveBeenCalled()
    })

    // The namespace list is filtered by the groups the stream was
    // opened with; after a session group change a fresh stream is a stale one.
    test('identity is never guarded, however fresh the stream looks', () => {
      const oldUnsubscribe = vi.fn()
      mockClient.watchResources.mockReturnValue(oldUnsubscribe)
      const store = useContextStore()
      store.setCluster('cluster-1')
      mockClient.watchResources.mockClear()

      fireRecover('identity')

      expect(oldUnsubscribe).toHaveBeenCalled()
      expect(mockClient.watchResources).toHaveBeenCalledWith(
        expect.objectContaining({ clusterId: 'cluster-1' }),
        expect.any(Function),
        expect.any(Function)
      )
    })

    /**
     * Regression for the smoke run on a real 10-minute sleep: 'wake' arrived,
     * then 'visible' a second later, and this store resubscribed on BOTH. The
     * freshness marker was only touched by incoming events, so right after the
     * wake resubscribe it still held its pre-sleep value and the second event
     * sailed through. subscribeToNamespaces now arms it, mirroring what
     * startHeartbeat does in the other two stores.
     */
    test('wake immediately followed by visible resubscribes exactly once', () => {
      mockClient.watchResources.mockReturnValue(vi.fn())
      const store = useContextStore()
      store.setCluster('cluster-1')
      mockClient.watchResources.mockClear()

      // The stream has been frozen through the sleep, so the marker is stale
      // going in — that staleness is what let the second event through.
      goSilent()

      // The pair as observed: wake at T, visible at T+1s, no events in between.
      fireRecover('wake')
      vi.setSystemTime(Date.now() + 1_000)
      fireRecover('visible')

      expect(mockClient.watchResources).toHaveBeenCalledTimes(1)
    })
  })

  // The network comes back while the stream may still be alive.
  describe('network restored', () => {
    function fireNetworkRestored() {
      Array.from(eventListeners.get('vorp:network-restored')!)[0](new CustomEvent('vorp:network-restored'))
    }

    test('closes the live stream before opening its replacement', () => {
      const oldUnsubscribe = vi.fn()
      mockClient.watchResources.mockReturnValueOnce(oldUnsubscribe).mockReturnValueOnce(vi.fn())
      const store = useContextStore()
      store.setCluster('cluster-1')

      fireNetworkRestored()
      expect(oldUnsubscribe).not.toHaveBeenCalled()
      vi.advanceTimersByTime(1_000)

      expect(oldUnsubscribe).toHaveBeenCalledTimes(1)
      expect(mockClient.watchResources).toHaveBeenCalledTimes(2)
    })

    test('a late end of the replaced stream leaves the new one alone', () => {
      const newUnsubscribe = vi.fn()
      mockClient.watchResources.mockReturnValueOnce(vi.fn()).mockReturnValueOnce(newUnsubscribe)
      const store = useContextStore()
      store.setCluster('cluster-1')
      const oldEnd = (mockClient.watchResources.mock.calls[0] as unknown as unknown[])[2] as (reason: string) => void
      fireNetworkRestored()
      vi.advanceTimersByTime(1_000)

      oldEnd('error')
      vi.advanceTimersByTime(5_000)

      // No third stream, and the store still holds the second one's handle.
      expect(mockClient.watchResources).toHaveBeenCalledTimes(2)
      store.setCluster(null)
      expect(newUnsubscribe).toHaveBeenCalledTimes(1)
    })
  })

  describe('integration: listeners', () => {
    test('registers both network-restored and vorp:connection-recover listeners', () => {
      const store = useContextStore()

      expect(eventListeners.has('vorp:network-restored')).toBe(true)
      expect(eventListeners.has('vorp:connection-recover')).toBe(true)
    })

    test('listeners are separate functions', () => {
      const store = useContextStore()

      const networkListeners = eventListeners.get('vorp:network-restored')
      const wakeListeners = eventListeners.get('vorp:connection-recover')

      if (networkListeners && wakeListeners) {
        const networkListener = Array.from(networkListeners)[0]
        const wakeListener = Array.from(wakeListeners)[0]

        expect(networkListener).not.toBe(wakeListener)
      }
    })
  })
})
