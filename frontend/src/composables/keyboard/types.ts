/**
 * Keyboard system types.
 *
 * Central hotkey registry with layered keyboard manager architecture.
 * Uses KeyCode-based detection (not characters) for i18n support.
 */

import type { MaybeRefOrGetter } from 'vue'

// ═══════════════════════════════════════════════════════════════════════════
// Layer Configuration
// ═══════════════════════════════════════════════════════════════════════════

/** Keyboard layer priority (higher = catches events first) */
// 5 = quickAccess (between global and table)
// 20 = routed views (YamlEditor non-compact, LogsView)
// 50, 51, 52, 53 are for dialogs (depth 0, 1, 2, 3) - above panel (40)
// 30, 31, 32, 33 are legacy/unused dialog priorities
export type LayerPriority = 0 | 5 | 10 | 20 | 30 | 31 | 32 | 33 | 40 | 50 | 51 | 52 | 53 | 60

/** Layer identifiers with their priorities */
export type LayerId =
  | 'global'          // Priority 0  - fallback layer
  | 'quickAccess'     // Priority 5  - quick access slots (1-9) and namespace reset (0)
  | 'table'           // Priority 10 - resource table navigation
  | 'resource-action' // Priority 10 - resource actions (same as table)
  | 'detail-action'   // Priority 10 - the same action hotkeys on the resource detail page
  | 'macro'           // Priority 10 - macro shortcuts (Alt+1-9)
  | 'dialog'          // Priority 50 - confirm/form dialogs (50-53 for stacked)
  | 'panel'           // Priority 40 - bottom panel (shell, logs)
  | 'command'         // Priority 60 - command input (highest)

/** Map layer ID to priority */
export const LAYER_PRIORITIES: Record<LayerId, LayerPriority> = {
  global: 0,
  quickAccess: 5,
  table: 10,
  'resource-action': 10,
  // Its own id, not 'resource-action': the manager keys layers by id, and the
  // table's layer (KeepAlive-deactivated under the detail page) unregisters
  // its id when it turns off — after the detail page has mounted.
  'detail-action': 10,
  macro: 10,
  panel: 40,
  dialog: 50,
  command: 60,
}

// ═══════════════════════════════════════════════════════════════════════════
// Hotkey Definitions
// ═══════════════════════════════════════════════════════════════════════════

/** Hotkey context - where this hotkey is active */
export type HotkeyContext = LayerId | 'resource-action'

/** Category for grouping in Help modal */
export type HotkeyCategory =
  | 'Common'
  | 'Quick Access'
  | 'Macro'
  | 'Navigation'
  | 'Selection'
  | 'Actions'
  | 'Commands'
  | 'Dialog'
  | 'Global'
  | 'Panel'

/** Modifier keys */
export interface Modifiers {
  /** Ctrl (Windows/Linux) or Cmd (Mac) - normalized */
  ctrl?: boolean
  /** Shift key */
  shift?: boolean
  /** Alt/Option key */
  alt?: boolean
}

/** Single hotkey definition - source of truth for handlers and Help modal */
export interface HotkeyDefinition {
  /** Unique identifier (e.g., 'table.moveDown', 'action.logs') */
  id: string

  /**
   * KeyboardEvent.code values (e.g., 'ArrowDown', 'KeyL', 'Escape').
   * Uses KeyCode, not character, for i18n support.
   * Multiple keys = any of them triggers the action.
   */
  keys: string[]

  /** Modifier key requirements */
  modifiers?: Modifiers

  /** Human-readable label for Help modal */
  label: string

  /** Short description (optional, for Help modal) */
  description?: string

  /**
   * Custom key display for Help modal.
   * Overrides default formatHotkey() output.
   * Example: 'double tap - `' for double-tap shortcuts.
   */
  keyDisplay?: string

  /** Context where this hotkey is active */
  context: HotkeyContext

  /** Category for Help modal grouping */
  category: HotkeyCategory

  /**
   * Resource types where this action applies.
   * Only for 'resource-action' context.
   * If undefined, applies to all resources.
   */
  resourceTypes?: string[]

  /**
   * Resource types where this action is EXCLUDED.
   * Only for 'resource-action' context.
   * If both resourceTypes and excludeResourceTypes are set,
   * excludeResourceTypes takes precedence (blacklist wins over whitelist).
   *
   * Example: excludeResourceTypes: ['nodes'] on action.delete
   * prevents delete from appearing for nodes.
   */
  excludeResourceTypes?: string[]

  /**
   * Whether this hotkey works when input element is focused.
   * Default: false (hotkeys disabled in inputs).
   */
  allowInInput?: boolean

  /**
   * Desktop-only hotkey - hidden in web mode Help modal.
   * Used for features that require Wails (local shell, file access, etc.).
   */
  wailsOnly?: boolean

  // ─────────────────────────────────────────────────────────────────────────
  // Action-specific fields (for toolbar and context menu)
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Lucide icon name for toolbar button.
   * Only for 'resource-action' context.
   */
  icon?: string

  /**
   * Whether action supports bulk operations (multiple selected items).
   * Default: false (single item only, uses focused row).
   * Only for 'resource-action' context.
   */
  supportsBulk?: boolean

  /**
   * Whether to show this action in the toolbar.
   * Default: true for resource actions.
   * Set to false to hide from toolbar (accessible only via keyboard).
   * Only for 'resource-action' context.
   */
  showInToolbar?: boolean

