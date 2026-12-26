/**
 * useResourceLogs.range.test.ts — a reopened stream and the selected time
 * range, and the failed state the panel's Retry stands on.
 *
 * - A resume or a reconnect continues from the last line, but never before the
 *   range: a cursor older than the range asks for the range (Scout's clock).
 *   One gap line marks a skip only when the stream stopped before the range
 *   began — not for a quiet source of a live stream — once, whatever the failed
 *   retries, and through any filter; the gap moves no cursor. "All" keeps the
 *   cursor.
 * - A stream that ended for good is `failed` and not retried; resume() starts
 *   it again. A controller's one closed pod is not a failed stream.
 *
 * The rest of useResourceLogs is in useResourceLogs.test.ts.
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import type { LogEntry } from '@/services/adapters/types'

vi.mock('vue', async () => {
  const actual = await vi.importActual<typeof import('vue')>('vue')
  return { ...actual, onUnmounted: () => {} }
})

const captured: {
  onLogEntry?: (entry: LogEntry) => void
  onStreamEnd?: (reason?: 'error' | 'closed') => void
  requests: Record<string, unknown>[]
} = { requests: [] }

vi.mock('@/services/scoutClient', () => {
  const watch = vi.fn((req: Record<string, unknown>, cb: (entry: LogEntry) => void,
    onEnd?: (reason?: 'error' | 'closed') => void) => {
    captured.onLogEntry = cb
    captured.onStreamEnd = onEnd
    captured.requests.push(req)
    return vi.fn()
  })
  return { useScoutClient: () => ({ watchPodLogs: watch, watchControllerLogs: watch }) }
})

import { useResourceLogs } from '../useResourceLogs'
import { __resetSubscriptionLifecycleForTests } from '../useSubscriptionLifecycle'

const BATCH_INTERVAL = 300 // matches useResourceLogs.ts
const FIVE_MINUTES = 300
const pod = { clusterId: 'c1', namespace: 'ns', podName: 'p' }

beforeEach(() => {
  captured.onLogEntry = undefined
  captured.onStreamEnd = undefined
  captured.requests.length = 0
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-13T10:00:00.000Z'))
  __resetSubscriptionLifecycleForTests() // its clock belongs to the timers of the test before
  vi.spyOn(Math, 'random').mockReturnValue(0)
})

afterEach(() => {
  vi.restoreAllMocks()
  vi.useRealTimers()
})

/** Subscribes, shows one line at 10:00:00 and hides the tab. */
function hiddenAfterOneLine(sinceSeconds?: number) {
  const view = useResourceLogs()
  view.subscribePod({ ...pod, sinceSeconds })
  captured.onLogEntry!({ message: 'old', timestamp: '2026-12-13T10:00:00.000Z' })
  vi.advanceTimersByTime(BATCH_INTERVAL)
  view.suspend()
  return view
}

const gapLines = (logs: LogEntry[]) => logs.filter(entry => entry.gap)

