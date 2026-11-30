import { describe, test, expect } from 'vitest'
import { stripAnsi } from '../parseAnsi'

describe('parseAnsi', () => {
  describe('stripAnsi', () => {
    test('should return plain text unchanged', () => {
      expect(stripAnsi('hello')).toBe('hello')
    })

    test('should strip basic color codes', () => {
      expect(stripAnsi('\x1b[32mgreen\x1b[0m')).toBe('green')
    })

    test('should strip 256-color codes', () => {
      expect(stripAnsi('\x1b[38;5;123mcolored\x1b[0m')).toBe('colored')
    })

    test('should strip 24-bit (truecolor) codes', () => {
      expect(stripAnsi('\x1b[38;2;255;100;50mtruecolor\x1b[0m')).toBe('truecolor')
    })

    test('should strip multiple codes from real log line', () => {
      const input = '\x1b[32m✈️ [dashboard]\x1b[0m \x1b[32mtask finished successful!\x1b[0m'
      expect(stripAnsi(input)).toBe('✈️ [dashboard] task finished successful!')
    })

    test('should handle empty string', () => {
      expect(stripAnsi('')).toBe('')
    })

    test('should handle string with only ANSI codes', () => {
      expect(stripAnsi('\x1b[32m\x1b[0m')).toBe('')
    })
  })
})
