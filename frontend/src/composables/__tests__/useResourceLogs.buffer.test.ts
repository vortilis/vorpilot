/**
 * useResourceLogs.buffer.test.ts — the size of the buffer: fewer lines drop the
 * oldest, more lines read the log again when older ones may exist.
 */
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import type { LogEntry } from '@/services/adapters/types'

vi.mock('vue', async () => {
  const actual = await vi.importActual<typeof import('vue')>('vue')
  return { ...actual, onUnmounted: () => {} }
})

interface Stream {
  request: Record<string, unknown>
  send: (entry: LogEntry) => void
  end: (reason?: 'error' | 'closed') => void
  closed: boolean
}
const streams: Stream[] = []

vi.mock('@/services/scoutClient', () => {
  const watch = (request: Record<string, unknown>, send: Stream['send'], end: Stream['end']) => {
    const stream: Stream = { request, send, end, closed: false }
    streams.push(stream)
    return () => { stream.closed = true }
  }
  return { useScoutClient: () => ({ watchPodLogs: watch, watchControllerLogs: watch }) }
})

import { useResourceLogs } from '../useResourceLogs'
import { __resetSubscriptionLifecycleForTests } from '../useSubscriptionLifecycle'

const pod = { clusterId: 'c1', namespace: 'ns', podName: 'p' }
const line = (n: number): LogEntry => ({
  message: `line ${n}`, containerName: 'app', timestamp: new Date(Date.UTC(2026, 11, 13, 9, 0, n)).toISOString(),
})

beforeEach(() => {
  streams.length = 0
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-13T10:00:00.000Z'))
  __resetSubscriptionLifecycleForTests()
  vi.spyOn(Math, 'random').mockReturnValue(0)
})

afterEach(() => {
  vi.restoreAllMocks()
  vi.useRealTimers()
})

function send(from: number, to: number) {
  for (let n = from; n <= to; n++) streams.at(-1)!.send(line(n))
  vi.advanceTimersByTime(3000)
}

/** A view of at most ten lines of a log that has lines 1–40, 31–40 loaded. */
function fullView() {
  const view = useResourceLogs({ maxLines: 10 })
  view.subscribePod(pod)
  send(31, 40)
  return { view, shown: () => view.logs.value.map(entry => Number(entry.message.split(' ')[1])) }
}

