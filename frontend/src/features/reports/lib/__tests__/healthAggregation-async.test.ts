/**
 * healthAggregation-async.test.ts — Unit tests for async aggregation functions.
 * Tests cover: pollWithConcurrencyLimit, calculatePollInterval.
 */
import { describe, test, expect, vi } from 'vitest'
import {
  pollWithConcurrencyLimit,
  calculatePollInterval,
} from '../healthAggregation'

// ============================================================
// pollWithConcurrencyLimit
// ============================================================

describe('pollWithConcurrencyLimit', () => {
  test('processes all items', async () => {
    const fn = vi.fn(async (item: string) => `result-${item}`)
    const controller = new AbortController()
    const result = await pollWithConcurrencyLimit(
      ['a', 'b', 'c'],
      fn,
      { maxConcurrent: 2, signal: controller.signal }
    )
    expect(fn).toHaveBeenCalledTimes(3)
    expect(result.results).toHaveLength(3)
    expect(result.failed).toEqual([])
    expect(result.aborted).toBe(false)
  })

  test('respects maxConcurrent (no more than N concurrent at once)', async () => {
    let maxConcurrent = 0
    let currentConcurrent = 0

    const fn = vi.fn(async () => {
      currentConcurrent++
      maxConcurrent = Math.max(maxConcurrent, currentConcurrent)
      await new Promise(r => setTimeout(r, 10))
      currentConcurrent--
      return 'ok'
    })

    const controller = new AbortController()
    await pollWithConcurrencyLimit(
      ['a', 'b', 'c', 'd', 'e'],
      fn,
      { maxConcurrent: 2, signal: controller.signal }
    )
    expect(maxConcurrent).toBeLessThanOrEqual(2)
  })

  test('calls onProgress after each item', async () => {
    const progress: [number, number][] = []
    const controller = new AbortController()
    await pollWithConcurrencyLimit(
      ['a', 'b', 'c'],
      async () => 'ok',
      {
        maxConcurrent: 2,
        signal: controller.signal,
        onProgress: (completed, total) => progress.push([completed, total]),
      }
    )
    expect(progress).toEqual([[1, 3], [2, 3], [3, 3]])
  })

  test('handles AbortSignal — stops on abort, aborted=true in result', async () => {
    const controller = new AbortController()
    let callCount = 0

    const fn = vi.fn(async () => {
      callCount++
      if (callCount === 2) controller.abort()
      return 'ok'
    })

    const result = await pollWithConcurrencyLimit(
      ['a', 'b', 'c', 'd', 'e'],
      fn,
      { maxConcurrent: 2, signal: controller.signal }
    )
    // First batch (a, b) completes, then signal is aborted before 2nd batch
    expect(result.aborted).toBe(true)
    expect(result.results.length).toBeLessThan(5)
  })

  test('handles partial failures — failed[] contains failed items', async () => {
    const fn = vi.fn(async (item: string) => {
      if (item === 'b') throw new Error('fail')
      return `ok-${item}`
    })
    const controller = new AbortController()
    const result = await pollWithConcurrencyLimit(
      ['a', 'b', 'c'],
      fn,
      { maxConcurrent: 3, signal: controller.signal }
    )
    expect(result.failed).toEqual(['b'])
    expect(result.results).toHaveLength(3) // allSettled — all tracked
    expect(result.aborted).toBe(false)
  })

  test('Promise.allSettled — does not stop on single item failure', async () => {
    const fn = vi.fn(async (item: string) => {
      if (item === 'a') throw new Error('fail')
      return `ok-${item}`
    })
    const controller = new AbortController()
    const result = await pollWithConcurrencyLimit(
      ['a', 'b', 'c'],
      fn,
      { maxConcurrent: 3, signal: controller.signal }
    )
    // All 3 processed even though 'a' failed
    expect(result.results).toHaveLength(3)
    expect(result.results[0].status).toBe('rejected')
    expect(result.results[1].status).toBe('fulfilled')
  })

  test('aborted=false when all items processed successfully', async () => {
    const controller = new AbortController()
    const result = await pollWithConcurrencyLimit(
      ['a', 'b'],
      async () => 'ok',
      { maxConcurrent: 5, signal: controller.signal }
    )
    expect(result.aborted).toBe(false)
  })

  test('releases slot immediately (true semaphore, fast items dont wait for slow)', async () => {
    const completionOrder: string[] = []
    const fn = async (item: string) => {
      await new Promise(r => setTimeout(r, item === 'slow' ? 100 : 10))
      completionOrder.push(item)
      return item
    }
    const controller = new AbortController()
    const result = await pollWithConcurrencyLimit(
      ['slow', 'a', 'b', 'c'],
      fn,
      { maxConcurrent: 2, signal: controller.signal }
    )
    // 'a' completes before 'slow' (slot released, 'b' started while 'slow' still running)
    expect(completionOrder.indexOf('a')).toBeLessThan(completionOrder.indexOf('slow'))
    expect(result.results).toHaveLength(4)
    // Results preserve input order
    expect((result.results[0] as PromiseFulfilledResult<string>).value).toBe('slow')
  })
})

// ============================================================
// calculatePollInterval
// ============================================================

describe('calculatePollInterval', () => {
  test('returns minimum for fast cycles (<=60s)', () => {
    expect(calculatePollInterval(5_000)).toBe(60_000)
    expect(calculatePollInterval(60_000)).toBe(60_000)
  })

  test('returns ceil + 60s for slow cycles (>60s)', () => {
    expect(calculatePollInterval(61_000)).toBe(180_000)
    expect(calculatePollInterval(72_000)).toBe(180_000)
    expect(calculatePollInterval(185_000)).toBe(300_000)
  })
})