describe('useResourceLogs - a reopened stream and the time range', () => {
  test('a stream stopped before the range asks for the range, and a gap line marks the skip', () => {
    const view = hiddenAfterOneLine(FIVE_MINUTES)
    vi.setSystemTime(new Date('2026-12-13T11:00:00.000Z'))
    view.resumeSuspended()

    // The range itself, measured by Scout's clock — not a sinceTime from ours.
    expect(captured.requests[1]).toMatchObject({ sinceSeconds: FIVE_MINUTES, sinceTime: undefined })
    vi.advanceTimersByTime(BATCH_INTERVAL)
    const gaps = gapLines(view.logs.value)
    expect(gaps).toHaveLength(1)
    expect(gaps[0].timestamp).toBe('2026-12-13T10:55:00.000Z')
    expect(gaps[0].message).toContain('5m')
    expect(view.logs.value.map(entry => entry.message)[0]).toBe('old')
  })

  // A quiet container keeps the cursor before the range while the stream never
  // stopped: the range is asked for, but nothing was skipped.
  test('a quiet source puts the cursor before the range, and a live stream claims no skip', () => {
    const view = useResourceLogs()
    view.subscribePod({ ...pod, sinceSeconds: FIVE_MINUTES })
    captured.onLogEntry!({ message: 'quiet', containerName: 'sidecar', timestamp: '2026-12-13T10:00:00.000Z' })
    vi.advanceTimersByTime(7 * 60_000) // awake all the time: no jump of the clock
    captured.onLogEntry!({ message: 'busy', containerName: 'app', timestamp: '2026-12-13T10:07:00.000Z' })
    vi.advanceTimersByTime(BATCH_INTERVAL)
    view.suspend()
    vi.advanceTimersByTime(2000)
    view.resumeSuspended()

    expect(captured.requests[1]).toMatchObject({ sinceSeconds: FIVE_MINUTES, sinceTime: undefined })
    vi.advanceTimersByTime(BATCH_INTERVAL)
    expect(gapLines(view.logs.value)).toHaveLength(0)
  })

  test('a controller stream is bounded the same way', () => {
    const view = useResourceLogs()
    view.subscribeController({
      clusterId: 'c1', namespace: 'ns', controllerType: 'Deployment', controllerName: 'web', sinceSeconds: FIVE_MINUTES,
    })
    captured.onLogEntry!({ message: 'old', podName: 'web-1', timestamp: '2026-12-13T10:00:00.000Z' })
    vi.advanceTimersByTime(BATCH_INTERVAL)
    view.suspend()
    vi.setSystemTime(new Date('2026-12-13T11:00:00.000Z'))
    view.resumeSuspended()

    expect(captured.requests[1]).toMatchObject({ sinceSeconds: FIVE_MINUTES, sinceTime: undefined })
    vi.advanceTimersByTime(BATCH_INTERVAL)
    expect(gapLines(view.logs.value)).toHaveLength(1)
  })

  test('a cursor within the range is kept, and nothing is marked', () => {
    const view = hiddenAfterOneLine(FIVE_MINUTES)
    vi.setSystemTime(new Date('2026-12-13T10:01:00.000Z'))
    view.resumeSuspended()

    expect(captured.requests[1]).toMatchObject({ sinceTime: '2026-12-13T09:59:59.999Z' })
    vi.advanceTimersByTime(BATCH_INTERVAL)
    expect(gapLines(view.logs.value)).toHaveLength(0)
  })

  test('"All" keeps the cursor however old', () => {
    const view = hiddenAfterOneLine(undefined)
    vi.setSystemTime(new Date('2026-12-13T11:00:00.000Z'))
    view.resumeSuspended()

    expect(captured.requests[1]).toMatchObject({ sinceTime: '2026-12-13T09:59:59.999Z' })
    vi.advanceTimersByTime(BATCH_INTERVAL)
    expect(gapLines(view.logs.value)).toHaveLength(0)
  })

  // An outage counts from its first end: failed retries neither move it nor
  // add a second gap line; a delivered line ends it.
  test('an outage longer than the range marks one gap, however many retries fail', () => {
    const view = useResourceLogs()
    view.subscribePod({ ...pod, sinceSeconds: FIVE_MINUTES })
    captured.onLogEntry!({ message: 'old', timestamp: '2026-12-13T10:00:00.000Z' })
    vi.advanceTimersByTime(BATCH_INTERVAL)

    captured.onStreamEnd!('error') // the outage starts at 10:00:00.3
    vi.advanceTimersByTime(1000)
    expect(captured.requests[1]).toMatchObject({ sinceTime: '2026-12-13T09:59:59.999Z' })
    captured.onStreamEnd!('error')
    vi.setSystemTime(new Date('2026-12-13T11:00:00.000Z'))
    vi.advanceTimersByTime(2000)
    expect(captured.requests[2]).toMatchObject({ sinceSeconds: FIVE_MINUTES, sinceTime: undefined })
    captured.onStreamEnd!('error')
    vi.advanceTimersByTime(4000)
    expect(captured.requests).toHaveLength(4)
    vi.advanceTimersByTime(BATCH_INTERVAL)
    expect(gapLines(view.logs.value)).toHaveLength(1)

    // Lines arrive; a short drop later marks nothing.
    captured.onLogEntry!({ message: 'new', timestamp: '2026-12-13T11:00:06.000Z' })
    vi.advanceTimersByTime(BATCH_INTERVAL)
    captured.onStreamEnd!('error')
    vi.advanceTimersByTime(1000)
    vi.advanceTimersByTime(BATCH_INTERVAL)
    expect(gapLines(view.logs.value)).toHaveLength(1)
  })

  // The gap line is ours, not a source's: the next cursor is the line after it.
  test('the gap line moves no cursor', () => {
    const view = useResourceLogs()
    view.subscribePod({ ...pod, containerName: 'app', sinceSeconds: FIVE_MINUTES })
    captured.onLogEntry!({ message: 'old', containerName: 'app', timestamp: '2026-12-13T10:00:00.000Z' })
    vi.advanceTimersByTime(BATCH_INTERVAL)
    view.suspend()
    vi.setSystemTime(new Date('2026-12-13T11:00:00.000Z'))
    view.resumeSuspended()
    captured.onLogEntry!({ message: 'new', containerName: 'app', timestamp: '2026-12-13T11:00:05.000Z' })
    vi.advanceTimersByTime(BATCH_INTERVAL)
    expect(gapLines(view.logs.value)).toHaveLength(1)

    captured.onStreamEnd!('error')
    vi.advanceTimersByTime(1000)
    expect(captured.requests[2]).toMatchObject({ sinceTime: '2026-12-13T11:00:04.999Z' })
  })

  test('a gap line passes any filter', () => {
    const view = hiddenAfterOneLine(FIVE_MINUTES)
    view.setFilter('nothing matches this', false)
    vi.setSystemTime(new Date('2026-12-13T11:00:00.000Z'))
    view.resumeSuspended()
    vi.advanceTimersByTime(BATCH_INTERVAL)
    expect(view.logs.value).toHaveLength(1)
    expect(view.logs.value[0].gap).toBe(true)
  })
})