  /**
   * Toolbar group: actions with the same group show as one split button
   * (the chosen action, a menu of the others). Keyboard shortcuts and the
   * context menu are not affected. Only for 'resource-action' context.
   */
  group?: string

  /**
   * Whether action requires confirmation dialog.
   * - true: always show confirmation
   * - false/undefined: no confirmation
   * - function: conditionally based on resource type
   * Only for 'resource-action' context.
   */
  requiresConfirmation?: boolean | ((resourceType: string) => boolean)
}

// ═══════════════════════════════════════════════════════════════════════════
// Keyboard Layer
// ═══════════════════════════════════════════════════════════════════════════

/** Context passed to key handlers */
export interface HandlerContext {
  /** Currently focused resource (for resource actions) */
  focusedResource?: ResourceRef

  /** Whether any input element is focused */
  isInputFocused: boolean

  /** Current resource type (for context-sensitive actions) */
  resourceType?: string
}

/** Reference to a Kubernetes resource */
export interface ResourceRef {
  uid: string
  name: string
  namespace?: string
  resourceType: string
  clusterId: string
  /** For scale: current desired replicas (parsed from "ready" cell) */
  replicas?: number
}

/**
 * Key handler function.
 * - Return true (or void) to stop propagation AND preventDefault
 * - Return false to let event bubble to lower priority layers
 * - Return 'pass' to block lower layers BUT allow DOM to handle (no preventDefault)
 */
export type KeyHandler = (
  event: KeyboardEvent,
  context: HandlerContext
) => boolean | void | 'pass'

/** Keyboard layer registration */
export interface KeyboardLayer {
  /** Layer identifier (string allows dynamic IDs like 'dialog-1') */
  id: LayerId | string

  /**
   * Context of the hotkeys this layer serves, when it differs from its id
   * ('detail-action' serves the 'resource-action' hotkeys). The manager
   * looks a pressed key's definition up by this context (allowInInput).
   */
  hotkeyContext?: HotkeyContext

  /** Priority (higher catches first) */
  priority: LayerPriority

  /**
   * Key handlers map.
   * Key format: 'modifier+modifier+KeyCode' (e.g., 'ctrl+KeyA', 'shift+Tab')
   */
  handlers: Map<string, KeyHandler>

  /** Whether layer is currently active */
  enabled: boolean
}

// ═══════════════════════════════════════════════════════════════════════════
// Keyboard Manager Interface
// ═══════════════════════════════════════════════════════════════════════════

/** Keyboard manager interface (provide/inject) */
export interface KeyboardManager {
  /** Register a keyboard layer */
  registerLayer(layer: KeyboardLayer): void

  /** Unregister a keyboard layer (accepts dynamic string IDs) */
  unregisterLayer(id: LayerId | string): void

  /** Enable or disable a layer (accepts dynamic string IDs) */
  setLayerEnabled(id: LayerId | string, enabled: boolean): void

  /** Get all registered hotkey definitions (for Help modal) */
  getHotkeys(): HotkeyDefinition[]

  /** Get hotkeys filtered by context */
  getHotkeysByContext(context: HotkeyContext): HotkeyDefinition[]

  /** Get hotkeys filtered by category */
  getHotkeysByCategory(category: HotkeyCategory): HotkeyDefinition[]

  /** Update handler context (focused resource, etc.) */
  setHandlerContext(context: Partial<HandlerContext>): void

  /** Number of registered layers, enabled or not (leak probe) */
  getLayerCount(): number
}

// ═══════════════════════════════════════════════════════════════════════════
// Dialog Keyboard Options
// ═══════════════════════════════════════════════════════════════════════════

/** Options for useDialogKeyboard composable */
export interface DialogKeyboardOptions {
  /** Whether dialog is open (reactive) */
  open: MaybeRefOrGetter<boolean>

  /** Called on Escape key */
  onCancel: () => void

  /** Called on Enter key (from any element, including text inputs) */
  onConfirm: () => void

  /**
   * Called on the left and right arrows, unless an input owns them — for a
   * dialog that goes through a list (charts). Without it they do nothing.
   */
  onArrow?: (direction: 'previous' | 'next') => void

  /** Dialog stack depth for priority calculation (30 + depth) */
  depth?: MaybeRefOrGetter<number>

  /**
   * Enter on a focused plain button: 'confirm' (default) runs onConfirm like
   * anywhere else; 'click' lets the browser press that button — for dialogs
   * whose body has buttons of its own (Affinity's Add / Remove).
   */
  enterOnFocusedButton?: 'confirm' | 'click'
}

// ═══════════════════════════════════════════════════════════════════════════
// Utility Types
// ═══════════════════════════════════════════════════════════════════════════

/** Options for useKeyboardLayer composable */
export interface UseKeyboardLayerOptions {
  /** Layer identifier */
  id: LayerId

  /** Context of the served hotkeys when it differs from id (see KeyboardLayer). */
  hotkeyContext?: HotkeyContext

  /** Handler implementations keyed by hotkey id */
  handlers: Record<string, KeyHandler>

  /** Whether layer is enabled (can be reactive ref or getter) */
  enabled?: MaybeRefOrGetter<boolean>
}

/** Parsed key combination */
export interface ParsedKeyCombo {
  /** Normalized modifiers */
  modifiers: Modifiers

  /** KeyboardEvent.code */
  code: string

  /** Full key ID string (e.g., 'ctrl+shift+KeyA') */
  keyId: string
}
