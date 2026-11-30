/**
 * Hotkey Registry - Single source of truth for all keyboard shortcuts.
 *
 * Assembles hotkey definitions from domain-specific data files:
 *   - hotkeys-navigation.ts: global, quickAccess, table, panel, command, dialog
 *   - hotkeys-actions.ts: resource actions, namespace actions, macros
 *
 * Used by:
 * - KeyboardManager for handling events
 * - HelpModal for displaying shortcuts
 * - useKeyboardLayer for mapping hotkey IDs to handlers
 */

import type { HotkeyDefinition, HotkeyCategory, HotkeyContext } from './types'
import { extractSimpleName } from '@/lib/resourceUtils'
import { isMac } from '@/composables/usePlatform'

/** Cached platform check — evaluated once at module load */
const platformIsMac = isMac()

// Hotkey definitions (pure data)
import {
  globalHotkeys,
  quickAccessHotkeys,
  tableHotkeys,
  panelHotkeys,
  commandHotkeys,
  dialogHotkeys,
} from './hotkeys-navigation'
import {
  resourceActionHotkeys,
  macroHotkeys,
  macroUndeployHotkeys,
} from './hotkeys-actions'

// ═══════════════════════════════════════════════════════════════════════════
// Registry Assembly
// ═══════════════════════════════════════════════════════════════════════════

export const hotkeyRegistry: readonly HotkeyDefinition[] = [
  ...globalHotkeys,
  ...quickAccessHotkeys,
  ...tableHotkeys,
  ...resourceActionHotkeys,
  ...panelHotkeys,
  ...commandHotkeys,
  ...dialogHotkeys,
  ...macroHotkeys,
  ...macroUndeployHotkeys,
] as const

// ═══════════════════════════════════════════════════════════════════════════
// Helper Functions
// ═══════════════════════════════════════════════════════════════════════════

/** Get hotkeys by context (internal — useKeyboardManager reimplements inline) */
function getHotkeysByContext(context: HotkeyContext): HotkeyDefinition[] {
  return hotkeyRegistry.filter((h) => h.context === context)
}

/** Get hotkeys by category (internal — useKeyboardManager reimplements inline) */
function getHotkeysByCategory(category: HotkeyCategory): HotkeyDefinition[] {
  return hotkeyRegistry.filter((h) => h.category === category)
}

/** Get hotkey by id */
export function getHotkeyById(id: string): HotkeyDefinition | undefined {
  return hotkeyRegistry.find((h) => h.id === id)
}

// ═══════════════════════════════════════════════════════════════════════════
// Action Helpers (for toolbar and context menu)
// ═══════════════════════════════════════════════════════════════════════════

/**
 * Check if a hotkey is allowed for a given resource type.
 * Blacklist (excludeResourceTypes) takes precedence over whitelist (resourceTypes).
 * Normalizes resourceType to handle both 'cronjobs' and 'batch.cronjobs' formats.
 */
function isResourceTypeAllowed(hotkey: HotkeyDefinition, resourceType: string): boolean {
  const simpleName = extractSimpleName(resourceType)
  if (hotkey.excludeResourceTypes?.includes(simpleName) || hotkey.excludeResourceTypes?.includes(resourceType)) {
    return false
  }
  if (!hotkey.resourceTypes) return true
  return hotkey.resourceTypes.includes(simpleName) || hotkey.resourceTypes.includes(resourceType)
}

/**
 * Get action hotkeys available for a resource type.
 * Returns only 'resource-action' context hotkeys allowed for the given type.
 */
export function getActionsForResourceType(resourceType: string): HotkeyDefinition[] {
  return hotkeyRegistry.filter((h) => {
    if (h.context !== 'resource-action') return false
    return isResourceTypeAllowed(h, resourceType)
  })
}

/**
 * Check if action is available for resource type.
 */
export function isActionAvailable(hotkeyId: string, resourceType: string): boolean {
  const hotkey = getHotkeyById(hotkeyId)
  if (!hotkey) return false
  if (hotkey.context !== 'resource-action') return false
  return isResourceTypeAllowed(hotkey, resourceType)
}

