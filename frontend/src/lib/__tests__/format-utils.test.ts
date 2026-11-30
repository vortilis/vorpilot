/**
 * Tests for format-utils.ts — shared formatting utilities.
 */
import { describe, test, expect } from 'vitest'
import { formatBytes } from '../format-utils'

describe('formatBytes', () => {
  test('returns default zeroLabel for 0 bytes', () => {
    expect(formatBytes(0)).toBe('0 B')
  })

  test('returns custom zeroLabel when provided', () => {
    expect(formatBytes(0, '-')).toBe('-')
  })

  test('returns zeroLabel for negative values', () => {
    expect(formatBytes(-1)).toBe('0 B')
  })

  test('returns zeroLabel for NaN', () => {
    expect(formatBytes(NaN)).toBe('0 B')
  })

  test('returns zeroLabel for Infinity', () => {
    expect(formatBytes(Infinity)).toBe('0 B')
  })

  test('formats bytes correctly', () => {
    expect(formatBytes(512)).toBe('512.0 B')
  })

  test('formats KB correctly', () => {
    expect(formatBytes(1024)).toBe('1.0 KB')
  })

  test('formats MB correctly', () => {
    expect(formatBytes(1048576)).toBe('1.0 MB')
  })

  test('formats GB correctly', () => {
    expect(formatBytes(1073741824)).toBe('1.0 GB')
  })

  test('formats TB correctly', () => {
    expect(formatBytes(1099511627776)).toBe('1.0 TB')
  })

  test('clamps to TB for very large values', () => {
    // 2^50 = 1125899906842624 bytes — should show TB
    expect(formatBytes(1125899906842624)).toContain('TB')
  })

  test('handles fractional sizes', () => {
    expect(formatBytes(1536)).toBe('1.5 KB')
  })
})
