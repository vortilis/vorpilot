/**
 * CommandInputStore - State management for command/filter input
 *
 * Manages two modes:
 * - Command mode (:) - Navigate to resources, switch namespace/context
 * - Filter mode (/) - Filter current view
 *
 * Activated by:
 * - Pressing ':' (global keyboard) → command mode
 * - Pressing '/' (global keyboard) → filter mode
 *
 * Deactivated by:
 * - Escape → cancel and return focus
 * - Enter → execute and return focus
 */
import { defineStore } from 'pinia'
import { ref, computed } from 'vue'

/** Input mode */
export type InputMode = 'command' | 'filter' | null

export const useCommandInputStore = defineStore('commandInput', () => {
  // State
  const mode = ref<InputMode>(null)
  const text = ref('')
  const skipSelectOnActivate = ref(false)  // Skip text selection on next activation

  // Computed
  const isActive = computed(() => mode.value !== null)
  const isCommandMode = computed(() => mode.value === 'command')
  const isFilterMode = computed(() => mode.value === 'filter')

  /**
   * Activate command mode (`:` pressed)
   * Opens input with ':' prefix indicator
   */
  function activateCommandMode(): void {
    mode.value = 'command'
    text.value = ''
  }

  /**
   * Activate filter mode (`/` pressed)
   * Opens input with '/' prefix indicator
   * @param skipSelect - If true, don't select text on focus (for auto-activation)
   */
  function activateFilterMode(skipSelect = false): void {
    mode.value = 'filter'
    text.value = ''
    skipSelectOnActivate.value = skipSelect
  }

  /**
   * Deactivate input and return to normal mode
   */
  function deactivate(): void {
    mode.value = null
    text.value = ''
  }

  /**
   * Set input text
   */
  function setText(value: string): void {
    text.value = value
  }

  /**
   * Consume skipSelect flag (returns current value and resets to false)
   */
  function consumeSkipSelect(): boolean {
    const value = skipSelectOnActivate.value
    skipSelectOnActivate.value = false
    return value
  }

  return {
    // State
    mode,
    text,

    // Computed
    isActive,
    isCommandMode,
    isFilterMode,

    // Actions
    activateCommandMode,
    activateFilterMode,
    deactivate,
    setText,
    consumeSkipSelect,
  }
})
