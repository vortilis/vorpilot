/**
 * clustersStore.recoverListener.test.ts - Unit tests for connection-recovery
 * event handling in the clusters store (vorp:connection-recover, reasons
 * 'wake', 'visible' and 'identity')
 *
 * Tests the synchronous recover handler:
 * - Recover event listener is registered
 * - Handler is synchronous (returns void, not Promise)
 * - stopHeartbeat() is called (heartbeat does not fire after wake)
 * - cancelRetry() is called (retryCountdown resets, pending timers cleared)
 * - retryAttempt is reset to 0
 * - doInit() is called as fire-and-forget (listClusters invoked)
 * - On doInit failure, initWithRetry() is called via .catch()
 * - forceRevalidateClusters is called fire-and-forget when available
 * - 'identity' reopens a live stream and does not re-probe
 * - cleanup() resets store state
 * - handleClusterEvent processes ADDED/MODIFIED/REMOVED/HEARTBEAT events
 *
 * The subscription-handle-ownership block: concurrent doInit
 * calls must not strand a live stream, a preempted call must not publish its
 * clusters, and handleStreamEnd must call the handle of its own generation
 * rather than dropping whatever handle happens to be current.
 */

import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import type { ClusterInfo, ClusterEvent } from '@/services/adapters/types'

// Mock the client with proper return types.
// Using vi.fn() (no implementation) avoids inferred generics that conflict
// with mockResolvedValue; defaults are set in beforeEach.
let mockIsWailsMode = true
const mockClient = {
  listClusters: vi.fn(),
  watchClusters: vi.fn(),
  forceRevalidateClusters: vi.fn(),
}

vi.mock('@/services/scoutClient', () => ({
  get isWailsMode() { return mockIsWailsMode },
  useScoutClient: () => mockClient,
}))

vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({
    reportSubscribe: vi.fn(),
    reportEvent: vi.fn(),
    confirmUnsubscribe: vi.fn(),
  }),
}))

import { useClustersStore } from '../clustersStore'

/** Flush one microtask tick so resolved promises execute */
function tick(): Promise<void> {
  return new Promise<void>(resolve => { queueMicrotask(resolve) })
}

/** Helper: create a minimal ClusterInfo for testing */
function makeCluster(context: string, status: ClusterInfo['status'] = 'CLUSTER_STATUS_HEALTHY'): ClusterInfo {
  return { name: context, server: `https://${context}:6443`, context, status }
}

