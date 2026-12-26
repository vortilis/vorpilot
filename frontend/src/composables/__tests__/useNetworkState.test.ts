/**
 * useNetworkState.test.ts - Unit tests for network state and sleep/wake detection
 *
 * Tests:
 * - Online/offline event handling
 * - Event dispatching for network restoration
 * - Lifecycle hooks registration and cleanup
 * - Wake detection by timer drift, on Desktop and in a browser
 */

import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'

// Mock Vue lifecycle hooks
const mountedCallbacks: (() => void)[] = []
const unmountedCallbacks: (() => void)[] = []

// Partial mock: override ref/onMounted/onUnmounted, keep everything else
// (shallowRef etc. needed by transitive imports such as runtimeConfig -> scoutClient).
vi.mock('vue', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue')>()
  return {
    ...actual,
    ref: (val: unknown) => ({ value: val }),
    onMounted: (cb: () => void) => mountedCallbacks.push(cb),
    onUnmounted: (cb: () => void) => unmountedCallbacks.push(cb),
  }
})

// A live getter, not a Proxy: a Proxy object is always truthy and could not
// express the browser branch.
let mockIsWailsMode = true
vi.mock('@/services/scoutClient', () => ({
  get isWailsMode() { return mockIsWailsMode },
}))

import { useNetworkState } from '../useNetworkState'
import { useSubscriptionLifecycle, __resetSubscriptionLifecycleForTests } from '../useSubscriptionLifecycle'

// Mirrors CLOCK_TICK_MS (useSubscriptionLifecycle) / WAKE_THRESHOLD_MS.
const TICK_MS = 5_000
const THRESHOLD_MS = 120_000

