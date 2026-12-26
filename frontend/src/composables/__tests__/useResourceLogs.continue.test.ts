/**
 * useResourceLogs.continue.test.ts — a stream that goes on where it stopped.
 *
 * - After a long sleep the stream is reopened at the last line and the buffer
 *   stays, a failed stream included; a pod that has finished is left alone.
 * - Lines that may be missing after a reopen are said with one line, placed
 *   where they are missing. Scout's own GAP events are shown the same way.
 * - The burst of a freshly opened stream is shown in the order of time, live
 *   lines in the order they arrive.
 *
 * The time range and the gap of a range are in useResourceLogs.range.test.ts.
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import type { LogEntry } from '@/services/adapters/types'

const unmounted: (() => void)[] = []
vi.mock('vue', async () => {
  const actual = await vi.importActual<typeof import('vue')>('vue')
  return { ...actual, onUnmounted: (callback: () => void) => { unmounted.push(callback) } }
})

const opened: {
  request: Record<string, unknown>
  send: (entry: LogEntry) => void
  end: (reason: 'error' | 'closed') => void
}[] = []

vi.mock('@/services/scoutClient', () => {
  const watch = (request: Record<string, unknown>, send: (entry: LogEntry) => void, end: (reason: 'error' | 'closed') => void) => {
    opened.push({ request, send, end })
    return () => {}
  }
  return { useScoutClient: () => ({ watchPodLogs: watch, watchControllerLogs: watch }) }
})

import { useResourceLogs } from '../useResourceLogs'
import { __resetSubscriptionLifecycleForTests } from '../useSubscriptionLifecycle'

const pod = { clusterId: 'c1', namespace: 'ns', podName: 'p' }
const controller = { clusterId: 'c1', namespace: 'ns', controllerType: 'Deployment', controllerName: 'web' }

/** A line of second `s` of the test's minute. */
const line = (message: string, s: number, more: Partial<LogEntry> = {}): LogEntry =>
  ({ message, timestamp: new Date(Date.UTC(2026, 11, 25, 10, 0, 0) + s * 1000).toISOString(), ...more })

const current = () => opened[opened.length - 1]
const send = (...entries: LogEntry[]) => entries.forEach(entry => current().send(entry))
const settle = () => vi.advanceTimersByTime(300)

function sleep(minutes = 10) {
  vi.setSystemTime(Date.now() + minutes * 60_000)
  vi.advanceTimersByTime(5_000)
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-25T10:01:00.000Z'))
  __resetSubscriptionLifecycleForTests()
  vi.spyOn(Math, 'random').mockReturnValue(0)
  vi.spyOn(console, 'warn').mockImplementation(() => {})
  vi.spyOn(console, 'log').mockImplementation(() => {})
  opened.length = 0
})

afterEach(() => {
  unmounted.splice(0).forEach(callback => callback())
  __resetSubscriptionLifecycleForTests()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

/** What the view shows, a gap line as GAP. */
const shown = (view: ReturnType<typeof useResourceLogs>) =>
  view.logs.value.map(entry => (entry.gap ? 'GAP' : entry.message))

describe('after a long sleep', () => {
  test('the stream goes on at the last line, and the lines read before stay', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    send(line('one', 1), line('two', 2))
    settle()
    const rebuilt = view.replayKey.value
    sleep()

    expect(opened).toHaveLength(2)
    expect(current().request).toMatchObject({ sinceTime: '2026-12-25T10:00:01.999Z', tailLines: 1000 })
    send(line('two', 2), line('three', 3))
    settle()
    expect(shown(view)).toEqual(['one', 'two', 'three'])
    expect(view.replayKey.value).toBe(rebuilt) // appended, not drawn anew
  })

  test('lines that wait to be shown are not lost', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    send(line('one', 1))
    vi.setSystemTime(Date.now() + 600_000)
    vi.advanceTimersByTime(5_000)
    expect(shown(view)).toEqual(['one'])
  })

  test('a failed stream gets another chance', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    send(line('one', 1))
    settle()
    send({ message: '', eventType: 'CLOSED', errorCode: 'AUTHENTICATION_FAILED', errorMessage: 'refused' })
    expect(view.failed.value).toBe(true)
    sleep()
    expect(opened).toHaveLength(2)
    expect(view.failed.value).toBe(false)
    expect(view.error.value).toBeNull()
    expect(shown(view)).toEqual(['one'])
  })

  test('a pod whose init container has finished is still followed, a finished pod is not', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    const finished: LogEntry = { message: '', eventType: 'CLOSED', errorCode: 'CONTAINER_TERMINATED' }
    send(line('one', 1), finished)
    sleep()
    expect(opened).toHaveLength(2)

    send(finished)
    current().end('closed')
    expect(view.status.value).toBe('idle')
    sleep()
    expect(opened).toHaveLength(2)
  })

  test('a sleep longer than the time range is said', () => {
    const view = useResourceLogs()
    view.subscribePod({ ...pod, sinceSeconds: 300 })
    send(line('one', 58))
    settle()
    sleep(30)
    expect(current().request).toMatchObject({ sinceSeconds: 300, sinceTime: undefined, tailLines: 1000 })
    expect(shown(view)).toEqual(['one', 'GAP'])
  })
})

