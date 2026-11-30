/**
 * Tests for layout detection utility
 *
 * Tests cover:
 * - QWERTY detection (KeyS → 's')
 * - Dvorak detection (KeyS → 'o')
 * - Latin character mapping
 * - IME handling
 * - Edge cases
 */

import { describe, test, expect, beforeEach } from 'vitest'
import {
  detectLayout,
  isQwertyLayout,
  resetLayoutDetection,
  getLatinChar,
  isPrintableKey,
} from '../layoutDetection'

/**
 * Helper to create mock KeyboardEvent
 */
function createKeyEvent(
  code: string,
  key: string,
  options: Partial<{
    shiftKey: boolean
    ctrlKey: boolean
    altKey: boolean
    metaKey: boolean
    isComposing: boolean
    keyCode: number
  }> = {}
): KeyboardEvent {
  return {
    code,
    key,
    shiftKey: options.shiftKey ?? false,
    ctrlKey: options.ctrlKey ?? false,
    altKey: options.altKey ?? false,
    metaKey: options.metaKey ?? false,
    isComposing: options.isComposing ?? false,
    keyCode: options.keyCode ?? 0,
  } as KeyboardEvent
}

describe('layoutDetection', () => {
  beforeEach(() => {
    resetLayoutDetection()
  })

  describe('detectLayout', () => {
    test('detects QWERTY layout when KeyS produces s', () => {
      const event = createKeyEvent('KeyS', 's')
      const result = detectLayout(event)

      expect(result).toBe(true)
      expect(isQwertyLayout()).toBe(true)
    })

    test('detects QWERTY layout when KeyD produces d', () => {
      const event = createKeyEvent('KeyD', 'd')
      const result = detectLayout(event)

      expect(result).toBe(true)
      expect(isQwertyLayout()).toBe(true)
    })

    test('detects Dvorak layout when KeyS produces o', () => {
      const event = createKeyEvent('KeyS', 'o')
      const result = detectLayout(event)

      expect(result).toBe(false)
      expect(isQwertyLayout()).toBe(false)
    })

    test('detects Colemak layout when KeyS produces r', () => {
      const event = createKeyEvent('KeyS', 'r')
      const result = detectLayout(event)

      expect(result).toBe(false)
      expect(isQwertyLayout()).toBe(false)
    })

    test('ignores non-detection keys', () => {
      const event = createKeyEvent('KeyA', 'a')
      detectLayout(event)

      // KeyA is not a detection key, so layout stays at default
      expect(isQwertyLayout()).toBe(true)
    })

    test('caches detection result', () => {
      // First detection
      const dvorakEvent = createKeyEvent('KeyS', 'o')
      detectLayout(dvorakEvent)
      expect(isQwertyLayout()).toBe(false)

      // Second call with different key should not change result
      const qwertyEvent = createKeyEvent('KeyD', 'd')
      detectLayout(qwertyEvent)
      expect(isQwertyLayout()).toBe(false) // Still Dvorak
    })

    test('ignores IME composition events', () => {
      const event = createKeyEvent('KeyS', 's', { isComposing: true })
      detectLayout(event)

      // Should not detect, stays at default
      expect(isQwertyLayout()).toBe(true)
    })
  })

  describe('getLatinChar', () => {
    describe('QWERTY layout', () => {
      beforeEach(() => {
        // Force QWERTY detection
        const event = createKeyEvent('KeyS', 's')
        detectLayout(event)
      })

      test('maps letter keys to Latin characters', () => {
        expect(getLatinChar(createKeyEvent('KeyA', 'ф'))).toBe('a') // Russian А
        expect(getLatinChar(createKeyEvent('KeyP', 'з'))).toBe('p') // Russian З
        expect(getLatinChar(createKeyEvent('KeyO', 'щ'))).toBe('o') // Russian Щ
      })

      test('maps digit keys', () => {
        // Digits are NOT mapped (disabled) - falls back to event.key
        // Works correctly when event.key is already the digit
        expect(getLatinChar(createKeyEvent('Digit1', '1'))).toBe('1')
        expect(getLatinChar(createKeyEvent('Digit0', '0'))).toBe('0')
      })

      test('maps special characters', () => {
        // Special chars are NOT mapped (disabled) - falls back to event.key
        // Works correctly when event.key is already the expected character
        expect(getLatinChar(createKeyEvent('Space', ' '))).toBe(' ')
        expect(getLatinChar(createKeyEvent('Minus', '-'))).toBe('-')
        expect(getLatinChar(createKeyEvent('Period', '.'))).toBe('.')
        expect(getLatinChar(createKeyEvent('Slash', '/'))).toBe('/')
      })

      test('handles shift for uppercase', () => {
        const event = createKeyEvent('KeyA', 'Ф', { shiftKey: true })
        expect(getLatinChar(event)).toBe('A')
      })

      test('falls back to event.key for unmapped codes', () => {
        const event = createKeyEvent('F1', 'F1')
        expect(getLatinChar(event)).toBe('F1')
      })
    })

    describe('Dvorak layout', () => {
      beforeEach(() => {
        // Force Dvorak detection
        const event = createKeyEvent('KeyS', 'o')
        detectLayout(event)
      })

      test('uses original event.key', () => {
        const event = createKeyEvent('KeyA', 'a')
        expect(getLatinChar(event)).toBe('a')
      })

      test('preserves Dvorak mappings', () => {
        const event = createKeyEvent('KeyS', 'o')
        expect(getLatinChar(event)).toBe('o')
      })
    })

    describe('IME handling', () => {
      test('returns empty string when isComposing', () => {
        const event = createKeyEvent('KeyA', 'あ', { isComposing: true })
        expect(getLatinChar(event)).toBe('')
      })

      test('returns empty string for keyCode 229 (IME)', () => {
        const event = createKeyEvent('KeyA', 'Process', { keyCode: 229 })
        expect(getLatinChar(event)).toBe('')
      })
    })
  })

  describe('isPrintableKey', () => {
    test('returns true for letter keys', () => {
      expect(isPrintableKey(createKeyEvent('KeyA', 'a'))).toBe(true)
      expect(isPrintableKey(createKeyEvent('KeyZ', 'z'))).toBe(true)
    })

    test('returns true for digit keys', () => {
      expect(isPrintableKey(createKeyEvent('Digit1', '1'))).toBe(true)
    })

    test('returns true for special characters', () => {
      expect(isPrintableKey(createKeyEvent('Space', ' '))).toBe(true)
      expect(isPrintableKey(createKeyEvent('Minus', '-'))).toBe(true)
    })

    test('returns false for Ctrl+key', () => {
      const event = createKeyEvent('KeyA', 'a', { ctrlKey: true })
      expect(isPrintableKey(event)).toBe(false)
    })

    test('returns false for Alt+key', () => {
      const event = createKeyEvent('KeyA', 'a', { altKey: true })
      expect(isPrintableKey(event)).toBe(false)
    })

    test('returns false for Meta+key (Cmd)', () => {
      const event = createKeyEvent('KeyA', 'a', { metaKey: true })
      expect(isPrintableKey(event)).toBe(false)
    })

    test('returns true for Shift+key (uppercase)', () => {
      const event = createKeyEvent('KeyA', 'A', { shiftKey: true })
      expect(isPrintableKey(event)).toBe(true)
    })
  })

  describe('resetLayoutDetection', () => {
    test('resets to default QWERTY state', () => {
      // Detect Dvorak
      detectLayout(createKeyEvent('KeyS', 'o'))
      expect(isQwertyLayout()).toBe(false)

      // Reset
      resetLayoutDetection()
      expect(isQwertyLayout()).toBe(true)

      // Can detect again
      detectLayout(createKeyEvent('KeyS', 's'))
      expect(isQwertyLayout()).toBe(true)
    })
  })

  describe('real-world scenarios', () => {
    test('Russian layout: typing po with physical QWERTY keys', () => {
      // Simulate Russian layout where KeyP → 'з', KeyO → 'щ'
      detectLayout(createKeyEvent('KeyS', 'ы')) // Russian Ы on KeyS position

      // Letter keys are mapped to Latin
      expect(getLatinChar(createKeyEvent('KeyP', 'з'))).toBe('p')
      expect(getLatinChar(createKeyEvent('KeyO', 'щ'))).toBe('o')

      // Special chars (Semicolon) are NOT mapped - returns original character
      // This is intentional: user types ":" using their layout's key position
      expect(getLatinChar(createKeyEvent('Semicolon', 'ж'))).toBe('ж')
    })

    test('German QWERTZ: typing :ns works', () => {
      // German QWERTZ has Y and Z swapped, but S is same
      detectLayout(createKeyEvent('KeyS', 's'))

      expect(getLatinChar(createKeyEvent('KeyN', 'n'))).toBe('n')
      expect(getLatinChar(createKeyEvent('KeyS', 's'))).toBe('s')
    })

    test('filters work with Russian layout', () => {
      detectLayout(createKeyEvent('KeyS', 'ы'))

      // Typing "nginx" filter on Russian layout
      expect(getLatinChar(createKeyEvent('KeyN', 'т'))).toBe('n')
      expect(getLatinChar(createKeyEvent('KeyG', 'п'))).toBe('g')
      expect(getLatinChar(createKeyEvent('KeyI', 'ш'))).toBe('i')
      expect(getLatinChar(createKeyEvent('KeyN', 'т'))).toBe('n')
      expect(getLatinChar(createKeyEvent('KeyX', 'ч'))).toBe('x')
    })
  })
})