describe('useResourceLogs - more lines', () => {
  test('a full buffer is read again, and what is shown stays until then', () => {
    const { view, shown } = fullView()
    view.setMaxLines(30)

    expect(streams).toHaveLength(2)
    expect(streams[0].closed).toBe(true)
    expect(streams[1].request).toMatchObject({ tailLines: 30 })
    expect(streams[1].request.sinceTime).toBeUndefined()
    expect(shown()[0]).toBe(31)

    const replays = view.replayKey.value
    send(11, 40)
    expect(shown()).toEqual(Array.from({ length: 30 }, (_, i) => i + 11))
    expect(view.replayKey.value).toBeGreaterThan(replays)

    send(41, 42)
    expect(shown()).toHaveLength(30)
    expect(shown().at(-1)).toBe(42)
  })

  test('a buffer that is not full has everything', () => {
    const view = useResourceLogs({ maxLines: 10 })
    view.subscribePod(pod)
    send(1, 9)
    view.setMaxLines(30)
    expect(streams).toHaveLength(1)
    expect(view.logs.value).toHaveLength(9)
  })

  test('cleared lines do not come back', () => {
    const { view } = fullView()
    view.clear()
    view.setMaxLines(30)
    expect(streams).toHaveLength(1)
  })

  test('the filter holds for the lines that come', () => {
    const { view, shown } = fullView()
    view.setFilter('5$', true)
    expect(shown()).toEqual([35])
    view.setMaxLines(30)
    send(11, 40)
    expect(shown()).toEqual([15, 25, 35])
  })

  test('the node has rotated the log: the lines it no longer has stay', () => {
    const { view, shown } = fullView()
    view.setMaxLines(30)
    send(38, 41)
    expect(shown()).toEqual([31, 32, 33, 34, 35, 36, 37, 38, 39, 40, 41])
    expect(view.olderMayExist.value).toBe(false)
  })

  test('raised twice before the answer: the second one counts', () => {
    const { view, shown } = fullView()
    view.setMaxLines(20)
    expect(view.olderMayExist.value).toBe(true) // still true of what is shown
    view.setMaxLines(50)
    expect(streams.at(-1)!.request).toMatchObject({ tailLines: 50 })
    send(1, 50)
    expect(shown()).toHaveLength(50)
  })

  test('raised again in the middle of the answer', () => {
    const { view, shown } = fullView()
    view.setMaxLines(20)
    for (let n = 21; n <= 25; n++) streams.at(-1)!.send(line(n))
    view.setMaxLines(50)
    expect(streams).toHaveLength(3)
    send(1, 50)
    expect(shown()).toEqual(Array.from({ length: 50 }, (_, i) => i + 1))
  })

  test('raised again when a part of the answer is shown', () => {
    const { view, shown } = fullView()
    view.setMaxLines(30)
    for (let n = 1; n <= 22; n++) { // no pause: the lines are held for two seconds, then more
      streams.at(-1)!.send(line(n))
      vi.advanceTimersByTime(100)
    }
    expect(shown()[0]).toBe(1)
    expect(view.olderMayExist.value).toBe(false) // not so far
    view.setMaxLines(50)
    expect(streams).toHaveLength(3)
  })

  test('a match that has outlived the buffer does not come twice', () => {
    const view = useResourceLogs({ maxLines: 10 })
    view.subscribePod(pod)
    view.setFilter('line (3|38)$', true)
    send(1, 9)
    send(10, 40)
    expect(view.logs.value.map(entry => entry.message)).toEqual(['line 3', 'line 38'])
    view.setMaxLines(50)
    send(1, 40)
    expect(view.logs.value.map(entry => entry.message)).toEqual(['line 3', 'line 38'])
  })

  test('cleared before the answer: only what is new comes', () => {
    const { view, shown } = fullView()
    view.setMaxLines(30)
    view.clear()
    send(11, 42)
    expect(shown()).toEqual([41, 42])
  })

  test('lines that do not meet the shown ones are divided by a gap line', () => {
    const { view } = fullView()
    view.setMaxLines(30)
    send(50, 52)
    expect(view.logs.value.slice(-5).map(entry => entry.gap ? 'GAP' : entry.message))
      .toEqual(['line 40', 'GAP', 'line 50', 'line 51', 'line 52'])
  })

  test('the same with a filter', () => {
    const { view, shown } = fullView()
    view.setFilter('line 3[57]', true)
    view.setMaxLines(30)
    send(36, 40)
    expect(shown()).toEqual([35, 37])
  })

  test('a pod of the controller that is gone keeps its lines', () => {
    const view = useResourceLogs({ maxLines: 4 })
    view.subscribeController({ clusterId: 'c1', namespace: 'ns', controllerType: 'Deployment', controllerName: 'web' })
    const of = (podName: string, n: number) => streams.at(-1)!.send({ ...line(n), podName })
    ;[1, 3].forEach(n => of('gone', n))
    ;[2, 4].forEach(n => of('alive', n))
    vi.advanceTimersByTime(3000)
    view.setMaxLines(30)
    ;[0, 2, 4, 5].forEach(n => of('alive', n))
    vi.advanceTimersByTime(3000)
    expect(view.logs.value.map(entry => `${entry.podName} ${entry.message}`)).toEqual([
      'alive line 0', 'gone line 1', 'alive line 2', 'gone line 3', 'alive line 4', 'alive line 5',
    ])
  })

  test('a source that answers late replaces its lines then', () => {
    const view = useResourceLogs({ maxLines: 4 })
    view.subscribePod(pod)
    const of = (containerName: string, n: number) => streams.at(-1)!.send({ ...line(n), containerName })
    ;[1, 3].forEach(n => of('a', n))
    ;[2, 4].forEach(n => of('b', n))
    vi.advanceTimersByTime(3000)
    view.setMaxLines(30)
    ;[1, 3].forEach(n => of('a', n))
    vi.advanceTimersByTime(3000)
    ;[0, 2, 4].forEach(n => of('b', n))
    vi.advanceTimersByTime(3000)
    expect(view.logs.value.map(entry => entry.message)).toEqual([0, 1, 2, 3, 4].map(n => `line ${n}`))
  })

  test('lines on their way from the old stream do not come twice', () => {
    const { view, shown } = fullView()
    streams[0].send(line(41)) // not shown yet
    view.setMaxLines(30)
    send(20, 41)
    expect(shown()).toEqual(Array.from({ length: 22 }, (_, i) => i + 20))
  })

  test('live lines go on after it, without another redraw', () => {
    const { view, shown } = fullView()
    view.setMaxLines(30)
    send(20, 40)
    vi.advanceTimersByTime(31_000)
    const replays = view.replayKey.value
    send(41, 43)
    expect(shown().at(-1)).toBe(43)
    expect(view.replayKey.value).toBe(replays)
  })

  test('an outage meanwhile: the lines stay, and the retry reads the whole tail', () => {
    const { view, shown } = fullView()
    view.setMaxLines(30)
    streams[1].end('error')
    expect(shown()[0]).toBe(31)
    vi.advanceTimersByTime(1500)
    expect(streams[2].request).toMatchObject({ tailLines: 30 })
    expect(streams[2].request.sinceTime).toBeUndefined()
    send(11, 40)
    expect(shown()).toHaveLength(30)
  })

  test('a log that has ended is read again and ends again', () => {
    const { view, shown } = fullView()
    streams[0].send({ eventType: 'CLOSED', errorCode: 'CONTAINER_TERMINATED', message: '' })
    streams[0].end('closed')
    expect(view.status.value).toBe('idle')
    view.setMaxLines(30)
    send(11, 40)
    streams[1].send({ eventType: 'CLOSED', errorCode: 'CONTAINER_TERMINATED', message: '' })
    streams[1].end('closed')
    expect(shown()).toHaveLength(30)
    expect(view.status.value).toBe('idle')
  })

  test('before the first subscription it is the size of its request', () => {
    const view = useResourceLogs({ maxLines: 10 })
    view.setMaxLines(30)
    expect(streams).toHaveLength(0)
    view.subscribePod(pod)
    expect(streams[0].request).toMatchObject({ tailLines: 30 })
  })
})