describe('lines that may be missing', () => {
  function reopened(view: ReturnType<typeof useResourceLogs>) {
    settle()
    view.suspend()
    view.resumeSuspended()
  }

  test('the last line did not come back: one line says so, before the first new one', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    send(line('one', 1))
    reopened(view)
    send(line('later', 30), line('latest', 31))
    settle()
    expect(shown(view)).toEqual(['one', 'GAP', 'later', 'latest'])
    expect(view.logs.value[1].timestamp).toBe(view.logs.value[2].timestamp)
  })

  test('the last line came back: nothing is said', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    send(line('one', 1))
    reopened(view)
    send(line('one', 1), line('two', 2))
    settle()
    expect(shown(view)).toEqual(['one', 'two'])
  })

  test('it came back as a line of the previous run: the container has restarted', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    send(line('one', 1), line('panic', 2))
    reopened(view)
    send(line('panic', 2, { fromPrevious: true }), line('again', 5))
    settle()
    expect(shown(view)).toEqual(['one', 'panic', 'again'])
  })

  test('several containers: one line, at the earliest place', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    send(line('a1', 1, { containerName: 'a' }), line('b1', 2, { containerName: 'b' }))
    reopened(view)
    send(line('a9', 40, { containerName: 'a' }), line('b9', 30, { containerName: 'b' }))
    settle()
    expect(shown(view)).toEqual(['a1', 'b1', 'GAP', 'b9', 'a9'])
  })

  test('a container heard before the time range is not checked: the range left it out', () => {
    const view = withAQuietContainer()
    send(line('busy', 1200, { containerName: 'busy' }), line('quiet again', 1201, { containerName: 'quiet' }))
    settle()
    expect(shown(view)).toEqual(['quiet', 'busy', 'quiet again'])
  })

  test('what a container within the range misses is said', () => {
    const view = withAQuietContainer()
    send(line('busy 9', 1300, { containerName: 'busy' }))
    settle()
    expect(shown(view)).toEqual(['quiet', 'busy', 'GAP', 'busy 9'])
  })

  /** One container was last heard 20 minutes ago, the other just now. */
  function withAQuietContainer() {
    const view = useResourceLogs()
    view.subscribePod({ ...pod, sinceSeconds: 300 })
    send(line('quiet', 0, { containerName: 'quiet' }))
    settle()
    vi.advanceTimersByTime(19 * 60_000) // awake all the time: no jump of the clock
    send(line('busy', 1200, { containerName: 'busy' }))
    reopened(view)
    expect(current().request).toMatchObject({ sinceSeconds: 300, sinceTime: undefined })
    return view
  }

  test('a container that Scout reopened is Scout\'s to check: its GAP is shown in place', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    send(line('one', 1))
    settle()
    send({ message: '', eventType: 'RECONNECTED' }, line('two', 9))
    settle()
    expect(shown(view)).toEqual(['one', 'two'])

    send({ ...line('the log was rotated', 12), eventType: 'GAP' }, line('three', 12))
    settle()
    expect(shown(view)).toEqual(['one', 'two', 'GAP', 'three'])
    expect(view.logs.value[2].message).toContain('the log was rotated')
    view.suspend()
    view.resumeSuspended()
    expect(current().request.sinceTime).toBe(line('', 11.999).timestamp) // a gap moves no cursor
  })

  test('Scout needed a second open: the check of our own reopen is still made', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    send(line('one', 1))
    reopened(view)
    send({ message: '', eventType: 'RECONNECTED' }, line('far later', 50))
    settle()
    expect(shown(view)).toEqual(['one', 'GAP', 'far later'])
  })

  test('after a RECONNECTED that promises new lines, no time makes a line a repeated one', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    send(line('one', 1), line('b', 5.002))
    settle()
    send({ message: '', eventType: 'RECONNECTED', resumed: true }, line('late', 5.001), line('clock set back', 2))
    settle()
    expect(shown(view)).toEqual(expect.arrayContaining(['late', 'clock set back']))
  })

  test('Scout goes on in the middle of the lines our reopen repeats: none is shown twice', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    const old = Array.from({ length: 10 }, (_, i) => line(`l${i}`, i))
    send(...old)
    reopened(view)
    send(...old.slice(0, 4), { message: '', eventType: 'RECONNECTED', resumed: true }, ...old.slice(4), line('new', 20))
    settle()
    expect(shown(view)).toEqual([...old.map(entry => entry.message), 'new'])
  })

  test('a burst of lines with one time is recognised whole', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    const burst = Array.from({ length: 300 }, (_, i) => line(`line ${i}`, 5))
    send(...burst)
    reopened(view)
    send(...burst, line('next', 6))
    settle()
    expect(view.logs.value).toHaveLength(301)
  })

  test('a sleep longer than the range is said also when the break is noticed before it', () => {
    const view = useResourceLogs()
    view.subscribePod({ ...pod, sinceSeconds: 300 })
    send(line('one', 58))
    settle()
    vi.setSystemTime(Date.now() + 30 * 60_000)
    current().end('error') // before the clock's tick
    vi.advanceTimersByTime(5_000)
    expect(shown(view)).toEqual(['one', 'GAP'])
  })

  // stdout and stderr are stamped apart: a line can be a little older than the
  // one before it. That is no repetition once the reopened stream has gone on.
  test('a new line that is a little out of order is shown', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    send(line('one', 1))
    reopened(view)
    send(line('one', 1), line('b', 5.002))
    settle()
    send(line('a', 5.001))
    vi.advanceTimersByTime(31_000) // what comes now is no history any more
    send(line('clock set back', 0.5))
    settle()
    expect(shown(view)).toEqual(['one', 'b', 'a', 'clock set back'])
  })
})