describe('clustersStore — wake event listener', () => {
  const eventListeners: Map<string, Set<EventListener>> = new Map()

  beforeEach(() => {
    vi.useFakeTimers()
    mockIsWailsMode = true

    // Reset mocks and set defaults
    mockClient.listClusters.mockReset()
    mockClient.listClusters.mockResolvedValue([])
    mockClient.watchClusters.mockReset()
    mockClient.watchClusters.mockReturnValue(() => {})
    mockClient.forceRevalidateClusters.mockReset()
    mockClient.forceRevalidateClusters.mockResolvedValue(undefined)

    eventListeners.clear()

    // Mock window event listeners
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
   * lets a recover event through. setSystemTime, not advanceTimersByTime:
   * a silent stream means the wall clock moved while no events arrived, and
   * advancing the timer queue would trip the heartbeat watchdog instead.
   */
  function goSilent() {
    vi.setSystemTime(Date.now() + 90_000)
  }

  /** Helper: get the single wake listener from the event map */
  function getWakeListener(): EventListener {
    const wakeListeners = eventListeners.get('vorp:connection-recover')!
    expect(wakeListeners.size).toBe(1)
    return Array.from(wakeListeners)[0]
  }

  /**
   * Helper: capture the handleClusterEvent callback from watchClusters mock.
   * watchClusters is called as: watchClusters(handleClusterEvent, handleStreamEnd)
   */
  function getCapturedEventHandler(): (event: ClusterEvent) => void {
    const calls = mockClient.watchClusters.mock.calls
    expect(calls.length).toBeGreaterThan(0)
    return calls[calls.length - 1][0] as (event: ClusterEvent) => void
  }

  describe('setup', () => {
    test('registers wake listener on store creation', () => {
      useClustersStore()
      expect(eventListeners.has('vorp:connection-recover')).toBe(true)
    })

    test('listener exists in Wails mode', () => {
      mockIsWailsMode = true
      useClustersStore()
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      expect(wakeListeners.size).toBeGreaterThan(0)
    })
  })

  describe('synchronous handler', () => {
    test('wake handler returns void, not a Promise', () => {
      useClustersStore()
      const listener = getWakeListener()

      const result = listener(new CustomEvent('vorp:connection-recover'))

      // A synchronous handler returns undefined, not a Promise
      expect(result).toBeUndefined()
    })

    test('wake handler is not an async function', () => {
      useClustersStore()
      const listener = getWakeListener()

      // Async functions return Promises; synchronous functions return undefined
      const result = listener(new CustomEvent('vorp:connection-recover'))
      expect(result).not.toBeInstanceOf(Promise)
    })
  })

  describe('stopHeartbeat is called during wake', () => {
    test('wake triggers exactly one clean reconnect cycle (no storm from old heartbeat)', async () => {
      const store = useClustersStore()

      // Initialize so that heartbeat timer starts (30s check interval, 60s timeout)
      await store.init()
      expect(store.status).toBe('live')

      // Clear mocks from init to count only wake-triggered calls
      mockClient.listClusters.mockClear()
      mockClient.listClusters.mockResolvedValue([])
      mockClient.watchClusters.mockClear()
      mockClient.watchClusters.mockReturnValue(() => {})

      // Fire wake event -- handler is synchronous, stopHeartbeat() runs before doInit()
      const listener = getWakeListener()
      listener(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))

      // Let the fire-and-forget doInit() resolve (microtask for listClusters,
      // then synchronous watchClusters + startHeartbeat)
      await tick()
      await tick()

      // Exactly one clean reconnect: 1 listClusters + 1 watchClusters
      // If the old heartbeat was still running, it could have triggered
      // scheduleReconnect() during the doInit window, causing extra calls.
      expect(mockClient.listClusters).toHaveBeenCalledTimes(1)
      expect(mockClient.watchClusters).toHaveBeenCalledTimes(1)
      expect(store.status).toBe('live')
    })
  })

  /**
   * Subscription handle ownership.
   *
   * `doInit` released `unsubscribe`, awaited listClusters, then wrote the new
   * handle unconditionally. Two concurrent callers each wrote the field and
   * whoever resumed second stranded the other's live stream with no reference to
   * it left in the store. Separately, `handleStreamEnd` did `unsubscribe = null`
   * without calling the handle, leaking two EventsOn registrations and a dead
   * subId that the 5-minute heartbeat then refreshed forever.
   */
  describe('subscription handle ownership', () => {
    /** A promise whose resolution this test controls, to order the two racers. */
    function deferred<T>() {
      let resolve!: (value: T) => void
      const promise = new Promise<T>((r) => { resolve = r })
      return { promise, resolve }
    }

    /** Mock that records every opened stream and its stream-end callback. */
    function trackStreams() {
      const opened: ReturnType<typeof vi.fn>[] = []
      const enders: ((reason: 'error' | 'closed') => void)[] = []
      mockClient.watchClusters.mockImplementation(
        (_cb: unknown, onEnd: (reason: 'error' | 'closed') => void) => {
          const stop = vi.fn()
          opened.push(stop)
          enders.push(onEnd)
          return stop
        }
      )
      return { opened, enders }
    }

    test('concurrent doInit calls never strand a live stream', async () => {
      const { opened } = trackStreams()

      const store = useClustersStore()
      await store.init()
      expect(opened).toHaveLength(1)

      // Two fire-and-forget reconnects that interleave on the listClusters await
      // — the production shape (a manual retry racing a wake-driven reconnect).
      // Resolved B-then-A so the LATE caller is the preempted one: that is the
      // ordering in which the blind write used to overwrite a live handle.
      const dA = deferred<ClusterInfo[]>()
      const dB = deferred<ClusterInfo[]>()
      mockClient.listClusters
        .mockReturnValueOnce(dA.promise)
        .mockReturnValueOnce(dB.promise)

      store.retryNow()
      store.retryNow()

      dB.resolve([])
      await tick()
      await tick()
      dA.resolve([])
      await tick()
      await tick()

      store.cleanup()

      // Every stream opened must have been closed. Before the fix the middle one
      // never was: its handle was overwritten by the caller that resumed second.
      expect(opened.length).toBeGreaterThan(1)
      opened.forEach((stop, i) => {
        expect(stop, `stream #${i} was opened but never stopped`).toHaveBeenCalled()
      })
    })

    test('a preempted doInit does not publish its clusters', async () => {
      trackStreams()

      const store = useClustersStore()
      await store.init()

      const dA = deferred<ClusterInfo[]>()
      const dB = deferred<ClusterInfo[]>()
      mockClient.listClusters
        .mockReturnValueOnce(dA.promise)
        .mockReturnValueOnce(dB.promise)

      store.retryNow()
      store.retryNow()

      dB.resolve([makeCluster('from-preemptor')])
      await tick()
      await tick()
      dA.resolve([makeCluster('from-preempted')])
      await tick()
      await tick()

      // The preempted call's data is fresh but no longer its to publish — the
      // preemptor owns the stream that will keep this list in sync, so letting
      // the loser write last would desync the list from its stream.
      expect(store.clusters.map((c) => c.context)).toEqual(['from-preemptor'])
    })

    test('a stream end from a superseded generation is ignored', async () => {
      const { opened, enders } = trackStreams()

      const store = useClustersStore()
      await store.init()
      store.retryNow()
      await tick()
      await tick()
      expect(opened).toHaveLength(2)

      // The FIRST stream reports its end late, after the store already replaced
      // it. Without the generation binding the callback tears down whatever
      // handle is current — which is how a live stream lost its only reference.
      enders[0]('closed')

      expect(opened[1], 'a stale stream end tore down the live stream').not.toHaveBeenCalled()
    })

    test('a stream end from the current generation calls its own handle', async () => {
      const { opened, enders } = trackStreams()

      const store = useClustersStore()
      await store.init()
      expect(opened).toHaveLength(1)

      enders[0]('error')

      // Must be CALLED, not merely dropped. The handle is not just a reference:
      // it runs cancelEvent/cancelError, deletes the callback entry, and — the
      // part that grows without bound — unregisters the subId that the heartbeat
      // would otherwise keep shipping to the backend for the rest of the process.
      expect(opened[0], 'handle was dropped without stopping the stream').toHaveBeenCalled()
    })
  })

  // The no-op guard. Scoped to reason 'visible': a window coming
  // back from the background is routine, and WatchClusters is chatty enough
  // that a live stream keeps the guard armed. 'wake' is never guarded — see the
  // dedicated test below for why.
  describe('no-op guard on stream freshness', () => {
    function fireVisible() {
      getWakeListener()(
        new CustomEvent('vorp:connection-recover', { detail: { reason: 'visible', hiddenMs: 900_000 } })
      )
    }

    test('skips the whole handler while the stream is fresh', async () => {
      const store = useClustersStore()
      await store.init()
      expect(store.status).toBe('live')

      mockClient.listClusters.mockClear()
      mockClient.watchClusters.mockClear()

      fireVisible()
      await tick()
      await tick()

      expect(mockClient.listClusters).not.toHaveBeenCalled()
      expect(mockClient.watchClusters).not.toHaveBeenCalled()
    })

    test('reconnects once the stream has gone silent past the window', async () => {
      const store = useClustersStore()
      await store.init()

      mockClient.listClusters.mockClear()
      mockClient.listClusters.mockResolvedValue([])
      mockClient.watchClusters.mockClear()
      mockClient.watchClusters.mockReturnValue(() => {})
      goSilent()

      fireVisible()
      await tick()
      await tick()

      expect(mockClient.listClusters).toHaveBeenCalledTimes(1)
    })

    test('a delivered cluster event re-arms the guard', async () => {
      const store = useClustersStore()
      await store.init()

      const emit = getCapturedEventHandler()
      mockClient.listClusters.mockClear()
      mockClient.watchClusters.mockClear()

      // Stream falls silent past the window, then a HEARTBEAT arrives.
      goSilent()
      emit({ action: 'HEARTBEAT' } as ClusterEvent)

      fireVisible()
      await tick()
      await tick()

      expect(mockClient.listClusters).not.toHaveBeenCalled()
    })

    test('reconnects on a fresh stream when no subscription is live', () => {
      // No init() — `unsubscribe` is null, so freshness is moot and the guard
      // must stand aside. This is also the state left behind by handleStreamEnd.
      const store = useClustersStore()
      mockClient.listClusters.mockClear()

      fireVisible()

      expect(mockClient.listClusters).toHaveBeenCalled()
      expect(store.status).not.toBe('live')
    })

    /**
     * Regression for the smoke run on a real 10-minute sleep: a validation pass
     * that spanned the sleep flushed "cluster still unhealthy" events 830ms
     * before the wake tick, so the stream looked fresh and the guard suppressed
     * the reconnect entirely — clusters stayed red for about a minute. Stream
     * liveness says nothing about cluster reachability after a sleep, so 'wake'
     * must never be guarded.
     */
    test('wake is never guarded, however fresh the stream looks', async () => {
      const store = useClustersStore()
      await store.init()

      const emit = getCapturedEventHandler()
      mockClient.listClusters.mockClear()
      mockClient.listClusters.mockResolvedValue([])
      mockClient.watchClusters.mockClear()
      mockClient.watchClusters.mockReturnValue(() => {})

      // The burst of unhealthy notifications that arrives right after resume.
      emit({ action: 'HEARTBEAT' } as ClusterEvent)

      getWakeListener()(
        new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake', driftMs: 610_324 } })
      )
      await tick()
      await tick()

      expect(mockClient.listClusters).toHaveBeenCalledTimes(1)
    })

    /**
     * An extension dispatches 'identity' when the user's groups
     * change. A live WatchClusters stream is exactly the problem then: Scout
     * filtered it by the old groups when it opened, so freshness must not
     * suppress the reopen.
     */
    test('identity is never guarded, however fresh the stream looks', async () => {
      const store = useClustersStore()
      await store.init()
      expect(store.status).toBe('live')

      mockClient.listClusters.mockClear()
      mockClient.listClusters.mockResolvedValue([])
      mockClient.watchClusters.mockClear()
      mockClient.watchClusters.mockReturnValue(() => {})

      getWakeListener()(new CustomEvent('vorp:connection-recover', { detail: { reason: 'identity' } }))
      await tick()
      await tick()

      expect(mockClient.listClusters).toHaveBeenCalledTimes(1)
      expect(mockClient.watchClusters).toHaveBeenCalledTimes(1)
    })
  })

  describe('cancelRetry is called during wake', () => {
    test('retryCountdown is reset to 0 after wake event', async () => {
      const store = useClustersStore()

      // Make init fail to enter retry loop (which sets retryCountdown)
      mockClient.listClusters.mockRejectedValue(new Error('fail'))
      store.initWithRetry()

      // Let first attempt fail and retry backoff start
      await tick()
      await tick()

      // retryAttempt should be 1 after first failure
      expect(store.retryAttempt).toBe(1)

      // Advance time a bit (countdown ticks every second)
      vi.advanceTimersByTime(500)

      // Now fire wake -- should cancel pending retry
      mockClient.listClusters.mockResolvedValue([])
      const listener = getWakeListener()
      listener(new CustomEvent('vorp:connection-recover'))

      // retryAttempt should be reset by the wake handler
      expect(store.retryAttempt).toBe(0)
    })
  })

  /**
   * The retry chain after the backoff stopped being a promise
   * awaited inside `while (true)`.
   *
   * ⚠️ Read what these do and do not prove. Two of them go red against the
   * previous store — but for the STRUCTURE, not for the defect: the old loop
   * resumed through a microtask that `advanceTimersByTime` does not flush, and
   * its double-entry produced a different call count. Neither failure is the
   * hang.
   *
   * The hang itself is not unit-observable, and the test aimed straight at it
   * ("cancelRetry during backoff prevents the scheduled attempt") passes on both
   * versions: "suspended on a promise nothing can resolve" and "cancelled
   * cleanly" look identical from outside — no attempt follows either way. That
   * is also precisely why the defect was harmless in production.
   *
   * So these pin the retry behaviour through the restructure — chain continues,
   * chain does not double, cancel stops it — and the correctness argument for
   * the change rests on the shape of the code, not on a red test.
   */
  describe('retry chain', () => {
    test('a failed attempt schedules the next one after the backoff delay', async () => {
      const store = useClustersStore()
      mockClient.listClusters.mockRejectedValue(new Error('connection refused'))

      store.initWithRetry()
      await tick()
      await tick()

      expect(mockClient.listClusters).toHaveBeenCalledTimes(1)
      expect(store.retryAttempt).toBe(1)

      // First backoff is RETRY_CONFIG.initialDelay — 1s.
      vi.advanceTimersByTime(999)
      expect(mockClient.listClusters).toHaveBeenCalledTimes(1)
      vi.advanceTimersByTime(1)
      expect(mockClient.listClusters).toHaveBeenCalledTimes(2)
    })

    test('cancelRetry during backoff prevents the scheduled attempt', async () => {
      const store = useClustersStore()
      mockClient.listClusters.mockRejectedValue(new Error('connection refused'))

      store.initWithRetry()
      await tick()
      await tick()
      expect(mockClient.listClusters).toHaveBeenCalledTimes(1)

      // cleanup() is the one public caller that cancels WITHOUT restarting
      // initialization — the case where the old loop hung.
      store.cleanup()

      vi.advanceTimersByTime(60_000)
      expect(mockClient.listClusters).toHaveBeenCalledTimes(1)
    })

    test('two concurrent initWithRetry calls leave a single retry chain', async () => {
      const store = useClustersStore()
      mockClient.listClusters.mockRejectedValue(new Error('connection refused'))

      store.initWithRetry()
      store.initWithRetry()
      await tick()
      await tick()
      await tick()

      // Both attempts ran and both failed, so the backoff is attempt 2 — 2s.
      expect(mockClient.listClusters).toHaveBeenCalledTimes(2)
      expect(store.retryAttempt).toBe(2)

      vi.advanceTimersByTime(2100)

      // Exactly one more. Two surviving chains would have made it four.
      expect(mockClient.listClusters).toHaveBeenCalledTimes(3)
    })
  })

  describe('retry state reset', () => {
    test('resets retryAttempt to 0 on wake event', () => {
      const store = useClustersStore()

      // Simulate prior retries
      store.retryAttempt = 3
      expect(store.retryAttempt).toBe(3)

      const listener = getWakeListener()
      listener(new CustomEvent('vorp:connection-recover'))

      expect(store.retryAttempt).toBe(0)
    })
  })

  describe('doInit fire-and-forget', () => {
    test('calls listClusters (doInit entry point) on wake', async () => {
      useClustersStore()

      mockClient.listClusters.mockClear()
      mockClient.listClusters.mockResolvedValue([])

      const listener = getWakeListener()
      listener(new CustomEvent('vorp:connection-recover'))

      // doInit() is fire-and-forget, so listClusters is called asynchronously.
      // Flush microtasks to allow the promise chain to execute.
      await tick()

      expect(mockClient.listClusters).toHaveBeenCalled()
    })

    test('calls watchClusters after successful doInit', async () => {
      useClustersStore()

      mockClient.listClusters.mockResolvedValue([])
      mockClient.watchClusters.mockClear()
      mockClient.watchClusters.mockReturnValue(() => {})

      const listener = getWakeListener()
      listener(new CustomEvent('vorp:connection-recover'))

      // Let doInit() resolve
      await tick()
      await tick()

      expect(mockClient.watchClusters).toHaveBeenCalled()
    })

    test('on doInit failure, initWithRetry is invoked via .catch()', async () => {
      useClustersStore()

      // Make doInit fail
      mockClient.listClusters.mockRejectedValue(new Error('connection refused'))

      const listener = getWakeListener()
      listener(new CustomEvent('vorp:connection-recover'))

      // Let the doInit() promise reject and .catch() fire
      await tick()
      await tick()

      // initWithRetry() resets retryAttempt to 0 and calls doInit() again.
      // The second doInit call proves initWithRetry was entered.
      // listClusters is called once by the original doInit (failed),
      // then again by initWithRetry's first loop iteration.
      expect(mockClient.listClusters).toHaveBeenCalledTimes(2)
    })

    test('on doInit failure, store enters retry loop', async () => {
      const store = useClustersStore()

      // First call fails, second call also fails to trigger retry increment
      mockClient.listClusters
        .mockRejectedValueOnce(new Error('wake reconnect failed'))
        .mockRejectedValueOnce(new Error('retry also failed'))

      const listener = getWakeListener()
      listener(new CustomEvent('vorp:connection-recover'))

      // Let the fire-and-forget doInit reject, then .catch -> initWithRetry
      await tick()
      await tick()
      await tick()

      // After initWithRetry's first attempt also fails, retryAttempt increments
      expect(store.retryAttempt).toBeGreaterThan(0)
    })
  })

  /**
   * The wake-time revalidate was once removed on the argument that Scout's
   * periodic healthcheck re-syncs status organically. It does — measured 43s
   * after a real wake, against 226ms for the validation itself, with
   * namespaces and pods unable to resubscribe for that whole window (they are
   * gated on cluster health). The removal was right while this handler fired
   * every ~30s on false wakes; now a wake means one per sleep, so the
   * revalidate is back.
   */
  describe('forceRevalidateClusters on recovery', () => {
    test('wake asks Scout to re-probe, after the watch is back up', async () => {
      const store = useClustersStore()
      await store.init()
      mockClient.forceRevalidateClusters.mockClear()
      mockClient.listClusters.mockResolvedValue([])
      mockClient.watchClusters.mockReturnValue(() => {})

      getWakeListener()(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))

      // Not before doInit resolves — a re-probe fired at a torn-down watch
      // would deliver its MODIFIED events to nobody.
      expect(mockClient.forceRevalidateClusters).not.toHaveBeenCalled()

      await tick()
      await tick()

      expect(mockClient.forceRevalidateClusters).toHaveBeenCalled()
    })

    // The hub is shared: a browser's wake reopens this page's streams and must
    // not make Scout re-check every cluster for everybody.
    test('a wake in a browser reopens the watch and re-probes nothing', async () => {
      mockIsWailsMode = false
      const store = useClustersStore()
      store.setOpenClusterSource(() => 'ctx-open')
      await store.init()
      mockClient.forceRevalidateClusters.mockClear()
      mockClient.watchClusters.mockClear()

      getWakeListener()(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))
      await tick()
      await tick()

      expect(mockClient.watchClusters).toHaveBeenCalledTimes(1)
      expect(mockClient.forceRevalidateClusters).not.toHaveBeenCalled()
    })

    // The all-clusters request folds into the pass that spanned the
    // sleep while it holds Scout's gate; the open cluster also takes the
    // gate-free single-cluster route.
    test('wake also revalidates the open cluster on its own', async () => {
      const store = useClustersStore()
      store.setOpenClusterSource(() => 'ctx-open')
      await store.init()
      mockClient.forceRevalidateClusters.mockClear()

      getWakeListener()(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))
      expect(mockClient.forceRevalidateClusters).not.toHaveBeenCalled()
      await tick()
      await tick()

      expect(mockClient.forceRevalidateClusters.mock.calls).toEqual([[''], ['ctx-open']])
    })

    test('wake without an open cluster sends only the all-clusters request', async () => {
      const store = useClustersStore()
      store.setOpenClusterSource(() => null)
      await store.init()
      mockClient.forceRevalidateClusters.mockClear()

      getWakeListener()(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))
      await tick()
      await tick()

      expect(mockClient.forceRevalidateClusters.mock.calls).toEqual([['']])
    })

    test('visible does not re-probe', async () => {
      const store = useClustersStore()
      store.setOpenClusterSource(() => 'ctx-open')
      await store.init()
      mockClient.forceRevalidateClusters.mockClear()
      mockClient.listClusters.mockResolvedValue([])
      mockClient.watchClusters.mockReturnValue(() => {})
      goSilent()

      getWakeListener()(
        new CustomEvent('vorp:connection-recover', { detail: { reason: 'visible', hiddenMs: 900_000 } })
      )
      await tick()
      await tick()

      // A window returning from the background is routine; a full validation
      // pass across every cluster is not a routine cost.
      expect(mockClient.forceRevalidateClusters).not.toHaveBeenCalled()
    })

    // A group change alters what the viewer may see, not whether
    // the clusters are reachable; the reopened watch is all it needs.
    test('identity does not re-probe', async () => {
      const store = useClustersStore()
      store.setOpenClusterSource(() => 'ctx-open')
      await store.init()
      mockClient.forceRevalidateClusters.mockClear()
      mockClient.listClusters.mockResolvedValue([])
      mockClient.watchClusters.mockReturnValue(() => {})

      getWakeListener()(new CustomEvent('vorp:connection-recover', { detail: { reason: 'identity' } }))
      await tick()
      await tick()

      expect(mockClient.forceRevalidateClusters).not.toHaveBeenCalled()
    })
  })

  describe('cleanup', () => {
    test('cleanup resets store to idle state', async () => {
      const store = useClustersStore()
      await store.init()
      expect(store.status).toBe('live')

      store.cleanup()

      expect(store.status).toBe('idle')
    })

    test('cleanup calls unsubscribe when subscription exists', async () => {
      const unsubscribeFn = vi.fn()
      mockClient.watchClusters.mockReturnValue(unsubscribeFn)

      const store = useClustersStore()
      await store.init()

      store.cleanup()

      expect(unsubscribeFn).toHaveBeenCalled()
    })

    test('cleanup is safe to call without prior init', () => {
      const store = useClustersStore()

      expect(() => store.cleanup()).not.toThrow()
      expect(store.status).toBe('idle')
    })
  })

  describe('handleClusterEvent (captured from watchClusters)', () => {
    test('ADDED event adds cluster to list', async () => {
      const store = useClustersStore()
      await store.init()

      const handler = getCapturedEventHandler()
      handler({
        action: 'ADDED',
        cluster: makeCluster('new-cluster'),
      })

      expect(store.clusters).toHaveLength(1)
      expect(store.clusters[0].context).toBe('new-cluster')
    })

    test('ADDED event does not duplicate existing cluster', async () => {
      const store = useClustersStore()
      mockClient.listClusters.mockResolvedValue([makeCluster('existing')])
      await store.init()

      const handler = getCapturedEventHandler()
      handler({
        action: 'ADDED',
        cluster: makeCluster('existing'),
      })

      expect(store.clusters).toHaveLength(1)
    })

    test('MODIFIED event updates existing cluster', async () => {
      const store = useClustersStore()
      mockClient.listClusters.mockResolvedValue([makeCluster('cluster-1')])
      await store.init()

      const handler = getCapturedEventHandler()
      handler({
        action: 'MODIFIED',
        cluster: makeCluster('cluster-1', 'CLUSTER_STATUS_UNHEALTHY'),
      })

      expect(store.clusters[0].status).toBe('CLUSTER_STATUS_UNHEALTHY')
    })

    test('REMOVED event removes cluster from list', async () => {
      const store = useClustersStore()
      mockClient.listClusters.mockResolvedValue([
        makeCluster('cluster-1'),
        makeCluster('cluster-2'),
      ])
      await store.init()
      expect(store.clusters).toHaveLength(2)

      const handler = getCapturedEventHandler()
      handler({
        action: 'REMOVED',
        cluster: makeCluster('cluster-1'),
      })

      expect(store.clusters).toHaveLength(1)
      expect(store.clusters[0].context).toBe('cluster-2')
    })

    test('HEARTBEAT event does not modify clusters', async () => {
      const store = useClustersStore()
      mockClient.listClusters.mockResolvedValue([makeCluster('cluster-1')])
      await store.init()

      const handler = getCapturedEventHandler()
      handler({ action: 'HEARTBEAT' } as ClusterEvent)

      expect(store.clusters).toHaveLength(1)
      expect(store.clusters[0].context).toBe('cluster-1')
    })
  })

  describe('integration', () => {
    test('has wake listener alongside initialization', () => {
      const store = useClustersStore()

      // Both should exist
      expect(eventListeners.has('vorp:connection-recover')).toBe(true)
      expect(store).toBeDefined()
    })

    test('listener remains after store initialization', () => {
      mockClient.listClusters.mockResolvedValue([])
      mockClient.watchClusters.mockReturnValue(() => {})

      const store = useClustersStore()

      // Initialize store
      store.init() // Non-blocking init

      // Listener should still be registered
      const wakeListeners = eventListeners.get('vorp:connection-recover')!
      expect(wakeListeners.size).toBe(1)
    })

    test('registers both network-restored and vorp:connection-recover listeners', () => {
      useClustersStore()

      expect(eventListeners.has('vorp:network-restored')).toBe(true)
      expect(eventListeners.has('vorp:connection-recover')).toBe(true)
    })

    test('network and wake listeners are separate functions', () => {
      useClustersStore()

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
