import { describe, expect, test } from 'vitest'
import { CATCH_UP_LIMIT_MS, CATCH_UP_PAUSE_MS, createCatchUp, sortByTime } from '../logBuffer'

const entry = (message: string, timestamp?: string) => ({ message, timestamp })
const messages = (entries: { message: string }[]) => entries.map(e => e.message).join(' ')

describe('sortByTime', () => {
  test('orders by time down to the nanosecond, equal times keep their order', () => {
    expect(messages(sortByTime([
      entry('d', '2026-12-25T10:00:01.000000000Z'),
      entry('c', '2026-12-25T10:00:00.100000002Z'),
      entry('a', '2026-12-25T10:00:00.100000001Z'),
      entry('b', '2026-12-25T10:00:00.100000001Z'),
    ]))).toBe('a b c d')
  })

  test('an entry without a time stays after the entry before it', () => {
    expect(messages(sortByTime([
      entry('first'),
      entry('c', '2026-12-25T10:00:02Z'),
      entry('after c'),
      entry('b', '2026-12-25T10:00:01Z'),
    ]))).toBe('first b c after c')
  })
})

describe('createCatchUp', () => {
  test('waits for a pause, but no longer than the limit after the first line', () => {
    const catchUp = createCatchUp()
    catchUp.begin()
    expect(catchUp.delay(1000)).toBe(CATCH_UP_PAUSE_MS)
    expect(catchUp.delay(1000 + CATCH_UP_LIMIT_MS - 100)).toBe(100)
    expect(catchUp.delay(1000 + CATCH_UP_LIMIT_MS + 5)).toBe(0)
  })

  test('a pod that joins an open window does not prolong it, a later one opens a new one', () => {
    const catchUp = createCatchUp()
    catchUp.begin()
    catchUp.delay(1000)
    catchUp.begin()
    expect(catchUp.delay(1000 + CATCH_UP_LIMIT_MS)).toBe(0)
    catchUp.end()
    catchUp.begin()
    expect(catchUp.delay(9000)).toBe(CATCH_UP_PAUSE_MS)
  })
})
