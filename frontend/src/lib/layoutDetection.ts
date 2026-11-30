/**
 * Layout Detection - Force Latin input regardless of keyboard layout
 *
 * Problem: User with Russian/Arabic/Chinese layout presses `:po` but the layout types the Cyrillic letters on those keys
 * Solution: Use `event.code` (physical key) instead of `event.key` (layout char)
 *
 * Key concepts:
 * - QWERTY-compatible layouts (RU, DE, FR, AR): use event.code → latin
 * - Dvorak/Colemak: detected by KeyS → 's' check, fallback to event.key
 * - IME (Chinese/Japanese): skip via event.isComposing check
 *
 * Usage:
 *   import { getLatinChar, isQwertyLayout } from '@/lib/layoutDetection'
 *
 *   function handleKeyDown(event: KeyboardEvent) {
 *     if (event.isComposing) return // IME in progress
 *     const char = getLatinChar(event)
 *     // char is always latin (or original for non-QWERTY)
 *   }
 */

/**
 * Physical key code → Latin character mapping (QWERTY layout)
 */
const CODE_TO_LATIN: Record<string, string> = {
  // Letters
  KeyA: 'a',
  KeyB: 'b',
  KeyC: 'c',
  KeyD: 'd',
  KeyE: 'e',
  KeyF: 'f',
  KeyG: 'g',
  KeyH: 'h',
  KeyI: 'i',
  KeyJ: 'j',
  KeyK: 'k',
  KeyL: 'l',
  KeyM: 'm',
  KeyN: 'n',
  KeyO: 'o',
  KeyP: 'p',
  KeyQ: 'q',
  KeyR: 'r',
  KeyS: 's',
  KeyT: 't',
  KeyU: 'u',
  KeyV: 'v',
  KeyW: 'w',
  KeyX: 'x',
  KeyY: 'y',
  KeyZ: 'z',
  // Digits - DISABLED
  // Reason: On non-Latin layouts (RU, AR), digits may produce different symbols
  // when Shift is pressed (e.g., Shift+2 → "№" on RU vs "@" on EN).
  // Forcing Latin digits breaks user expectation for filter input like "pod-123".
  // Re-enable after testing with real users on RU/AR layouts.
  // Digit0: '0', Digit1: '1', ... Digit9: '9',

  // Special characters - DISABLED
  // Reason: These keys vary significantly across layouts:
  // - Minus/Period/Comma positions differ on DE, FR layouts
  // - Quote/Semicolon swap on some layouts
  // - User typing "ns kube-system" expects their layout's hyphen position
  // Re-enable selectively if specific characters cause issues.
  // Space: ' ', Minus: '-', Period: '.', Comma: ',', Slash: '/', etc.
}

/**
 * Expected mappings for QWERTY-compatible layouts.
 * If KeyS produces 's', the layout is QWERTY-compatible.
 * If KeyS produces 'o', it's Dvorak.
 */
const QWERTY_EXPECTED: Record<string, string> = {
  KeyS: 's',
  KeyD: 'd',
  KeyF: 'f',
}

// Module-level state for layout detection
let layoutDetected = false
let isQwerty = true // Default assumption: QWERTY-compatible

/**
 * Detect keyboard layout type on first keydown.
 * Checks if physical keys produce expected QWERTY characters.
 *
 * IMPORTANT: Only detect based on LATIN characters.
 * Non-Latin characters (Cyrillic, Arabic, etc.) are ignored because
 * those layouts are QWERTY-compatible (same physical key positions).
 *
 * @param event - KeyboardEvent from keydown
 * @returns true if QWERTY-compatible, false for Dvorak/Colemak
 */
export function detectLayout(event: KeyboardEvent): boolean {
  // Skip if already detected or if IME is composing
  if (layoutDetected || event.isComposing) {
    return isQwerty
  }

  const code = event.code
  const expected = QWERTY_EXPECTED[code]

  // Only check specific keys that differ between layouts
  if (expected) {
    const actual = event.key.toLowerCase()

    // Only detect based on Latin a-z characters
    // Non-Latin (Cyrillic, Arabic, etc.) = QWERTY-compatible, don't change state
    if (!/^[a-z]$/.test(actual)) {
      return isQwerty
    }

    // Latin character detected - now we can determine layout
    if (actual !== expected) {
      // KeyS → 'o' (Dvorak) or KeyS → 'r' (Colemak)
      isQwerty = false
      layoutDetected = true
      console.log(`[LayoutDetection] Detected non-QWERTY layout: ${code} → '${actual}' (expected '${expected}')`)
    } else {
      // KeyS → 's' = QWERTY confirmed
      isQwerty = true
      layoutDetected = true
      console.log(`[LayoutDetection] Detected QWERTY-compatible layout`)
    }
  }

  return isQwerty
}

/**
 * Check if current layout is QWERTY-compatible.
 * Returns true until proven otherwise (safe default for non-latin layouts).
 */
export function isQwertyLayout(): boolean {
  return isQwerty
}

/**
 * Reset layout detection state.
 * Useful for testing or when user might have changed layout.
 */
export function resetLayoutDetection(): void {
  layoutDetected = false
  isQwerty = true
}

/**
 * Get Latin character from keyboard event, regardless of active layout.
 *
 * For QWERTY-compatible layouts (including RU, DE, FR, AR):
 * - Uses event.code to get physical key position
 * - Maps to Latin character via CODE_TO_LATIN
 *
 * For Dvorak/Colemak:
 * - Falls back to event.key (user expects their layout to work)
 *
 * @param event - KeyboardEvent from keydown
 * @returns Latin character or original key for unmapped codes
 */
export function getLatinChar(event: KeyboardEvent): string {
  // Detect layout on first applicable keypress
  detectLayout(event)

  // IME composition - return empty, let IME handle it
  if (event.isComposing || event.keyCode === 229) {
    return ''
  }

  // Non-QWERTY layout (Dvorak/Colemak) - use original key
  if (!isQwerty) {
    return event.key
  }

  // QWERTY-compatible - map physical key to Latin
  const latin = CODE_TO_LATIN[event.code]
  if (latin !== undefined) {
    // Apply shift for uppercase
    if (event.shiftKey && latin.length === 1 && /[a-z]/.test(latin)) {
      return latin.toUpperCase()
    }
    return latin
  }

  // Unknown code - fallback to original key
  return event.key
}

/**
 * Check if the event is a printable character input.
 * Excludes modifiers, function keys, etc.
 */
export function isPrintableKey(event: KeyboardEvent): boolean {
  // Skip if modifier keys are pressed (except Shift)
  if (event.ctrlKey || event.altKey || event.metaKey) {
    return false
  }

  // Check if it's a single character or mapped code
  const code = event.code
  return (
    code in CODE_TO_LATIN ||
    (event.key.length === 1 && !event.ctrlKey && !event.altKey && !event.metaKey)
  )
}
