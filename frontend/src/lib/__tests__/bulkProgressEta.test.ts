/**
 * bulkProgressEta.test.ts — the time left of a bulk operation: none while the
 * pace says little or nothing is left, the pace so far after that.
 */
import { describe, expect, it } from 'vitest'
import { estimateRemainingMs, formatRemaining } from '../bulkProgressEta'

describe('estimateRemainingMs', () => {
  it('is null before the pace says anything', () => {
    expect(estimateRemainingMs(0, 1000, 50, 100)).toBeNull() // under 3 s
    expect(estimateRemainingMs(0, 10_000, 4, 100)).toBeNull() // under 5 finished
  })

  it('is null when nothing is left', () => {
    expect(estimateRemainingMs(0, 10_000, 100, 100)).toBeNull()
  })

  it('keeps the pace so far', () => {
    // 250 in 20 s: 750 more take 60 s.
    expect(estimateRemainingMs(0, 20_000, 250, 1000)).toBe(60_000)
  })
})

describe('formatRemaining', () => {
  it('says seconds under a minute, minutes after', () => {
    expect(formatRemaining(400)).toBe('about 1 s left')
    expect(formatRemaining(47_400)).toBe('about 47 s left')
    expect(formatRemaining(150_000)).toBe('about 3 min left')
  })
})
