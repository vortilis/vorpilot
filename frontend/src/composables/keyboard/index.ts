/**
 * Keyboard system exports.
 *
 * Provides centralized keyboard handling with:
 * - Hotkey registry (single source of truth)
 * - Layered keyboard manager (priority-based dispatch)
 * - Composables for layer registration
 */

// Types
export * from './types'

// Registry
export * from './hotkeyRegistry'

// Composables
export {
  provideKeyboardManager,
  useKeyboardManager,
  useKeyboardManagerOptional,
} from './useKeyboardManager'

export { useKeyboardLayer, createHandlers } from './useKeyboardLayer'

export { useGlobalKeyboard } from './useGlobalKeyboard'

export { usePanelKeyboard } from './usePanelKeyboard'

export { useQuickAccessKeyboard } from './useQuickAccessKeyboard'