describe('useNetworkState', () => {
  const eventListeners: Map<string, Set<EventListener>> = new Map()
  let dispatchedEvents: CustomEvent[] = []

  beforeEach(() => {
    vi.useFakeTimers()
    __resetSubscriptionLifecycleForTests() // after the fake timers: the clock must start on them
    mockIsWailsMode = true
    mountedCallbacks.length = 0
    unmountedCallbacks.length = 0
    eventListeners.clear()
    dispatchedEvents = []

    // Mock window event listeners
    vi.spyOn(window, 'addEventListener').mockImplementation((event, listener) => {
      if (!eventListeners.has(event)) {
        eventListeners.set(event, new Set())
      }
      eventListeners.get(event)!.add(listener as EventListener)
    })

    vi.spyOn(window, 'removeEventListener').mockImplementation((event, listener) => {
      if (eventListeners.has(event)) {
        eventListeners.get(event)!.delete(listener as EventListener)
      }
    })

    vi.spyOn(window, 'dispatchEvent').mockImplementation((event) => {
      if (event instanceof CustomEvent) {
        dispatchedEvents.push(event)
      }
      return true
    })
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
    mountedCallbacks.length = 0
    unmountedCallbacks.length = 0
  })

  describe('initialization', () => {
    test('returns isOnline ref initialized to navigator.onLine', () => {
      const { isOnline } = useNetworkState()
      expect(isOnline.value).toBe(navigator.onLine)
    })

    test('registers online/offline listeners on mount', () => {
      const { } = useNetworkState()
      expect(mountedCallbacks).toHaveLength(1)

      mountedCallbacks[0]()

      expect(window.addEventListener).toHaveBeenCalledWith('online', expect.any(Function))
      expect(window.addEventListener).toHaveBeenCalledWith('offline', expect.any(Function))
    })

    test('removes listeners on unmount', () => {
      const { } = useNetworkState()
      mountedCallbacks[0]()
      unmountedCallbacks[0]()

      expect(window.removeEventListener).toHaveBeenCalledWith('online', expect.any(Function))
      expect(window.removeEventListener).toHaveBeenCalledWith('offline', expect.any(Function))
    })

    test('registers both onMounted and onUnmounted hooks', () => {
      const { } = useNetworkState()
      // Both callbacks are registered during composable initialization
      expect(mountedCallbacks.length).toBe(1)
      expect(unmountedCallbacks.length).toBe(1)

      // Simulate component mount
      mountedCallbacks[0]()

      // Simulate component unmount
      unmountedCallbacks[0]()

      // Both callbacks should be callable
      expect(typeof mountedCallbacks[0]).toBe('function')
      expect(typeof unmountedCallbacks[0]).toBe('function')
    })
  })

  describe('online event', () => {
    test('sets isOnline to true when online event fires', () => {
      const { isOnline } = useNetworkState()
      expect(isOnline.value).toBe(navigator.onLine)

      mountedCallbacks[0]()

      const listeners = eventListeners.get('online')!
      const listener = Array.from(listeners)[0]

      listener(new Event('online'))

      expect(isOnline.value).toBe(true)
    })

    test('dispatches vorp:network-restored event', () => {
      const { } = useNetworkState()
      mountedCallbacks[0]()

      const listeners = eventListeners.get('online')!
      const listener = Array.from(listeners)[0]

      listener(new Event('online'))

      expect(dispatchedEvents.some((e) => e.type === 'vorp:network-restored')).toBe(true)
    })

    test('includes offlineDuration in network-restored event', () => {
      const { } = useNetworkState()
      mountedCallbacks[0]()

      // Go offline first
      const offlineListeners = eventListeners.get('offline')!
      const offlineListener = Array.from(offlineListeners)[0]
      offlineListener(new Event('offline'))

      // Advance time to simulate offline period
      vi.advanceTimersByTime(5000)

      // Go online
      const onlineListeners = eventListeners.get('online')!
      const onlineListener = Array.from(onlineListeners)[0]
      onlineListener(new Event('online'))

      const networkEvent = dispatchedEvents.find(
        (e) => e.type === 'vorp:network-restored'
      ) as CustomEvent

      expect(networkEvent).toBeDefined()
      expect(networkEvent.detail).toHaveProperty('offlineDuration')
      expect(typeof networkEvent.detail.offlineDuration).toBe('number')
      expect(networkEvent.detail.offlineDuration).toBeGreaterThanOrEqual(5000)
    })

    test('logs network restoration', () => {
      const consoleSpy = vi.spyOn(console, 'log')

      const { } = useNetworkState()
      mountedCallbacks[0]()

      const listeners = eventListeners.get('online')!
      const listener = Array.from(listeners)[0]

      listener(new Event('online'))

      expect(consoleSpy).toHaveBeenCalledWith(
        expect.stringContaining('[NetworkState] Online')
      )
    })
  })

  describe('offline event', () => {
    test('sets isOnline to false when offline event fires', () => {
      const { isOnline } = useNetworkState()
      mountedCallbacks[0]()

      const listeners = eventListeners.get('offline')!
      const listener = Array.from(listeners)[0]

      listener(new Event('offline'))

      expect(isOnline.value).toBe(false)
    })

    test('captures offline time', () => {
      const { } = useNetworkState()
      mountedCallbacks[0]()

      const listeners = eventListeners.get('offline')!
      const listener = Array.from(listeners)[0]

      listener(new Event('offline'))

      // Should have recorded offline time - verify by going online
      vi.advanceTimersByTime(1000)

      const onlineListeners = eventListeners.get('online')!
      const onlineListener = Array.from(onlineListeners)[0]

      onlineListener(new Event('online'))

      const networkEvent = dispatchedEvents.find(
        (e) => e.type === 'vorp:network-restored'
      ) as CustomEvent

      expect(networkEvent.detail.offlineDuration).toBeGreaterThanOrEqual(1000)
    })

    test('logs offline event', () => {
      const consoleSpy = vi.spyOn(console, 'log')

      const { } = useNetworkState()
      mountedCallbacks[0]()

      const listeners = eventListeners.get('offline')!
      const listener = Array.from(listeners)[0]

      listener(new Event('offline'))

      expect(consoleSpy).toHaveBeenCalledWith('[NetworkState] Offline')
    })
  })

  describe('lifecycle cleanup', () => {
    test('removes online listener on unmount', () => {
      const { } = useNetworkState()
      mountedCallbacks[0]()

      const removeEventListenerSpy = vi.spyOn(window, 'removeEventListener')
      unmountedCallbacks[0]()

      expect(removeEventListenerSpy).toHaveBeenCalledWith('online', expect.any(Function))
    })

    test('removes offline listener on unmount', () => {
      const { } = useNetworkState()
      mountedCallbacks[0]()

      const removeEventListenerSpy = vi.spyOn(window, 'removeEventListener')
      unmountedCallbacks[0]()

      expect(removeEventListenerSpy).toHaveBeenCalledWith('offline', expect.any(Function))
    })

    test('listeners are removed from both event types', () => {
      const { } = useNetworkState()
      mountedCallbacks[0]()

      const listeners = eventListeners.get('online')!
      expect(listeners.size).toBe(1)

      unmountedCallbacks[0]()

      expect(listeners.size).toBe(0)
    })
  })

  describe('integration: multiple online/offline cycles', () => {
    test('handles multiple offline->online cycles', () => {
      const { isOnline } = useNetworkState()
      mountedCallbacks[0]()

      const onlineListeners = eventListeners.get('online')!
      const offlineListeners = eventListeners.get('offline')!
      const onlineListener = Array.from(onlineListeners)[0]
      const offlineListener = Array.from(offlineListeners)[0]

      // First cycle
      offlineListener(new Event('offline'))
      expect(isOnline.value).toBe(false)

      onlineListener(new Event('online'))
      expect(isOnline.value).toBe(true)

      // Second cycle
      offlineListener(new Event('offline'))
      expect(isOnline.value).toBe(false)

      onlineListener(new Event('online'))
      expect(isOnline.value).toBe(true)

      // Should have dispatched network-restored events twice
      const networkEvents = dispatchedEvents.filter((e) => e.type === 'vorp:network-restored')
      expect(networkEvents.length).toBe(2)
    })

    test('calculates correct offlineDuration for each cycle', () => {
      const { } = useNetworkState()
      mountedCallbacks[0]()

      const onlineListeners = eventListeners.get('online')!
      const offlineListeners = eventListeners.get('offline')!
      const onlineListener = Array.from(onlineListeners)[0]
      const offlineListener = Array.from(offlineListeners)[0]

      // First offline period: 1000ms
      offlineListener(new Event('offline'))
      vi.advanceTimersByTime(1000)
      onlineListener(new Event('online'))

      dispatchedEvents = []

      // Second offline period: 3000ms
      offlineListener(new Event('offline'))
      vi.advanceTimersByTime(3000)
      onlineListener(new Event('online'))

      const networkEvent = dispatchedEvents[0] as CustomEvent
      expect(networkEvent.detail.offlineDuration).toBeGreaterThanOrEqual(3000)
      expect(networkEvent.detail.offlineDuration).toBeLessThan(4000)
    })
  })

  /**
   * The drift detector proper.
   *
   * The wall clock is driven separately from the fake timer queue, because that
   * separation IS the phenomenon under test: OS timer coalescing and sleep both
   * stall setInterval while Date.now keeps moving. `advanceWallClock` moves the
   * clock; `fireTick` releases exactly one interval callback.
   */
  describe('wake drift detection', () => {
    let mockNow = 0
    let hidden = false
    let visibilityHandler: EventListener | undefined

    function advanceWallClock(ms: number) {
      mockNow += ms
    }

    function fireTick() {
      vi.advanceTimersByTime(TICK_MS)
    }

    /** One tick that arrives `stalledMs` late, i.e. drift = stalledMs. */
    function tickAfterStall(stalledMs: number) {
      advanceWallClock(TICK_MS + stalledMs)
      fireTick()
    }

    function wakeEvents() {
      return dispatchedEvents.filter(
        (e) => e.type === 'vorp:connection-recover' && e.detail?.reason === 'wake'
      )
    }

    function recoverEvents() {
      return dispatchedEvents.filter((e) => e.type === 'vorp:connection-recover')
    }

    function setHidden(next: boolean) {
      hidden = next
      visibilityHandler?.(new Event('visibilitychange'))
    }

    function mount() {
      useNetworkState()
      mountedCallbacks[0]()
    }

    beforeEach(() => {
      mockNow = 1_700_000_000_000
      hidden = false
      visibilityHandler = undefined

      vi.spyOn(Date, 'now').mockImplementation(() => mockNow)

      Object.defineProperty(document, 'hidden', {
        configurable: true,
        get: () => hidden,
      })

      vi.spyOn(document, 'addEventListener').mockImplementation((event, listener) => {
        if (event === 'visibilitychange') visibilityHandler = listener as EventListener
      })
    })

    afterEach(() => {
      delete (document as unknown as Record<string, unknown>).hidden
    })

    test('stays silent through the measured background-occlusion storm', () => {
      mount()

      // 15 consecutive coalesced ticks of 20s — the exact shape that produced
      // 15 false wakes in 7 minutes on 0.4.24.
      for (let i = 0; i < 15; i++) tickAfterStall(20_000)

      expect(wakeEvents()).toHaveLength(0)
    })

    test('stays silent at the worst measured fast-user-switching drift', () => {
      mount()

      tickAfterStall(30_200)

      expect(wakeEvents()).toHaveLength(0)
    })

    test('stays silent just below the threshold', () => {
      mount()

      tickAfterStall(THRESHOLD_MS - 1)

      expect(wakeEvents()).toHaveLength(0)
    })

    test('dispatches once when drift clears the threshold', () => {
      mount()

      tickAfterStall(THRESHOLD_MS + 10_000)

      const events = wakeEvents()
      expect(events).toHaveLength(1)
      expect(events[0].detail).toEqual({ reason: 'wake', driftMs: THRESHOLD_MS + 10_000 })
    })

    // Guards against reintroducing a visibility gate: it was considered and
    // rejected, because it would withhold recovery from a machine that wakes
    // while the window sits in the background.
    test('dispatches even while the window is hidden', () => {
      mount()
      setHidden(true)

      tickAfterStall(THRESHOLD_MS + 10_000)

      expect(wakeEvents()).toHaveLength(1)
    })

    // No cooldown any more: back-to-back genuine wakes must both be reported.
    test('two consecutive over-threshold drifts dispatch twice', () => {
      mount()

      tickAfterStall(THRESHOLD_MS + 10_000)
      tickAfterStall(THRESHOLD_MS + 10_000)

      expect(wakeEvents()).toHaveLength(2)
    })

    test('real sleep behind a backgrounded window recovers exactly once', () => {
      mount()
      setHidden(true)

      // Machine sleeps three hours; timers are frozen throughout.
      advanceWallClock(3 * 60 * 60 * 1000)
      setHidden(false)

      // The window-restored branch fired and absorbed the freeze...
      const afterVisible = recoverEvents()
      expect(afterVisible).toHaveLength(1)
      expect(afterVisible[0].detail.reason).toBe('visible')

      // ...so the next tick sees a normal interval and adds nothing.
      tickAfterStall(0)
      expect(recoverEvents()).toHaveLength(1)
    })

    test('a spurious hidden→visible pair on resume does not swallow the wake', () => {
      mount()

      // Machine sleeps three hours with the window in the foreground, then the
      // WebView emits a brief hidden→visible pair on resume. The pair is below
      // TAB_HIDDEN_THRESHOLD_MS, so it must neither dispatch nor reset the
      // detector — otherwise nothing at all would recover.
      advanceWallClock(3 * 60 * 60 * 1000)
      setHidden(true)
      advanceWallClock(1_000)
      setHidden(false)

      expect(recoverEvents()).toHaveLength(0)

      tickAfterStall(0)

      const events = wakeEvents()
      expect(events).toHaveLength(1)
      expect(events[0].detail.driftMs).toBeGreaterThan(3 * 60 * 60 * 1000 - 1)
    })

    // The views (logs, object events, node metrics) listen to the clock alone:
    // absorbing the drift for 'wake' must not hide it from them.
    test('the visible branch does not hide the sleep from onClockSkew', () => {
      vi.spyOn(console, 'warn').mockImplementation(() => {})
      const skew = vi.fn()
      useSubscriptionLifecycle().onClockSkew(skew)
      mount()
      setHidden(true)

      advanceWallClock(3 * 60 * 60 * 1000)
      setHidden(false)
      tickAfterStall(0)

      expect(wakeEvents()).toHaveLength(0)
      expect(skew).toHaveBeenCalledTimes(1)
    })

    test('unmount stops the clock', () => {
      mount()
      expect(vi.getTimerCount()).toBe(1)

      unmountedCallbacks[0]()

      expect(vi.getTimerCount()).toBe(0)
    })

    describe('in a browser', () => {
      const SLEEP_MS = 3 * 60 * 60 * 1000

      beforeEach(() => {
        mockIsWailsMode = false
      })

      test('a sleep under a visible tab is a wake', () => {
        mount()
        tickAfterStall(SLEEP_MS)
        expect(recoverEvents().map((e) => e.detail)).toEqual([{ reason: 'wake', driftMs: SLEEP_MS }])
      })

      test('once-a-minute throttling of a hidden tab is no wake', () => {
        mount()
        setHidden(true)
        for (let i = 0; i < 10; i++) tickAfterStall(55_000)
        setHidden(false)
        expect(recoverEvents().map((e) => e.detail.reason)).toEqual(['visible'])
      })

      // Both orders of the late tick and visibilitychange after a freeze.
      test('a tab frozen while hidden recovers once, as visible: tick first', () => {
        mount()
        setHidden(true)
        tickAfterStall(SLEEP_MS)
        expect(recoverEvents()).toHaveLength(0)

        setHidden(false)
        tickAfterStall(0)
        expect(recoverEvents().map((e) => e.detail.reason)).toEqual(['visible'])
      })

      test('a tab frozen while hidden recovers once, as visible: visibilitychange first', () => {
        mount()
        setHidden(true)
        advanceWallClock(SLEEP_MS)
        setHidden(false)
        tickAfterStall(0)
        expect(recoverEvents().map((e) => e.detail.reason)).toEqual(['visible'])
      })

      // Slept with the tab visible, then a lock screen hides it for seconds: the
      // late tick lands while it is hidden, and the spell is too short for 'visible'.
      test('a wake noticed during a short hidden spell is sent when the tab is back', () => {
        mount()
        advanceWallClock(SLEEP_MS)
        setHidden(true)
        tickAfterStall(0)
        expect(recoverEvents()).toHaveLength(0)

        advanceWallClock(3_000)
        setHidden(false)
        expect(recoverEvents().map((e) => e.detail.reason)).toEqual(['wake'])

        // Spent: the next short spell sends nothing.
        setHidden(true)
        advanceWallClock(3_000)
        setHidden(false)
        tickAfterStall(0)
        expect(recoverEvents()).toHaveLength(1)
      })
    })
  })
})