describe('the order of lines', () => {
  test('the quiet container of a noisy pod keeps its newest lines in the buffer', () => {
    const view = useResourceLogs({ maxLines: 5 })
    view.subscribePod(pod)
    expect(current().request.tailLines).toBe(5)
    send(line('q1', 50, { containerName: 'quiet' }), line('q2', 51, { containerName: 'quiet' }))
    for (let i = 0; i < 5; i++) send(line(`n${i}`, 40 + i * 3, { containerName: 'noisy' }))
    settle()
    expect(shown(view)).toEqual(['n2', 'n3', 'q1', 'q2', 'n4'])
  })

  // The clock of b's node is five seconds slow: until it reaches the time the
  // stream was opened, its live lines look like history.
  test('live lines stay in the order they arrive: a slow clock rewrites nothing', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    const [a, b] = [{ containerName: 'a' }, { containerName: 'b' }]
    send(line('b1', 55, b), line('a1', 60, a))
    vi.advanceTimersByTime(6_000)
    const rebuilt = view.replayKey.value
    send(line('a2', 66, a), line('b2', 61, b))
    settle()
    send(line('a3', 67, a), line('b3', 62, b))
    settle()
    expect(shown(view)).toEqual(['b1', 'a1', 'a2', 'b2', 'a3', 'b3'])
    expect(view.replayKey.value).toBe(rebuilt)
  })

  test('a clock that is minutes slow rewrites nothing after half a minute', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    const [a, b] = [{ containerName: 'a' }, { containerName: 'b' }]
    send(line('b1', -540, b), line('a1', 60, a))
    vi.advanceTimersByTime(31_000)
    const rebuilt = view.replayKey.value
    send(line('a2', 91, a), line('b2', -509, b))
    settle()
    expect(shown(view)).toEqual(['b1', 'a1', 'a2', 'b2'])
    expect(view.replayKey.value).toBe(rebuilt)
  })

  test('history in pieces: what comes after a pause is in order, and the newest lines stay', () => {
    const view = useResourceLogs({ maxLines: 6 })
    view.subscribeController(controller)
    const [a, b] = [{ podName: 'a' }, { podName: 'b' }]
    send(line('a10', 10, a), line('a20', 20, a), line('b15', 15, b), line('b45', 45, b), line('b55', 55, b))
    vi.advanceTimersByTime(700)
    send(line('a30', 30, a), line('a40', 40, a))
    vi.advanceTimersByTime(700)
    send(line('a50', 50, a), line('live', 61, a))
    vi.advanceTimersByTime(700)
    expect(shown(view)).toEqual(['a30', 'a40', 'b45', 'a50', 'b55', 'live'])
  })

  // The end is the same however the history of the pods is cut into pieces.
  test.each(Array.from({ length: 20 }, (_, seed) => seed))('pieces and pauses at random, %i', (seed) => {
    let state = seed + 1
    const random = (n: number) => (state = (state * 48271) % 2147483647) % n
    const view = useResourceLogs({ maxLines: 40 })
    view.subscribeController(controller)
    const pods = ['a', 'b', 'c'].map((podName, p) =>
      Array.from({ length: 40 }, (_, i) => line(`${podName}${i}`, -200 + i * 6 + p * 2.5, { podName })).filter(e => Date.parse(e.timestamp!) < Date.now()))
    const all = pods.flat()
    while (pods.some(lines => lines.length > 0)) {
      send(...pods[random(3)].splice(0, 1 + random(12)))
      vi.advanceTimersByTime(random(4) * 250)
    }
    vi.advanceTimersByTime(3000)
    const byTime = all.sort((x, y) => Date.parse(x.timestamp!) - Date.parse(y.timestamp!))
    expect(shown(view)).toEqual(byTime.slice(-40).map(e => e.message))
  })

  test('a container that Scout reopened does not redraw the view, whatever its clock says', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    const [a, b] = [{ containerName: 'a' }, { containerName: 'b' }]
    send(line('b1', 1, b), line('a1', 50, a))
    vi.advanceTimersByTime(31_000)
    const rebuilt = view.replayKey.value
    send({ message: '', eventType: 'RECONNECTED', resumed: true, ...b }, line('b2', 2, b))
    settle()
    expect(shown(view)).toEqual(['b1', 'a1', 'b2'])
    expect(view.replayKey.value).toBe(rebuilt)
  })

  // A slow node: its container answers when the others are live already.
  test('history that comes late goes among the shown lines and pushes out none of the newest', () => {
    const view = useResourceLogs({ maxLines: 5 })
    view.subscribeController(controller)
    for (let i = 0; i < 5; i++) send(line(`new ${i}`, 50 + i, { podName: 'fast' }))
    vi.advanceTimersByTime(2500)
    const rebuilt = view.replayKey.value
    for (const s of [10, 11, 12]) send(line(`old ${s}`, s, { podName: 'slow' }))
    send(line('slow 52', 52.5, { podName: 'slow' }))
    settle()
    expect(shown(view)).toEqual(['new 1', 'new 2', 'slow 52', 'new 3', 'new 4'])
    expect(view.replayKey.value).toBe(rebuilt + 1)
  })

  // A large controller over a slow link: 100 lines of each container, one
  // container after another in chunks, for longer than one window.
  test('history that takes seconds to arrive is in order, and the newest lines stay', () => {
    const view = useResourceLogs({ maxLines: 100 })
    view.subscribeController(controller)
    const names = ['a', 'b', 'c', 'd']
    for (let chunk = 0; chunk < 25; chunk++) { // five seconds
      for (const [n, podName] of names.entries()) {
        for (let i = 0; i < 4; i++) send(line(`${podName}${chunk * 4 + i}`, n * 0.1 + (chunk * 4 + i) / 2, { podName }))
      }
      vi.advanceTimersByTime(200)
    }
    vi.advanceTimersByTime(3000)
    const newest = Array.from({ length: 25 }, (_, i) => names.map(name => `${name}${75 + i}`)).flat()
    expect(shown(view)).toEqual(newest)

    send(line('live', 60, { podName: 'a' }))
    settle()
    expect(shown(view).at(-1)).toBe('live')
  })

  test('late history that changes nothing on the screen does not redraw it', () => {
    const view = useResourceLogs({ maxLines: 3 })
    view.subscribeController(controller)
    for (const s of [50, 51, 52]) send(line(`new ${s}`, s, { podName: 'fast' }))
    vi.advanceTimersByTime(2500)
    const rebuilt = view.replayKey.value
    send(line('old', 10, { podName: 'slow' }))
    settle()
    expect(shown(view)).toEqual(['new 50', 'new 51', 'new 52'])

    view.setFilter('new', false)
    const filtered = view.replayKey.value
    expect(filtered).toBe(rebuilt + 1) // the filter's own
    send(line('older', 5, { podName: 'slower' }))
    settle()
    expect(view.replayKey.value).toBe(filtered)
  })

  test('the late history respects the filter', () => {
    const view = useResourceLogs()
    view.subscribeController(controller)
    view.setFilter('keep', false)
    send(line('keep new', 50, { podName: 'fast' }), line('other', 51, { podName: 'fast' }))
    vi.advanceTimersByTime(2500)
    send(line('keep old', 10, { podName: 'slow' }), line('another', 11, { podName: 'slow' }))
    settle()
    expect(shown(view)).toEqual(['keep old', 'keep new'])
    view.setFilter('', false)
    expect(shown(view)).toEqual(['keep old', 'another', 'keep new', 'other'])
  })

  test('a container that never pauses is held back for two seconds at most', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    for (let i = 0; i < 30; i++) {
      send(line(`line ${i}`, i))
      vi.advanceTimersByTime(100)
    }
    // Two seconds together, then every 300 ms.
    expect(view.logs.value.length).toBeGreaterThanOrEqual(26)
    expect(shown(view)[0]).toBe('line 0')
  })

  test('nothing is held back before the first line comes', () => {
    const view = useResourceLogs()
    view.subscribePod(pod)
    vi.advanceTimersByTime(60_000)
    send(line('b', 2), line('a', 1))
    settle()
    expect(shown(view)).toEqual(['a', 'b'])
  })

  test('a new pod of a controller comes in the order of time', () => {
    const view = useResourceLogs()
    view.subscribeController(controller)
    send(line('old pod', 1, { podName: 'web-1' }))
    settle()
    send({ message: '', eventType: 'POD_ADDED', podLifecycle: { podName: 'web-2', reason: '', totalPods: 2 } })
    send(line('web-1 at 9', 9, { podName: 'web-1' }), line('web-2 at 8', 8, { podName: 'web-2' }))
    settle()
    expect(shown(view)).toEqual(['old pod', 'web-2 at 8', 'web-1 at 9'])
  })

  // The timers of a hidden browser tab run once a minute.
  test('a full buffer of lines is shown without waiting for the timer', () => {
    const view = useResourceLogs({ maxLines: 10 })
    view.subscribePod(pod)
    send(line('first', 0))
    settle()
    for (let i = 1; i <= 10; i++) send(line(`line ${i}`, i))
    expect(shown(view)).toHaveLength(10)
    expect(shown(view)[9]).toBe('line 10')
  })
})
