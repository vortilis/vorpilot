/**
 * discoveryStore.recoverListener.test.ts - Unit tests for connection-recovery
 * event handling (vorp:connection-recover, reasons 'wake', 'visible' and
 * 'identity')
 *
 * Tests:
 * - doSubscribe calls old unsubscribe before creating new subscription
 * - Recover event triggers reconnect behavior
 * - Recover event is no-op when no cluster selected
 * - One listener serves every reason; only 'visible' is freshness-guarded,
 *   'identity' reopens a live stream
 *
 * Note: We test listener setup and call sequences. Full async flow testing
 * is complex due to store initialization, so we focus on key behaviors.
 */

import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'

// Mock the client
let mockIsWailsMode = true
const mockClient = {
  watchKubernetesApiDiscovery: vi.fn(),
}

vi.mock('@/services/scoutClient', () => ({
  isWailsMode: new Proxy({}, {
    get: () => mockIsWailsMode,
  }),
  useScoutClient: () => mockClient,
}))

vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({
    reportSubscribe: vi.fn(),
    reportEvent: vi.fn(),
    confirmUnsubscribe: vi.fn(),
  }),
}))

import { useDiscoveryStore } from '../discoveryStore'
import type { ConnectionRecoverReason } from '@/composables/useNetworkState'

