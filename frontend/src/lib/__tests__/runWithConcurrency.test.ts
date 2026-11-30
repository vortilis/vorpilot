/**
 * runWithConcurrency.test.ts — Unit tests for the bounded fan-out helper.
 *
 * Covers: empty input, limit validation, ordering, mixed success/failure,
 * max-in-flight invariant, and the "items.length < limit" worker-spawn path.
 */
import { describe, test, expect } from 'vitest'
import { runWithConcurrency } from '../runWithConcurrency'

describe('runWithConcurrency', () => {
  test('empty input returns empty array', async () => {
    const result = await runWithConcurrency([], async () => 1, 4)
    expect(result).toEqual([])
  })

  test('limit <= 0 throws synchronously', () => {
    expect(() => runWithConcurrency([1], async x => x, 0)).toThrow(/limit must be > 0/)
    expect(() => runWithConcurrency([1], async x => x, -1)).toThrow(/limit must be > 0/)
  })

  test('preserves result order regardless of completion order', async () => {
    const items = [10, 50, 20, 30, 5]
    const results = await runWithConcurrency(items, async x => {
      await new Promise(r => setTimeout(r, x))
      return x * 2
    }, 3)
    expect(results.map(r => r.status === 'fulfilled' ? r.value : null)).toEqual([20, 100, 40, 60, 10])
  })

  test('mixed fulfilled and rejected results', async () => {
    const results = await runWithConcurrency([1, 2, 3], async x => {
      if (x === 2) throw new Error(`fail ${x}`)
      return x
    }, 2)
    expect(results[0]).toEqual({ status: 'fulfilled', value: 1 })
    expect(results[1].status).toBe('rejected')
    if (results[1].status === 'rejected') {
      expect((results[1].reason as Error).message).toBe('fail 2')
    }
    expect(results[2]).toEqual({ status: 'fulfilled', value: 3 })
  })

  test('max in-flight respects limit', async () => {
    let inFlight = 0
    let maxObserved = 0
    const items = Array.from({ length: 20 }, (_, i) => i)
    await runWithConcurrency(items, async () => {
      inFlight++
      maxObserved = Math.max(maxObserved, inFlight)
      await new Promise(r => setTimeout(r, 5))
      inFlight--
    }, 4)
    expect(maxObserved).toBeLessThanOrEqual(4)
    expect(maxObserved).toBeGreaterThan(0)
  })

  test('items.length < limit spawns only items.length workers', async () => {
    let inFlight = 0
    let maxObserved = 0
    await runWithConcurrency([1, 2], async () => {
      inFlight++
      maxObserved = Math.max(maxObserved, inFlight)
      await new Promise(r => setTimeout(r, 10))
      inFlight--
    }, 100)
    expect(maxObserved).toBe(2)
  })
})
