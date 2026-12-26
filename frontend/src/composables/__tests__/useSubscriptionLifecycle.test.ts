/**
 * useSubscriptionLifecycle.test.ts — coverage for the module-scope
 * singleton coordinating subId lifecycle on the JS side.
 *
 * What we pin:
 * - register() returns a unique UUID and adds to activeSubIds.
 * - unregister() removes the id from activeSubIds.
 * - bindHeartbeat() sends the first heartbeat at once, then drives the
 *   callback on the 5-min interval, and is idempotent on a second call (logs warn, leaves first binding intact).
 * - The late-timer clock: thresholds and baselines are per listener, absorb()
 *   and stop() touch only their own, and the timer lives only while needed.
 *
 * `__resetSubscriptionLifecycleForTests()` between blocks releases the timers
 * and listeners and clears bound state.
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import {
  useSubscriptionLifecycle,
  __resetSubscriptionLifecycleForTests,
} from '../useSubscriptionLifecycle'

describe('useSubscriptionLifecycle.register / unregister', () => {
  beforeEach(() => {
    __resetSubscriptionLifecycleForTests()
  })

  test('register returns a fresh UUID and adds it to activeSubIds', () => {
    const lifecycle = useSubscriptionLifecycle()
    const id = lifecycle.register()
    expect(id).toMatch(/^[0-9a-f-]{36}$/)
    expect(lifecycle.activeSubIds.value.has(id)).toBe(true)
  })

  test('register mints unique IDs across calls', () => {
    const lifecycle = useSubscriptionLifecycle()
    const ids = new Set([lifecycle.register(), lifecycle.register(), lifecycle.register()])
    expect(ids.size).toBe(3)
  })

  test('unregister removes the id from activeSubIds', () => {
    const lifecycle = useSubscriptionLifecycle()
    const id = lifecycle.register()
    lifecycle.unregister(id)
    expect(lifecycle.activeSubIds.value.has(id)).toBe(false)
  })

  test('unregister on unknown id is a no-op', () => {
    const lifecycle = useSubscriptionLifecycle()
    // Must not throw, must not corrupt state.
    expect(() => lifecycle.unregister('does-not-exist')).not.toThrow()
  })

  test('clientSessionId is non-empty and stable across calls', () => {
    const lifecycle = useSubscriptionLifecycle()
    const id1 = lifecycle.clientSessionId
    const id2 = lifecycle.clientSessionId
    expect(id1).toMatch(/^[0-9a-f-]{36}$/)
    expect(id1).toBe(id2)
  })
})

describe('useSubscriptionLifecycle.bindHeartbeat', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    __resetSubscriptionLifecycleForTests()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  test('the first heartbeat goes out at bind, with this session id', () => {
    const lifecycle = useSubscriptionLifecycle()
    const emit = vi.fn()
    lifecycle.bindHeartbeat(emit)

    expect(emit).toHaveBeenCalledTimes(1)
    expect(emit).toHaveBeenCalledWith(lifecycle.clientSessionId, [])
  })

  test('heartbeat fires on the 5-minute interval with current subIds', () => {
    const lifecycle = useSubscriptionLifecycle()
    const emit = vi.fn()
    lifecycle.bindHeartbeat(emit)

    const id1 = lifecycle.register()
    const id2 = lifecycle.register()

    // 5 min default interval — advance just past it.
    vi.advanceTimersByTime(5 * 60 * 1000)

    expect(emit).toHaveBeenCalledTimes(2)
    const [sessionId, subs] = emit.mock.calls[1]
    expect(sessionId).toBe(lifecycle.clientSessionId)
    expect(new Set(subs)).toEqual(new Set([id1, id2]))
  })

  test('bindHeartbeat is idempotent — second call warns and does not double-bind', () => {
    const lifecycle = useSubscriptionLifecycle()
    const emit1 = vi.fn()
    const emit2 = vi.fn()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})

    lifecycle.bindHeartbeat(emit1)
    lifecycle.bindHeartbeat(emit2)

    expect(warn).toHaveBeenCalledWith(expect.stringContaining('bindHeartbeat called twice'))

    vi.advanceTimersByTime(5 * 60 * 1000)
    expect(emit1).toHaveBeenCalledTimes(2) // at bind, then on the interval
    expect(emit2).not.toHaveBeenCalled()
    warn.mockRestore()
  })
})

describe('useSubscriptionLifecycle late-timer clock', () => {
  const TICK_MS = 5_000
  const SKEW_MS = 6 * 60_000

  /** One tick that runs `lateMs` late: the wall clock moves, the timers do not. */
  function tickLate(lateMs: number) {
    vi.setSystemTime(Date.now() + lateMs)
    vi.advanceTimersByTime(TICK_MS)
  }

  beforeEach(() => {
    vi.useFakeTimers()
    __resetSubscriptionLifecycleForTests()
    vi.spyOn(console, 'warn').mockImplementation(() => {})
  })

  afterEach(() => {
    __resetSubscriptionLifecycleForTests()
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  test('onClockSkew fires once past six minutes, not at them', () => {
    const handler = vi.fn()
    useSubscriptionLifecycle().onClockSkew(handler)

    tickLate(SKEW_MS)
    expect(handler).not.toHaveBeenCalled()

    tickLate(SKEW_MS + 1)
    expect(handler).toHaveBeenCalledTimes(1)

    vi.advanceTimersByTime(10 * TICK_MS)
    expect(handler).toHaveBeenCalledTimes(1)
  })

  test('each listener has its own threshold and gets the drift', () => {
    const lifecycle = useSubscriptionLifecycle()
    const wake = vi.fn()
    const skew = vi.fn()
    lifecycle.onLateTick(120_000, wake)
    lifecycle.onClockSkew(skew)

    tickLate(200_000)
    expect(wake).toHaveBeenCalledExactlyOnceWith(200_000)
    expect(skew).not.toHaveBeenCalled()

    tickLate(SKEW_MS + 1_000)
    expect(wake).toHaveBeenCalledTimes(2)
    expect(skew).toHaveBeenCalledTimes(1)
  })

  test('absorb() forgets the delay for its own listener only', () => {
    const lifecycle = useSubscriptionLifecycle()
    const wake = vi.fn()
    const skew = vi.fn()
    const handle = lifecycle.onLateTick(120_000, wake)
    lifecycle.onClockSkew(skew)

    vi.setSystemTime(Date.now() + 3 * 3_600_000)
    handle.absorb()
    vi.advanceTimersByTime(TICK_MS)

    expect(wake).not.toHaveBeenCalled()
    expect(skew).toHaveBeenCalledTimes(1)

    // Absorbed once, not switched off.
    tickLate(200_000)
    expect(wake).toHaveBeenCalledTimes(1)
  })

  test('a handler that throws does not cancel the others', () => {
    const lifecycle = useSubscriptionLifecycle()
    const second = vi.fn()
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    lifecycle.onClockSkew(() => { throw new Error('boom') })
    lifecycle.onClockSkew(second)

    tickLate(SKEW_MS + 1)

    expect(second).toHaveBeenCalledTimes(1)
    expect(error).toHaveBeenCalledTimes(1)
  })

  test('a listener stopped by an earlier handler of the same tick is not called', () => {
    const lifecycle = useSubscriptionLifecycle()
    const second = vi.fn()
    let stopSecond = () => {}
    lifecycle.onClockSkew(() => stopSecond())
    stopSecond = lifecycle.onClockSkew(second)

    tickLate(SKEW_MS + 1)

    expect(second).not.toHaveBeenCalled()
  })

  test('the clock runs only while somebody listens, and starts again', () => {
    const lifecycle = useSubscriptionLifecycle()
    expect(vi.getTimerCount()).toBe(0)

    const handler = vi.fn()
    const stopFirst = lifecycle.onClockSkew(handler)
    const stopSecond = lifecycle.onClockSkew(vi.fn())
    expect(vi.getTimerCount()).toBe(1)

    stopFirst()
    stopFirst() // idempotent: must not stop the clock under the second listener
    expect(vi.getTimerCount()).toBe(1)
    stopSecond()
    expect(vi.getTimerCount()).toBe(0)

    // A long gap nobody listened through is no drift for a new listener.
    vi.setSystemTime(Date.now() + 3 * 3_600_000)
    const late = vi.fn()
    lifecycle.onClockSkew(late)
    vi.advanceTimersByTime(TICK_MS)
    expect(late).not.toHaveBeenCalled()

    tickLate(SKEW_MS + 1)
    expect(late).toHaveBeenCalledTimes(1)
    expect(handler).not.toHaveBeenCalled()
  })
})
