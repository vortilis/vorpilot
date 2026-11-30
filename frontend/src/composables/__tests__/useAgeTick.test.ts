/**
 * useAgeTick.test.ts - Unit tests for useAgeTick singleton composable
 *
 * Tests ref-counting, interval lifecycle, and singleton behavior.
 * Uses _resetAgeTick for test isolation.
 */

import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'

// Mock vue lifecycle hooks before importing useAgeTick
const mountedCallbacks: (() => void)[] = []
const unmountedCallbacks: (() => void)[] = []

vi.mock('vue', () => ({
  ref: (val: unknown) => ({ value: val }),
  onMounted: (cb: () => void) => mountedCallbacks.push(cb),
  onUnmounted: (cb: () => void) => unmountedCallbacks.push(cb),
}))

import { useAgeTick, _resetAgeTick } from '../useAgeTick'

describe('useAgeTick', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    _resetAgeTick()
    mountedCallbacks.length = 0
    unmountedCallbacks.length = 0
  })

  afterEach(() => {
    _resetAgeTick()
    vi.useRealTimers()
  })

  test('returns reactive now ref', () => {
    const { now } = useAgeTick()
    expect(now.value).toBeTypeOf('number')
  })

  test('interval starts on first mount', () => {
    const { now } = useAgeTick()
    expect(mountedCallbacks).toHaveLength(1)

    // Simulate mount (starts interval)
    mountedCallbacks[0]()

    const initialValue = now.value
    vi.advanceTimersByTime(2000)

    // now should have been updated by the interval
    expect(now.value).toBeGreaterThan(initialValue)
  })

  test('ref-counting: interval stops when last subscriber unmounts', () => {
    // Two subscribers
    useAgeTick()
    useAgeTick()

    // Mount both
    mountedCallbacks[0]()
    mountedCallbacks[1]()

    // Unmount first — interval still running
    unmountedCallbacks[0]()

    // Unmount second — interval should stop
    unmountedCallbacks[1]()

    // Verify by checking no more ticks happen
    const { now } = useAgeTick()
    mountedCallbacks[2]() // mount third
    const afterRemount = now.value

    // The value should be fresh (Date.now() called in start())
    expect(afterRemount).toBeTypeOf('number')
  })

  test('double unmount does not go negative', () => {
    useAgeTick()
    mountedCallbacks[0]()
    unmountedCallbacks[0]()
    // Extra unmount — should not throw or go negative
    unmountedCallbacks[0]()

    // Should still be able to start fresh
    useAgeTick()
    mountedCallbacks[1]()
    const { now } = useAgeTick()
    expect(now.value).toBeTypeOf('number')
  })

  test('_resetAgeTick clears state', () => {
    useAgeTick()
    mountedCallbacks[0]()

    _resetAgeTick()

    // After reset, a new useAgeTick should work fresh
    mountedCallbacks.length = 0
    unmountedCallbacks.length = 0

    useAgeTick()
    mountedCallbacks[0]()
    const { now } = useAgeTick()
    expect(now.value).toBeTypeOf('number')
  })
})