describe('discoveryStore — wake event listener and doSubscribe', () => {
  const eventListeners: Map<string, Set<EventListener>> = new Map()

  beforeEach(() => {
    vi.useFakeTimers()
    mockIsWailsMode = true

    mockClient.watchKubernetesApiDiscovery.mockClear()
    mockClient.watchKubernetesApiDiscovery.mockReturnValue(() => {}) // Return unsubscribe function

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
   * Age the stream past RECOVER_GUARD_MS (60s) so the no-op guard
   * lets a recover event through. setSystemTime rather than advanceTimersByTime:
   * a silent stream is exactly "wall clock moved, no events arrived", and
   * advancing the timer queue would fire the heartbeat watchdog instead.
   */
  function goSilent() {
    vi.setSystemTime(Date.now() + 90_000)
  }

  describe('doSubscribe cleanup', () => {
    test('unsubscribes from old subscription before creating new one', async () => {
      const oldUnsubscribe = vi.fn()
      const newUnsubscribe = vi.fn()

      mockClient.watchKubernetesApiDiscovery
        .mockReturnValueOnce(oldUnsubscribe)
        .mockReturnValueOnce(newUnsubscribe)

      const store = useDiscoveryStore()

      // First subscription
      await store.subscribeToCluster('cluster-1')
      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)

      // Second subscription (to different cluster)
      await store.subscribeToCluster('cluster-2')

      // Old unsubscribe should have been called before new subscription
      expect(oldUnsubscribe).toHaveBeenCalled()
      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(2)
    })

    test('handles re-subscription to same cluster', async () => {
      const unsubscribe1 = vi.fn()
      const unsubscribe2 = vi.fn()

      mockClient.watchKubernetesApiDiscovery
        .mockReturnValueOnce(unsubscribe1)
        .mockReturnValueOnce(unsubscribe2)

      const store = useDiscoveryStore()

      // Subscribe to cluster-1
      await store.subscribeToCluster('cluster-1')
      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)

      // Already subscribed to cluster-1, should return early
      await store.subscribeToCluster('cluster-1')
      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1) // No new call
    })
  })

  describe('wake event setup', () => {
    test('registers wake listener on store creation', () => {
      const _store = useDiscoveryStore()
      expect(eventListeners.has('vorp:connection-recover')).toBe(true)
    })

    test('wake listener is registered in Wails mode', () => {
      mockIsWailsMode = true
      const _store = useDiscoveryStore()
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      expect(wakeListeners.size).toBeGreaterThan(0)
    })
  })

  describe('wake event handling', () => {
    test('wake event with cluster selected triggers reconnect', async () => {
      const unsubscribe = vi.fn()
      mockClient.watchKubernetesApiDiscovery.mockReturnValue(unsubscribe)

      const store = useDiscoveryStore()

      // Subscribe to cluster
      await store.subscribeToCluster('cluster-1')
      expect(store.currentClusterId).toBe('cluster-1')

      mockClient.watchKubernetesApiDiscovery.mockClear()

      // Dispatch wake event
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      const listener = Array.from(wakeListeners)[0]

      listener(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))

      // Flush trailing microtasks. doSubscribe itself is synchronous;
      // subscribeToCluster is still declared async.
      await Promise.resolve()
      await Promise.resolve()

      // Should have called watchKubernetesApiDiscovery (reconnect)
      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledWith(
        expect.objectContaining({ clusterId: 'cluster-1' }),
        expect.any(Function),
        expect.any(Function)
      )
    })

    test('wake event with no cluster is no-op', async () => {
      mockClient.watchKubernetesApiDiscovery.mockReturnValue(() => {})

      const store = useDiscoveryStore()

      // Don't subscribe to any cluster
      expect(store.currentClusterId).toBeNull()

      mockClient.watchKubernetesApiDiscovery.mockClear()

      // Dispatch wake event
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      const listener = Array.from(wakeListeners)[0]

      listener(new CustomEvent('vorp:connection-recover'))

      // Should NOT call watchKubernetesApiDiscovery
      expect(mockClient.watchKubernetesApiDiscovery).not.toHaveBeenCalled()
    })

    test('resets retry count on wake event', async () => {
      mockClient.watchKubernetesApiDiscovery.mockReturnValue(() => {})

      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      // Set retry count to simulate prior failures
      store.retryCount = 3

      // Dispatch wake event
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      const listener = Array.from(wakeListeners)[0]

      listener(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))

      // Retry count should be reset to 0
      expect(store.retryCount).toBe(0)
    })

    test('reconnects to currently selected cluster on wake', async () => {
      mockClient.watchKubernetesApiDiscovery.mockReturnValue(() => {})

      const store = useDiscoveryStore()

      // Subscribe to cluster-1
      await store.subscribeToCluster('cluster-1')

      // Switch to cluster-2
      await store.subscribeToCluster('cluster-2')
      expect(store.currentClusterId).toBe('cluster-2')

      mockClient.watchKubernetesApiDiscovery.mockClear()

      // Dispatch wake event
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      const listener = Array.from(wakeListeners)[0]

      listener(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))

      // Flush trailing microtasks. doSubscribe itself is synchronous;
      // subscribeToCluster is still declared async.
      await Promise.resolve()
      await Promise.resolve()

      // Should reconnect to cluster-2 (current one)
      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledWith(
        expect.objectContaining({ clusterId: 'cluster-2' }),
        expect.any(Function),
        expect.any(Function)
      )
    })
  })

  /**
   * Subscription handle ownership.
   *
   * `doSubscribe` used to `await Promise.resolve(unsubscribe())` between reading
   * the handle and writing the new one. The awaited value was always
   * `undefined` (the adapter contract types the handle `() => void` and both
   * implementations swallow the Stop promise), so it bought no ordering — only
   * a scheduler yield. Two concurrent callers each blind-wrote the field and
   * the one that resumed second stranded the other's live stream: 1169 streams
   * opened against 1167 closed over 26h, with the orphans running to process
   * exit.
   */
  describe('subscription handle ownership', () => {
    test('concurrent resubscribes never strand a live stream', async () => {
      const opened: ReturnType<typeof vi.fn>[] = []
      mockClient.watchKubernetesApiDiscovery.mockImplementation(() => {
        const stop = vi.fn()
        opened.push(stop)
        return stop
      })

      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      // Two fire-and-forget resubscribes that both observe the same live
      // handle — the production shape (reconnect timer racing a recover event).
      store.retryNow()
      store.retryNow()
      await Promise.resolve()
      await Promise.resolve()

      store.unsubscribeFromCluster()

      // Every stream opened must have been closed. Before the fix the middle
      // one never was: its handle was overwritten by the caller that resumed
      // second, and nothing else in the store held a reference to it.
      expect(opened.length).toBeGreaterThan(1)
      opened.forEach((stop, i) => {
        expect(stop, `stream #${i} was opened but never stopped`).toHaveBeenCalled()
      })
    })

    /** Mock that records every opened stream and its stream-end callback. */
    function trackStreams() {
      const opened: ReturnType<typeof vi.fn>[] = []
      const enders: ((reason: 'error' | 'closed') => void)[] = []
      mockClient.watchKubernetesApiDiscovery.mockImplementation(
        (_req: unknown, _cb: unknown, onEnd: (reason: 'error' | 'closed') => void) => {
          const stop = vi.fn()
          opened.push(stop)
          enders.push(onEnd)
          return stop
        }
      )
      return { opened, enders }
    }

    test('a stream end from a superseded generation is ignored', async () => {
      const { opened, enders } = trackStreams()

      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')
      store.retryNow()
      await Promise.resolve()
      await Promise.resolve()
      expect(opened).toHaveLength(2)

      // The FIRST stream reports its end late — e.g. the adapter's 70s activity
      // timeout expiring for a subscription the store already replaced.
      enders[0]('closed')

      // It must not touch the live stream. Without the generation binding the
      // callback nulls whatever handle is current, which is how a live stream
      // ended up with no reference to it.
      expect(opened[1], 'a stale stream end tore down the live stream').not.toHaveBeenCalled()
    })

    test('a stream end from the current generation releases its own handle', async () => {
      const { opened, enders } = trackStreams()

      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')
      expect(opened).toHaveLength(1)

      enders[0]('closed')

      // Must be CALLED, not merely dropped. 'closed' can be the adapter's
      // client-side activity timeout rather than a real backend close, so
      // nulling the field without stopping the stream orphans a live one.
      expect(opened[0], 'handle was dropped without stopping the stream').toHaveBeenCalled()
    })
  })

  // The no-op guard. A recover event that arrives while the stream
  // is demonstrably alive must not tear anything down; that teardown is what
  // turned 15 spurious wake events into 15 subscription cycles.
  describe('no-op guard on stream freshness', () => {
    async function subscribedStore() {
      mockClient.watchKubernetesApiDiscovery.mockReturnValue(() => {})
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')
      mockClient.watchKubernetesApiDiscovery.mockClear()
      return store
    }

    function fireRecover(reason: ConnectionRecoverReason = 'visible') {
      const listener = Array.from(eventListeners.get('vorp:connection-recover')!)[0]
      listener(new CustomEvent('vorp:connection-recover', { detail: { reason } }))
    }

    test('skips reconnect while the stream is fresh', async () => {
      await subscribedStore()

      fireRecover()
      await Promise.resolve()
      await Promise.resolve()

      expect(mockClient.watchKubernetesApiDiscovery).not.toHaveBeenCalled()
    })

    test('reconnects once the stream has gone silent past the window', async () => {
      await subscribedStore()
      goSilent()

      fireRecover()
      await Promise.resolve()
      await Promise.resolve()

      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalled()
    })

    test('reconnects on a fresh stream when the subscription is already gone', async () => {
      mockClient.watchKubernetesApiDiscovery.mockReturnValue(() => {})
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      // handleStreamEnd (3rd arg) nulls the subscription handle. With no stream
      // left there is nothing that can be "fresh", so the guard must stand aside
      // even though lastEventTime was touched moments ago.
      const endCallback = mockClient.watchKubernetesApiDiscovery.mock.calls[0][2] as (r: string) => void
      mockClient.watchKubernetesApiDiscovery.mockClear()
      endCallback('stream closed')

      fireRecover()
      await Promise.resolve()
      await Promise.resolve()

      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalled()
    })

    // See clustersStore for the smoke run this guards against: after a real
    // sleep the stream looks fresh but the cluster connections are dead.
    test('wake is never guarded, however fresh the stream looks', async () => {
      await subscribedStore()

      fireRecover('wake')
      await Promise.resolve()
      await Promise.resolve()

      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalled()
    })

    // After a session group change the live stream was opened under
    // the old groups; freshness is no reason to keep it.
    test('identity is never guarded, however fresh the stream looks', async () => {
      await subscribedStore()

      fireRecover('identity')
      await Promise.resolve()
      await Promise.resolve()

      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledWith(
        { clusterId: 'cluster-1' },
        expect.any(Function),
        expect.any(Function)
      )
    })
  })

  describe('same-cluster revalidate guard', () => {
    test('same-cluster revalidate via recover(visible) keeps status="ready"', async () => {
      const unsubscribeFn = vi.fn()
      mockClient.watchKubernetesApiDiscovery.mockReturnValue(unsubscribeFn)

      const store = useDiscoveryStore()

      // First subscribe → status will be 'loading' until snapshot arrives
      await store.subscribeToCluster('cluster-1')
      expect(store.status).toBe('loading')

      // Deliver a successful snapshot via the captured callback
      const firstCall = mockClient.watchKubernetesApiDiscovery.mock.calls[0]
      const onSnapshot = firstCall[1] as (s: unknown) => void
      onSnapshot({
        clusterId: 'cluster-1',
        resources: [],
        resourceCount: 0,
        isHeartbeat: false,
        updatedAt: new Date().toISOString(),
      })
      expect(store.status).toBe('ready')

      // Age the stream so the no-op guard lets the event through — this test is
      // about what doSubscribe does to `status`, so it must actually run.
      goSilent()

      // Simulate window-restored recovery → triggers doSubscribe(currentClusterId) directly
      const recoverListeners = eventListeners.get('vorp:connection-recover')
      expect(recoverListeners, 'recover listener registered').toBeDefined()
      recoverListeners!.forEach((listener) =>
        listener(new CustomEvent('vorp:connection-recover', { detail: { reason: 'visible', hiddenMs: 900_000 } }))
      )

      // Flush trailing microtasks. doSubscribe is synchronous, so
      // there is nothing left to await inside it — this only settles the
      // surrounding async plumbing. DO NOT use vi.runAllTimersAsync() here:
      // doSubscribe calls startHeartbeat(), which registers a recurring 30s
      // setInterval, and runAllTimersAsync would loop forever on it.
      await Promise.resolve()
      await Promise.resolve()

      // CRITICAL ASSERTION: status must NOT have flipped to 'loading'
      expect(store.status).toBe('ready')
    })

    test('initial subscribe still flips status="idle" → "loading"', async () => {
      mockClient.watchKubernetesApiDiscovery.mockReturnValue(vi.fn())

      const store = useDiscoveryStore()
      expect(store.status).toBe('idle')

      await store.subscribeToCluster('cluster-1')

      // Snapshot has NOT been delivered yet → status must be 'loading'
      expect(store.status).toBe('loading')
    })

    test('cluster switch still flips status to "loading" (guard does not over-broaden)', async () => {
      const unsubscribeFn1 = vi.fn()
      const unsubscribeFn2 = vi.fn()
      mockClient.watchKubernetesApiDiscovery
        .mockReturnValueOnce(unsubscribeFn1)
        .mockReturnValueOnce(unsubscribeFn2)

      const store = useDiscoveryStore()

      // Subscribe to cluster-1 and reach 'ready'
      await store.subscribeToCluster('cluster-1')
      const firstCall = mockClient.watchKubernetesApiDiscovery.mock.calls[0]
      const onSnapshot1 = firstCall[1] as (s: unknown) => void
      onSnapshot1({
        clusterId: 'cluster-1',
        resources: [],
        resourceCount: 0,
        isHeartbeat: false,
        updatedAt: new Date().toISOString(),
      })
      expect(store.status).toBe('ready')

      // Switch to cluster-2
      await store.subscribeToCluster('cluster-2')

      // CRITICAL: status must be 'loading' for the new cluster — guard must NOT
      // have prevented the flip just because old status was 'ready'.
      //
      // This assertion succeeds ONLY when BOTH parts of the fix are present:
      //   (a) the doSubscribe guard `if (!isSameClusterRevalidate)` AND
      //   (b) the `status.value = 'loading'` reset added to subscribeToCluster's
      //       reset block BEFORE `currentClusterId.value = clusterId`.
      // If (b) is missing, by the time doSubscribe runs, currentClusterId already
      // equals the new clusterId AND status is still 'ready' from the old cluster,
      // so the guard incorrectly suppresses the loading flip and this test fails.
      expect(store.status).toBe('loading')
      expect(store.currentClusterId).toBe('cluster-2')
    })

    test('error → loading transition on revalidate (guard only matches status="ready")', async () => {
      const unsubscribeFn = vi.fn()
      mockClient.watchKubernetesApiDiscovery.mockReturnValue(unsubscribeFn)

      const store = useDiscoveryStore()

      // Subscribe to cluster-1 and reach 'ready'
      await store.subscribeToCluster('cluster-1')
      const firstCall = mockClient.watchKubernetesApiDiscovery.mock.calls[0]
      const onSnapshot = firstCall[1] as (s: unknown) => void
      onSnapshot({
        clusterId: 'cluster-1',
        resources: [],
        resourceCount: 0,
        isHeartbeat: false,
        updatedAt: new Date().toISOString(),
      })
      expect(store.status).toBe('ready')

      // Simulate error state (snapshot failure, heartbeat loss, etc.)
      store.status = 'error'
      goSilent()

      // Revalidate same cluster via window-restored recovery → triggers doSubscribe
      const recoverListeners = eventListeners.get('vorp:connection-recover')
      expect(recoverListeners, 'recover listener registered').toBeDefined()
      recoverListeners!.forEach((listener) =>
        listener(new CustomEvent('vorp:connection-recover', { detail: { reason: 'visible', hiddenMs: 900_000 } }))
      )

      // Flush microtasks (see same-cluster revalidate test for why we don't use
      // vi.runAllTimersAsync() — heartbeat setInterval would loop forever).
      await Promise.resolve()
      await Promise.resolve()

      // CRITICAL: guard predicate is `status === 'ready' && ...`. From 'error',
      // guard must NOT match → status must flip to 'loading' for error recovery.
      // Prevents regression if someone broadens guard to include 'error'.
      expect(store.status).toBe('loading')
    })
  })

  describe('integration: network and recover listeners', () => {
    test('registers both network and recover listeners', () => {
      const _store = useDiscoveryStore()

      expect(eventListeners.has('vorp:network-restored')).toBe(true)
      expect(eventListeners.has('vorp:connection-recover')).toBe(true)
    })

    test('network and recover listeners are separate', () => {
      const _store = useDiscoveryStore()

      const networkListeners = eventListeners.get('vorp:network-restored')!
      const recoverListeners = eventListeners.get('vorp:connection-recover')!

      const networkListener = Array.from(networkListeners)[0]
      const recoverListener = Array.from(recoverListeners)[0]

      expect(networkListener).not.toBe(recoverListener)
    })

    // Wake and visible used to be two events with byte-identical
    // handlers, so a real wake with a backgrounded window reconnected twice.
    // One listener now serves both reasons.
    test('single listener serves both recovery reasons', () => {
      const _store = useDiscoveryStore()

      expect(eventListeners.get('vorp:connection-recover')!.size).toBe(1)
      expect(eventListeners.has('vorp:system-wake')).toBe(false)
      expect(eventListeners.has('vorp:tab-visible')).toBe(false)
    })
  })
})
