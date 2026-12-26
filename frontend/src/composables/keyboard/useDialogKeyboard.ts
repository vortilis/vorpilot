/**
 * useDialogKeyboard - Keyboard handling for dialogs.
 *
 * Registers a keyboard layer when dialog is open.
 * Handles Escape (cancel) and Enter (confirm from any element, including text inputs;
 * with enterOnFocusedButton: 'click', Enter on a focused plain button presses it, and
 * always on an element with data-own-enter).
 * A menu open inside the dialog gets every key.
 * Arrow keys are passed through to input elements that own them (cursor movement,
 * number inc/dec, radio group navigation, tabs), and blocked everywhere else; left and
 * right go to onArrow when the dialog has it.
 * Tab is passed through for browser focus-trap handling.
 * All other keys are blocked to prevent table/global action leaking.
 *
 * Usage:
 * ```typescript
 * const { dialogRef } = useDialogKeyboard({
 *   open: computed(() => props.open),
 *   onCancel: () => emit('cancel'),
 *   onConfirm: handleConfirm,
 *   depth: computed(() => store.getDialogDepth(dialogId)),
 * })
 * ```
 */

import {
  ref,
  computed,
  watch,
  toValue,
  onUnmounted,
  type ComponentPublicInstance,
} from 'vue'
import { useKeyboardManager } from './useKeyboardManager'
import type { DialogKeyboardOptions, HandlerContext, LayerPriority } from './types'

/**
 * Input types that own arrow-key navigation (cursor movement or inc/dec).
 * Checkbox is excluded: arrow keys have no native meaning there.
 * Radio is included: arrow keys navigate between options in a radio group.
 */
const ARROW_KEY_INPUT_TYPES = new Set([
  'text', 'number', 'search', 'email', 'url', 'tel', 'password',
  'date', 'time', 'datetime-local', 'radio',
])

let dialogCounter = 0