/**
 * Check if action supports bulk operations.
 */
export function actionSupportsBulk(hotkeyId: string): boolean {
  const hotkey = getHotkeyById(hotkeyId)
  return hotkey?.supportsBulk ?? false
}

/** Get all unique categories (for Help modal sections) */
export function getAllCategories(): HotkeyCategory[] {
  const categories = new Set<HotkeyCategory>()
  for (const hotkey of hotkeyRegistry) {
    categories.add(hotkey.category)
  }
  // Return in display order
  const order: HotkeyCategory[] = ['Actions', 'Common', 'Quick Access', 'Macro', 'Navigation', 'Selection', 'Commands', 'Dialog', 'Panel', 'Global']
  return order.filter((c) => categories.has(c))
}

/**
 * Format hotkey for display (e.g., "Ctrl+J", "Shift+:", "Delete").
 * Converts KeyCode to human-readable format.
 * If hotkey has custom keyDisplay, returns that instead.
 */
export function formatHotkey(hotkey: HotkeyDefinition): string {
  // Custom display overrides default formatting
  if (hotkey.keyDisplay) {
    return hotkey.keyDisplay
  }

  const parts: string[] = []

  if (hotkey.modifiers?.ctrl) parts.push(platformIsMac ? '⌘' : 'Ctrl')
  if (hotkey.modifiers?.shift) parts.push('⇧')
  if (hotkey.modifiers?.alt) parts.push(platformIsMac ? '⌥' : 'Alt')

  // Convert KeyCode to readable format
  const key = hotkey.keys[0]
  const keyDisplay = formatKeyCode(key)

  parts.push(keyDisplay)

  return parts.join('+')
}

/** Convert KeyCode to display string (internal — only called by formatHotkey) */
function formatKeyCode(code: string): string {
  // Special keys
  const specialKeys: Record<string, string> = {
    ArrowUp: '↑',
    ArrowDown: '↓',
    ArrowLeft: '←',
    ArrowRight: '→',
    Escape: 'Esc',
    Enter: 'Enter',
    Space: 'Space',
    Tab: 'Tab',
    Backspace: '⌫',
    Delete: 'Del',
    Home: 'Home',
    End: 'End',
    PageUp: 'PgUp',
    PageDown: 'PgDn',
    Semicolon: ':',
    Slash: '/',
    Backquote: '`',
    IntlBackslash: '`', // ISO keyboard (same display as Backquote)
    Equal: '=',
  }

  if (code in specialKeys) {
    return specialKeys[code]
  }

  // KeyX -> X
  if (code.startsWith('Key')) {
    return code.slice(3)
  }

  // DigitX -> X
  if (code.startsWith('Digit')) {
    return code.slice(5)
  }

  // FX -> FX
  if (code.startsWith('F') && /^F\d+$/.test(code)) {
    return code
  }

  return code
}

/**
 * Build key ID string from hotkey definition.
 * Format: 'modifier+modifier+KeyCode' (e.g., 'ctrl+KeyA', 'shift+Semicolon')
 */
export function buildKeyId(hotkey: Pick<HotkeyDefinition, 'keys' | 'modifiers'>): string {
  const parts: string[] = []

  if (hotkey.modifiers?.ctrl) parts.push('ctrl')
  if (hotkey.modifiers?.shift) parts.push('shift')
  if (hotkey.modifiers?.alt) parts.push('alt')

  parts.push(hotkey.keys[0])

  return parts.join('+')
}

/**
 * Build key ID string from KeyboardEvent.
 * Normalizes Ctrl/Cmd to 'ctrl'.
 */
export function buildKeyIdFromEvent(event: KeyboardEvent): string {
  const parts: string[] = []

  // Normalize Ctrl (Windows/Linux) and Cmd (Mac)
  if (event.ctrlKey || event.metaKey) parts.push('ctrl')
  if (event.shiftKey) parts.push('shift')
  if (event.altKey) parts.push('alt')

  parts.push(event.code)

  return parts.join('+')
}

