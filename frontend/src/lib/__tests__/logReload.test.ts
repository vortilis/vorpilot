import { describe, expect, test } from 'vitest'
import { createLogReload } from '@/lib/logReload'
import type { LogEntry } from '@/services/adapters/types'

const at = (second: number) => new Date(Date.UTC(2026, 11, 25, 10, 0, second)).toISOString()
const line = (second: number, more: Partial<LogEntry> = {}): LogEntry =>
  ({ message: `${second}`, timestamp: at(second), podName: 'p', containerName: 'app', ...more })
const range = (from: number, to: number, more?: Partial<LogEntry>) =>
  Array.from({ length: to - from + 1 }, (_, i) => line(from + i, more))

/** What stays of the shown lines after these have come, by their seconds. */
function stays(shown: LogEntry[], arrived: LogEntry[], podName = 'p'): number[] {
  const reload = createLogReload(shown, podName)
  reload.note(arrived)
  return reload.keep(shown).map(entry => Number(entry.message))
}

describe('createLogReload', () => {
  test('what comes again goes, what does not stays', () => {
    expect(stays(range(1, 5), range(3, 9))).toEqual([1, 2])
    expect(stays(range(3, 5), range(1, 9))).toEqual([])
  })

  test('one container does not speak for another', () => {
    expect(stays(range(1, 3, { containerName: 'sidecar' }), range(1, 3))).toEqual([1, 2, 3])
    expect(stays(range(1, 3, { podName: 'q' }), range(1, 3))).toEqual([1, 2, 3])
  })

  test('a line without a pod is of the pod asked for', () => {
    expect(stays(range(1, 3, { podName: undefined }), range(2, 3))).toEqual([1])
    expect(stays(range(1, 3), range(2, 3, { podName: '' }))).toEqual([1])
  })

  test('the previous run comes, but the node has rotated the current one', () => {
    // Shown live: 1–3 of the run before, 5–9 of this one. Of it only 8 on come.
    expect(stays([...range(1, 3), ...range(5, 9)], [...range(2, 3, { fromPrevious: true }), ...range(8, 10)]))
      .toEqual([1, 5, 6, 7])
  })

  test('the own gap line goes with the lines around it', () => {
    const gap: LogEntry = { message: '4', timestamp: at(4), gap: true }
    expect(stays([line(3), gap, line(5)], range(1, 6))).toEqual([])
    expect(stays([line(3), gap, line(5)], range(5, 6))).toEqual([3, 4])
  })

  test('a gap that Scout reports says nothing of what was read', () => {
    expect(stays(range(1, 5), [line(1, { gap: true }), ...range(4, 6)])).toEqual([1, 2, 3])
  })

  test('new lines are never taken for old ones', () => {
    const shown = range(1, 3)
    const reload = createLogReload(shown, 'p')
    const arrived = range(1, 5)
    reload.note(arrived)
    expect(reload.keep([...shown, ...arrived])).toEqual(arrived)
  })

  test('only the first line of a source changes anything', () => {
    const reload = createLogReload([...range(1, 3), line(1, { containerName: 'late' })], 'p')
    expect(reload.note(range(1, 3))).toBe(true)
    expect(reload.note(range(4, 6))).toBe(false)
    expect(reload.note(range(4, 6, { podName: 'new' }))).toBe(false)
    expect(reload.note([line(1, { containerName: 'late' })])).toBe(true)
  })

  test('a source whose lines do not meet the shown ones has a gap, once', () => {
    const shown = [...range(1, 3), ...range(1, 9, { containerName: 'sidecar' })]
    const arrived = [...range(7, 9), ...range(5, 9, { containerName: 'sidecar' })]
    const reload = createLogReload(shown, 'p')
    reload.note(arrived)
    expect(reload.afterGap(arrived, shown)).toEqual([line(7)])
    expect(reload.afterGap(arrived, shown)).toEqual([])
  })
})
