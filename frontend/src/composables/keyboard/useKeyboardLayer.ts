/**
 * useKeyboardLayer - Register a keyboard layer in a component.
 *
 * Automatically registers on mount and unregisters on unmount.
 * Maps hotkey IDs to handler functions.
 *
 * Usage:
 * ```ts
 * useKeyboardLayer({
 *   id: 'table',
 *   handlers: {
 *     'table.moveDown': () => moveFocus(1),
 *     'table.moveUp': () => moveFocus(-1),
 *   },
 * })
 * ```
 */

import { onMounted, onUnmounted, watch, toValue } from 'vue'
import { useKeyboardManager } from './useKeyboardManager'
import type { LayerId, KeyHandler, UseKeyboardLayerOptions } from './types'
import { LAYER_PRIORITIES } from './types'
import { hotkeyRegistry, buildKeyId } from './hotkeyRegistry'

// ═══════════════════════════════════════════════════════════════════════════
// Main Composable
// ═══════════════════════════════════════════════════════════════════════════

/**
 * Register a keyboard layer with handlers.
 * Layer is automatically managed on mount/unmount.
 */
export function useKeyboardLayer(options: UseKeyboardLayerOptions) {
  const manager = useKeyboardManager()
  const priority = LAYER_PRIORITIES[options.id]

  /**
   * Build handlers map from hotkey IDs.
   * Looks up hotkey definitions to get key combinations.
   * Supports multiple keys per hotkey (e.g., Backquote + IntlBackslash for ISO/ANSI).
   */
  function buildHandlersMap(): Map<string, KeyHandler> {
    const map = new Map<string, KeyHandler>()

    for (const [hotkeyId, handler] of Object.entries(options.handlers)) {
      const hotkey = hotkeyRegistry.find((h) => h.id === hotkeyId)

      if (!hotkey) {
        console.warn(`[useKeyboardLayer] Unknown hotkey id: ${hotkeyId}`)
        continue
      }

      // Register handler for ALL keys in the hotkey definition.
      // When multiple hotkeys share the same keyId (e.g., Shift+S for exec/suspend/scale
      // on different resourceTypes), chain handlers so each gets a chance to run.
      for (const key of hotkey.keys) {
        const keyId = buildKeyId({ keys: [key], modifiers: hotkey.modifiers })
        const existing = map.get(keyId)
        if (existing) {
          // Chain: try existing first, if it returns false try new handler
          const chained = existing
          map.set(keyId, (event, ctx) => {
            const result = chained(event, ctx)
            if (result === false) return handler(event, ctx)
            return result
          })
        } else {
          map.set(keyId, handler)
        }
      }
    }

    return map
  }

  /** Register layer with manager */
  function register() {
    manager.registerLayer({
      id: options.id,
      hotkeyContext: options.hotkeyContext,
      priority,
      handlers: buildHandlersMap(),
      enabled: true,
    })
  }

  /** Unregister layer from manager */
  function unregister() {
    manager.unregisterLayer(options.id)
  }

  // Lifecycle management
  onMounted(() => {
    const isEnabled = toValue(options.enabled) ?? true
    if (isEnabled) {
      register()
    }
  })

  onUnmounted(() => {
    unregister()
  })

  // Watch enabled state if reactive
  if (options.enabled !== undefined) {
    watch(
      () => toValue(options.enabled),
      (enabled) => {
        if (enabled) {
          register()
        } else {
          unregister()
        }
      }
    )
  }

  // Return control functions
  return {
    /** Enable the layer */
    enable() {
      manager.setLayerEnabled(options.id, true)
    },

    /** Disable the layer */
    disable() {
      manager.setLayerEnabled(options.id, false)
    },

    /** Check if layer is registered */
    isRegistered() {
      return true // TODO: Add method to manager to check
    },
  }
}

// ═══════════════════════════════════════════════════════════════════════════
// Utility: Create Layer Handler
// ═══════════════════════════════════════════════════════════════════════════

/**
 * Helper to create type-safe handler record.
 * Provides autocomplete for hotkey IDs.
 */
export function createHandlers<T extends LayerId>(
  _layer: T,
  handlers: Record<string, KeyHandler>
): Record<string, KeyHandler> {
  return handlers
}