export function useDialogKeyboard(options: DialogKeyboardOptions) {
  const manager = useKeyboardManager()
  // Component ref - access DOM via $el
  const dialogRef = ref<ComponentPublicInstance | null>(null)
  const dialogId = `dialog-${++dialogCounter}`

  // Dynamic priority: 50 + depth (for stacked dialogs, max depth 3)
  // Dialog layer (50-53) must be above panel (40) to handle keyboard when dialog is open
  const priority = computed(() => {
    const depth = Math.min(toValue(options.depth) ?? 0, 3)
    return (50 + depth) as LayerPriority
  })

  /**
   * Check if the currently focused element should own arrow key navigation.
   * Returns true for inputs with cursor movement (text types, number inc/dec),
   * radio groups, textarea, select, contenteditable, and reka-ui RadioGroupItem
   * (which renders as <button role="radio">).
   * Excludes checkbox: arrow keys have no native meaning there.
   */
  function isArrowKeyTarget(): boolean {
    const active = document.activeElement
    if (!active) return false

    if (active.tagName === 'INPUT') {
      const type = (active as HTMLInputElement).type.toLowerCase()
      return ARROW_KEY_INPUT_TYPES.has(type)
    }
    if (active.tagName === 'TEXTAREA') return true
    if (active.tagName === 'SELECT') return true
    if (active.getAttribute('contenteditable') === 'true') return true

    // reka-ui RadioGroupItem renders as <button role="radio">, not <input type="radio">.
    // Arrow keys are used for roving focus between radio options inside a RadioGroup.
    if (active.tagName === 'BUTTON') {
      if (active.getAttribute('role') === 'radio') return true
    }

    return false
  }

  /**
   * Handle keyboard events for dialog.
   * Handler signature matches KeyHandler type.
   */
  function handleKeyDown(event: KeyboardEvent, _context: HandlerContext): boolean | 'pass' {
    const key = event.key
    const focused = document.activeElement

    // A menu opened inside the dialog (DropdownMenu) owns every key: arrows move
    // in it, Enter picks an item, Escape closes the menu — not the dialog, which
    // would lose what the user typed. 'pass' still keeps the keys from the table.
    if (focused?.closest('[role="menu"]')) return 'pass'

    // Escape → cancel (always)
    if (key === 'Escape') {
      options.onCancel()
      return true
    }

    // Enter → primary action (always, from any element including text inputs)
    // Exception: textarea elements need Enter for newlines, not form submission.
    // Without this guard, useDialogKeyboard would consume the Enter key and call
    // onConfirm() while the user is typing multi-line text in a textarea.
    if (key === 'Enter') {
      if (focused?.tagName === 'TEXTAREA') {
        return false // Pass through to textarea's native newline behavior
      }
      if (options.enterOnFocusedButton === 'click' && focused?.tagName === 'BUTTON' && !focused.getAttribute('role')) {
        return 'pass' // the browser presses the focused button
      }
      // A line that opens to show more: Enter there must not run the action
      if (focused?.hasAttribute('data-own-enter')) return 'pass'
      options.onConfirm()
      return true
    }

    // Tab → browser default (focus trap)
    if (key === 'Tab') {
      return false
    }

    // Space → pass through to elements that own it; click button; block otherwise
    if (key === ' ') {
      const active = document.activeElement
      if (!active) return true

      // Pass through: textarea needs the space character for text input
      if (active.tagName === 'TEXTAREA') return false

      // Pass through: text-like inputs where a user may type spaces
      if (active.tagName === 'INPUT') {
        const type = (active as HTMLInputElement).type.toLowerCase()
        // Text-like inputs: typing environment
        if (['text', 'search', 'email', 'url', 'tel', 'password'].includes(type)) {
          return false
        }
        // Native checkbox/radio: browser toggles them with Space natively
        if (type === 'checkbox' || type === 'radio') return false
      }

      // reka-ui Checkbox renders as <button> - .click() triggers its toggle
      if (active instanceof HTMLButtonElement && !active.disabled) {
        active.click()
      }
      return true
    }

    // Arrow keys → pass through to inputs that own them, block otherwise
    if (key === 'ArrowLeft' || key === 'ArrowRight' || key === 'ArrowUp' || key === 'ArrowDown') {
      if (isArrowKeyTarget()) {
        return false // pass through: cursor movement, number inc/dec, radio/select navigation
      }
      // Tabs move by them; 'pass' keeps them from the page all the same.
      if (focused?.getAttribute('role') === 'tab') return 'pass'
      if (key === 'ArrowLeft') options.onArrow?.('previous')
      if (key === 'ArrowRight') options.onArrow?.('next')
      return true // block: prevent leaking to table layer
    }

    // Pass through to text inputs — allow typing characters (@, #, etc.)
    const active = document.activeElement
    if (active?.tagName === 'INPUT') {
      const type = (active as HTMLInputElement).type.toLowerCase()
      if (['text', 'search', 'email', 'url', 'tel', 'password'].includes(type)) {
        return false
      }
    }
    if (active?.tagName === 'TEXTAREA') return false
    if (active?.getAttribute('contenteditable') === 'true') return false

    // Block everything else (prevents leaking to table/global shortcuts)
    return true
  }

  // Re-register layer when open state OR priority changes.
  // Priority is computed from depth (dialog stack position), which shifts when
  // sibling dialogs open/close. Without this, a stale priority snapshot causes
  // two dialog layers to collide at the same priority, and Map insertion order
  // decides which one handles events — breaking stacked dialog keyboard handling.
  watch(
    [() => toValue(options.open), priority],
    ([open, p]) => {
      if (open) {
        manager.registerLayer({
          id: dialogId,
          priority: p,
          handlers: new Map([['*', handleKeyDown]]),
          enabled: true,
        })
      } else {
        manager.unregisterLayer(dialogId)
      }
    },
    { immediate: true }
  )

  // Cleanup on unmount (in case dialog is still open)
  onUnmounted(() => {
    manager.unregisterLayer(dialogId)
  })

  return { dialogRef }
}
