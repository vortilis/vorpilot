/**
 * formatAge.test.ts - Unit tests for formatAge utility
 *
 * Tests boundary values between time units, negative values,
 * zero, and large numbers.
 */

import { describe, test, expect } from 'vitest'
import { formatAge } from '../formatAge'

describe('formatAge', () => {
  test('negative delta → "0s"', () => {
    expect(formatAge(-1000)).toBe('0s')
    expect(formatAge(-1)).toBe('0s')
  })

  test('zero → "0s"', () => {
    expect(formatAge(0)).toBe('0s')
  })

  test('seconds range (0-59s)', () => {
    expect(formatAge(500)).toBe('0s')      // 0.5s rounds down
    expect(formatAge(1000)).toBe('1s')
    expect(formatAge(42_000)).toBe('42s')
    expect(formatAge(59_999)).toBe('59s')  // just under 60s
  })

  test('minutes range (1-59m)', () => {
    expect(formatAge(60_000)).toBe('1m')
    expect(formatAge(9 * 60_000 + 53_000)).toBe('9m')  // 9m53s → "9m"
    expect(formatAge(59 * 60_000 + 59_000)).toBe('59m') // 59m59s → "59m"
  })

  test('hours range (1-23h)', () => {
    expect(formatAge(60 * 60_000)).toBe('1h')
    expect(formatAge(3 * 60 * 60_000 + 30 * 60_000)).toBe('3h') // 3h30m → "3h"
    expect(formatAge(23 * 60 * 60_000 + 59 * 60_000)).toBe('23h')
  })

  test('days range (1d+)', () => {
    expect(formatAge(24 * 60 * 60_000)).toBe('1d')
    expect(formatAge(14 * 24 * 60 * 60_000)).toBe('14d')
    expect(formatAge(365 * 24 * 60 * 60_000)).toBe('365d')
  })

  test('large values', () => {
    // ~3 years
    expect(formatAge(1000 * 24 * 60 * 60_000)).toBe('1000d')
  })
})