describe('useResourceLogs - fewer lines', () => {
  test('the oldest go, the stream stays, and the view is drawn anew', () => {
    const { view, shown } = fullView()
    const replays = view.replayKey.value
    view.setMaxLines(4)
    expect(shown()).toEqual([37, 38, 39, 40])
    expect(view.replayKey.value).toBe(replays + 1)
    expect(streams).toHaveLength(1)
  })

  test('and more again reads the log again', () => {
    const { view, shown } = fullView()
    view.setMaxLines(4)
    view.setMaxLines(10)
    expect(streams).toHaveLength(2)
    send(31, 40)
    expect(shown()).toHaveLength(10)
  })
})

describe('useResourceLogs - a request Scout refuses as invalid', () => {
  test('is final: nothing retries it', () => {
    const view = useResourceLogs()
    view.subscribePod({ ...pod, namespace: '' })
    streams[0].send({
      eventType: 'ERROR', transportError: true, message: '', errorCode: 'INVALID_REQUEST',
      errorMessage: 'The logs cannot be requested: namespace is required.',
    })
    streams[0].end('error')
    vi.advanceTimersByTime(60_000)
    expect(streams).toHaveLength(1)
    expect(view.failed.value).toBe(true)
    expect(view.status.value).toBe('error')
    expect(view.error.value).toBe('The logs cannot be requested: namespace is required.')
  })
})
