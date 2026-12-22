/**
 * quantities.test.ts — exact quantities: 700m equals 0.7 (a float would not
 * say so), the binary and decimal suffixes and the exponent, whole numbers,
 * rounding up below a nano-unit, a ratio against max/min and a limit
 * against its request.
 */
import { describe, it, expect } from 'vitest'
import { compareQuantities, isNegativeQuantity, isWholeQuantity, overRatio, ratioAbove, toNano } from '../quantities'

describe('quantities', () => {
  it('compares exactly: 700m is 0.7', () => {
    expect(compareQuantities('700m', '0.7')).toBe(0)
    expect(compareQuantities('1', '999m')).toBe(1)
    expect(compareQuantities('x', '1')).toBeNull()
  })

  it('reads the suffixes and the exponent', () => {
    expect(toNano('1k')).toBe(1000n * 10n ** 9n)
    expect(toNano('1Ki')).toBe(1024n * 10n ** 9n)
    expect(compareQuantities('1M', '1e6')).toBe(0)
    expect(compareQuantities('1Mi', '1048576')).toBe(0)
    expect(compareQuantities('1.5Gi', '1536Mi')).toBe(0)
    expect(toNano('1n')).toBe(1n)
    expect(toNano('-2')).toBe(-2n * 10n ** 9n)
    expect(toNano('.5')).toBe(5n * 10n ** 8n)
    expect(toNano('')).toBeNull()
    expect(toNano('1e100')).toBeNull()
  })

  it('rounds up below a nano-unit', () => {
    expect(toNano('0.1n')).toBe(1n)
  })

  it('tells whole numbers and negatives', () => {
    expect(isWholeQuantity('1k')).toBe(true)
    expect(isWholeQuantity('2e3')).toBe(true)
    expect(isWholeQuantity('1.5')).toBe(false)
    expect(isWholeQuantity('500m')).toBe(false)
    expect(isNegativeQuantity('-1')).toBe(true)
    expect(isNegativeQuantity('0')).toBe(false)
  })

  it('checks a ratio against max/min and a limit against its request', () => {
    expect(ratioAbove('4', '250m', '1')).toBe(false)
    expect(ratioAbove('5', '250m', '1')).toBe(true)
    expect(ratioAbove('5', '0', '1')).toBe(false)
    expect(overRatio('1', '200m', '4')).toBe(true)
    expect(overRatio('800m', '200m', '4')).toBe(false)
  })
})
