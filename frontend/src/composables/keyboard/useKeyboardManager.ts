/**
 * Keyboard Manager - Central keyboard event dispatcher.
 *
 * Uses layered architecture with priority-based handling.
 * Higher priority layers catch events first.
 *
 * Usage:
 * 1. Call provideKeyboardManager() in App.vue (once)
 * 2. Call useKeyboardManager() in child components to access
 */

import { ref, provide, inject, onMounted, onUnmounted, type InjectionKey } from 'vue'
import type {
  KeyboardManager,
  KeyboardLayer,
  LayerId,
  HandlerContext,
  HotkeyContext,
  HotkeyCategory,
} from './types'
import { hotkeyRegistry, buildKeyIdFromEvent, buildKeyId } from './hotkeyRegistry'

// ═══════════════════════════════════════════════════════════════════════════
// Injection Key
// ═══════════════════════════════════════════════════════════════════════════

const KEYBOARD_MANAGER_KEY: InjectionKey<KeyboardManager> = Symbol('keyboard-manager')

// ═══════════════════════════════════════════════════════════════════════════
// Provider Composable
// ═══════════════════════════════════════════════════════════════════════════

/**
 * Provide KeyboardManager to component tree.
 * Call once in App.vue or root layout component.
 */
export function provideKeyboardManager(): KeyboardManager {
  // Registered layers (string key for dynamic IDs like 'dialog-1')
  const layers = ref<Map<string, KeyboardLayer>>(new Map())

  // Handler context (focused resource, etc.)
  const handlerContext = ref<HandlerContext>({
    isInputFocused: false,
  })

  /**
   * Check if an input element is currently focused.
   * Used to skip hotkeys when user is typing.
   */
  function isInputFocused(): boolean {
    const active = document.activeElement
    if (!active) return false

    // A read-only textarea counts too: the log output and the manifest in view
    // mode keep their focus in one, and their copy, select-all and arrow keys
    // must not fall through to the table underneath.
    return (
      active.tagName === 'INPUT' ||
      active.tagName === 'TEXTAREA' ||
      active.getAttribute('contenteditable') === 'true'
    )
  }

  /**
   * Check if key is a special key that can work in input.
   * Only these keys have allowInInput: true in the registry.
   */
  function isSpecialKey(code: string): boolean {
    return (
      code === 'Escape' ||
      code === 'Enter' ||
      code === 'Tab' ||
      code.startsWith('Arrow') ||
      code.startsWith('F') // F1-F12
    )
  }

  /**
   * Handle keydown event.
   * Dispatches to layers in priority order (highest first).
   */
  function handleKeyDown(event: KeyboardEvent) {
    // Update input focus state
    const inputFocused = isInputFocused()
    handlerContext.value.isInputFocused = inputFocused

    // Early bail-out: when typing in input, only process modifier combos or special keys
    // This avoids expensive layer processing for every character typed
    // Note: ctrlKey/metaKey included for hotkeys like Cmd+S (cluster shell)
    if (inputFocused) {
      const hasModifier = event.ctrlKey || event.metaKey || event.altKey || event.shiftKey
      if (!hasModifier && !isSpecialKey(event.code)) {
        return // Let input handle regular character input
      }
    }

    // Build key ID from event
    const keyId = buildKeyIdFromEvent(event)

    // Get sorted layers by priority (descending)
    const sortedLayers = Array.from(layers.value.values())
      .filter((l) => l.enabled)
      .sort((a, b) => b.priority - a.priority)

    // Try each layer in priority order
    for (const layer of sortedLayers) {
      // Try specific handler first, then wildcard
      const handler = layer.handlers.get(keyId) ?? layer.handlers.get('*')
      const isWildcard = !layer.handlers.has(keyId) && layer.handlers.has('*')

      if (handler) {
        // Skip hotkeyRegistry lookup for wildcard handlers
        // (wildcard handlers manage allowInInput internally via isInputFocused check)
        if (!isWildcard) {
          // Find hotkey definition to check allowInInput
          // Must match BOTH keyId AND context to avoid false positives
          // (e.g., global.escape vs table.escape both use Escape key)
          const context = layer.hotkeyContext ?? layer.id
          const hotkey = hotkeyRegistry.find((h) => {
            // Match context (the layer's hotkey context, by default its id)
            if (h.context !== context) return false
            // Match key combination
            return buildKeyId(h) === keyId
          })

          // Skip if input is focused and hotkey doesn't allow it
          if (inputFocused && !hotkey?.allowInInput) {
            continue
          }
        }

        // Call handler with context
        const handled = handler(event, handlerContext.value)

        // 'pass' → block lower layers but let DOM handle (no preventDefault)
        // true/void → block lower layers AND preventDefault
        // false → let event bubble to lower layers
        if (handled === 'pass') {
          // Block other layers but allow DOM to handle event
          return
        } else if (handled !== false) {
          // Block everything (preventDefault + stopPropagation)
          event.preventDefault()
          event.stopPropagation()
          return
        }
      }
    }
  }

  // Setup global listener
  onMounted(() => {
    window.addEventListener('keydown', handleKeyDown, { capture: true })
  })

  onUnmounted(() => {
    window.removeEventListener('keydown', handleKeyDown, { capture: true })
  })

  // Build manager interface
  const manager: KeyboardManager = {
    registerLayer(layer: KeyboardLayer) {
      layers.value.set(layer.id, layer)
    },

    unregisterLayer(id: LayerId | string) {
      layers.value.delete(id)
    },

    setLayerEnabled(id: LayerId | string, enabled: boolean) {
      const layer = layers.value.get(id)
      if (layer) {
        layer.enabled = enabled
      }
    },

    getHotkeys() {
      return [...hotkeyRegistry]
    },

    getHotkeysByContext(context: HotkeyContext) {
      return hotkeyRegistry.filter((h) => h.context === context)
    },

    getHotkeysByCategory(category: HotkeyCategory) {
      return hotkeyRegistry.filter((h) => h.category === category)
    },

    setHandlerContext(context: Partial<HandlerContext>) {
      handlerContext.value = {
        ...handlerContext.value,
        ...context,
      }
    },

    getLayerCount() {
      return layers.value.size
    },
  }

  // Provide to children
  provide(KEYBOARD_MANAGER_KEY, manager)

  return manager
}

// ═══════════════════════════════════════════════════════════════════════════
// Consumer Composable
// ═══════════════════════════════════════════════════════════════════════════

/**
 * Access KeyboardManager from component tree.
 * Requires provideKeyboardManager() to be called in a parent.
 */
export function useKeyboardManager(): KeyboardManager {
  const manager = inject(KEYBOARD_MANAGER_KEY)

  if (!manager) {
    throw new Error(
      '[useKeyboardManager] KeyboardManager not provided. ' +
        'Call provideKeyboardManager() in App.vue or root layout.'
    )
  }

  return manager
}

/**
 * Optional access to KeyboardManager.
 * Returns undefined if not provided (for components that work standalone).
 */
export function useKeyboardManagerOptional(): KeyboardManager | undefined {
  return inject(KEYBOARD_MANAGER_KEY)
}