describe('useResourceLogs - failed', () => {
  test('a rejected credential fails the stream for good; resume starts it again', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    captured.onLogEntry!({
      message: '', eventType: 'ERROR', transportError: true,
      errorCode: 'AUTHENTICATION_FAILED', errorMessage: 'The cluster rejected its credentials.',
    })
    captured.onStreamEnd!('error')
    vi.advanceTimersByTime(31_000)

    expect(view.failed.value).toBe(true)
    expect(view.status.value).toBe('error')
    expect(captured.requests).toHaveLength(1)

    view.resume()
    expect(view.failed.value).toBe(false)
    expect(view.status.value).toBe('streaming')
    expect(captured.requests).toHaveLength(2)
  })

  test('a cluster not ready yet is retried, not failed', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    captured.onLogEntry!({ message: '', eventType: 'ERROR', transportError: true, errorMessage: 'not ready' })
    captured.onStreamEnd!('error')
    expect(view.failed.value).toBe(false)
    expect(view.status.value).toBe('reconnecting')
  })

  test('one closed pod of a controller is not a failed stream', () => {
    const view = useResourceLogs()
    view.subscribeController({ clusterId: 'c1', namespace: 'ns', controllerType: 'Deployment', controllerName: 'web' })
    captured.onLogEntry!({ message: '', eventType: 'CLOSED', podName: 'web-1', errorCode: 'TIMEOUT' })
    expect(view.status.value).toBe('error')
    expect(view.failed.value).toBe(false)
  })
})
