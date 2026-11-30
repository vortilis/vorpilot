/**
 * parseHumanDuration.test.ts - Unit tests for Go HumanDuration parser
 *
 * Covers all Go duration.HumanDuration() output formats
 * and edge cases (empty, special values, invalid strings).
 */

import { describe, test, expect } from 'vitest'
import { parseHumanDuration } from '../parseHumanDuration'

describe('parseHumanDuration', () => {
  test('seconds only: "Xs"', () => {
    expect(parseHumanDuration('0s')).toBe(0)
    expect(parseHumanDuration('42s')).toBe(42)
    expect(parseHumanDuration('119s')).toBe(119)
  })

  test('minutes + seconds: "XmYs"', () => {
    expect(parseHumanDuration('2m30s')).toBe(2 * 60 + 30)
    expect(parseHumanDuration('9m53s')).toBe(9 * 60 + 53)
  })

  test('minutes only: "Xm"', () => {
    expect(parseHumanDuration('15m')).toBe(15 * 60)
    expect(parseHumanDuration('179m')).toBe(179 * 60)
  })

  test('hours + minutes: "XhYm"', () => {
    expect(parseHumanDuration('3h15m')).toBe(3 * 3600 + 15 * 60)
    expect(parseHumanDuration('7h59m')).toBe(7 * 3600 + 59 * 60)
  })

  test('hours only: "Xh"', () => {
    expect(parseHumanDuration('12h')).toBe(12 * 3600)
    expect(parseHumanDuration('47h')).toBe(47 * 3600)
  })

  test('days + hours: "XdYh"', () => {
    expect(parseHumanDuration('3d12h')).toBe(3 * 86400 + 12 * 3600)
    expect(parseHumanDuration('7d23h')).toBe(7 * 86400 + 23 * 3600)
  })

  test('days only: "Xd"', () => {
    expect(parseHumanDuration('15d')).toBe(15 * 86400)
    expect(parseHumanDuration('729d')).toBe(729 * 86400)
  })

  test('years + days: "XyYd"', () => {
    expect(parseHumanDuration('2y30d')).toBe(2 * 365 * 86400 + 30 * 86400)
  })

  test('years only: "Xy"', () => {
    expect(parseHumanDuration('10y')).toBe(10 * 365 * 86400)
  })

  test('returns null for empty/special values', () => {
    expect(parseHumanDuration('')).toBeNull()
    expect(parseHumanDuration('<none>')).toBeNull()
    expect(parseHumanDuration('-')).toBeNull()
    expect(parseHumanDuration('<invalid>')).toBeNull()
  })

  test('returns null for unparseable strings', () => {
    expect(parseHumanDuration('abc')).toBeNull()
    expect(parseHumanDuration('5 minutes')).toBeNull()
    expect(parseHumanDuration('5m ')).toBeNull()
    expect(parseHumanDuration(' 5m')).toBeNull()
  })
})
