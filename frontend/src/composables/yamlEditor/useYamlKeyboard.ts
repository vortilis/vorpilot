/**
 * useYamlKeyboard.ts — Keyboard layer for YamlEditor.
 *
 * Provides keyboard handling with priority-based layer system:
 * - ESC: navigate back or switch to view mode
 * - E: switch to edit mode (in view mode)
 * - Ctrl+Shift+A: apply to cluster (createMode only)
 * - Ctrl+S: save template (createMode) or save manifest (edit mode)
 * - Ctrl+Shift+S: save as template dialog (createMode only)
 * - Ctrl+Shift+D: delete from manifest (createMode only)
 * - Ctrl+Shift+N: new manifest (createMode only)
 * - Ctrl+D: toggle diff view
 * - Alt+F/C: switch view modes (full/clean)
 */
import { computed, watch, toValue } from 'vue'
import { useRouter } from 'vue-router'
import { useKeyboardManager } from '@/composables/keyboard/useKeyboardManager'
import type { LayerPriority, HandlerContext } from '@/composables/keyboard/types'
import type { YamlKeyboardReturn, YamlKeyboardOptions } from './types'

/**
 * Keyboard layer composable.
 *
 * @param options - Configuration with props, state, editor, operations, and callbacks
 * @returns register/unregister methods
 */
export function useYamlKeyboard(options: YamlKeyboardOptions): YamlKeyboardReturn {
  const {
    props,
    state,
    editor,
    operations,
    editorContainerRef,
    isAnyDialogOpen,
    discardAndSwitchToView,
    switchToEditMode,
    handleNew,
    saveToActiveTemplate,
    showSaveAsDialog,
    activeTemplateShortName,
  } = options

  const router = useRouter()
  const manager = useKeyboardManager()
  const editorId = `yaml-editor-${Date.now()}`

  // ═══════════════════════════════════════════════════════════════════════════
  // Layer Configuration
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Priority: 40 for panel (same as usePanelKeyboard), 20 for routed view.
   * usePanelKeyboard skips ESC when YAML tab is in edit mode, letting YamlEditor handle it.
   */
  const layerPriority = computed(() => (toValue(props).compact ? 40 : 20) as LayerPriority)

  /**
   * Whether keyboard layer should be enabled.
   * - Routed view (compact=false): always enabled
   * - Panel mode (compact=true): only when this tab is active
   */
  const isLayerEnabled = computed(() => {
    const propsValue = toValue(props)
    // Routed view: always enabled
    if (!propsValue.compact) return true
    // Panel mode: only when active
    return propsValue.isActive ?? true
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Key Handler
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Wildcard keyboard handler (blocks all keys when active).
   *
   * Key handlers:
   * | Key           | Condition               | Action                                    |
   * |---------------|-------------------------|-------------------------------------------|
   * | ESC           | createMode              | router.back() (state saved by unmount)    |
   * | ESC           | edit mode               | discardAndSwitchToView()                  |
   * | ESC           | view mode + !compact    | router.back()                             |
   * | Ctrl+Shift+A  | createMode              | operations.deployManifest()               |
   * | Ctrl+Shift+S  | createMode              | showSaveAsDialog()                        |
   * | Ctrl+S        | createMode + template   | saveToActiveTemplate()                    |
   * | Ctrl+S        | createMode + no template| showSaveAsDialog()                        |
   * | Ctrl+S        | edit mode               | operations.saveManifest()                 |
   * | Ctrl+D        | edit mode + hasChanges  | editor.toggleDiff()                       |
   * | E             | view mode               | switchToEditMode()                        |
   * | Alt+F         | any                     | operations.toggleViewMode('full')         |
   * | Alt+C         | any                     | operations.toggleViewMode('clean')        |
   *
   * Return values:
   * - true: block event completely (preventDefault + stopPropagation)
   * - 'pass': block table layers but let Monaco handle (no preventDefault)
   * - false: let event bubble to lower layers
   */
  function handleEditorKey(event: KeyboardEvent, context: HandlerContext): boolean | 'pass' {
    const propsValue = toValue(props)

    // Check if focus is inside Monaco editor container
    const activeElement = document.activeElement
    const container = toValue(editorContainerRef)
    const isMonacoFocused = activeElement && container?.contains(activeElement)

    // When any dialog is open, let all events pass to dialog (no blocking)
    if (toValue(isAnyDialogOpen)) {
      return 'pass' // Block lower layers but let DOM handle
    }

    // ─────────────────────────────────────────────────────────────────────────
    // ESC key handling (ALWAYS processed, even when Monaco focused)
    // ─────────────────────────────────────────────────────────────────────────
    if (event.code === 'Escape') {
      if (propsValue.createMode) {
        // Create mode: navigate back (state saved by onBeforeUnmount)
        router.back()
      } else if (propsValue.mode === 'edit') {
        // Edit mode: discard and switch to view
        discardAndSwitchToView()
      } else if (!propsValue.compact) {
        // Routed view mode: go back
        router.back()
      }
      return true
    }

    // ─────────────────────────────────────────────────────────────────────────
    // Ctrl+Shift+A / Cmd+Shift+A → Apply to Cluster (createMode only)
    // ─────────────────────────────────────────────────────────────────────────
    if (
      event.code === 'KeyA' &&
      (event.ctrlKey || event.metaKey) &&
      event.shiftKey &&
      propsValue.createMode
    ) {
      operations.deployManifest()
      return true
    }

    // ─────────────────────────────────────────────────────────────────────────
    // Ctrl+Shift+S / Cmd+Shift+S → Save As dialog (createMode only)
    // IMPORTANT: Must come BEFORE Ctrl+S check (more specific first)
    // ─────────────────────────────────────────────────────────────────────────
    if (
      event.code === 'KeyS' &&
      (event.ctrlKey || event.metaKey) &&
      event.shiftKey &&
      propsValue.createMode
    ) {
      showSaveAsDialog()
      return true
    }

    // ─────────────────────────────────────────────────────────────────────────
    // Ctrl+S / Cmd+S → save template (createMode) or save manifest (edit mode)
    // ─────────────────────────────────────────────────────────────────────────
    if (event.code === 'KeyS' && (event.ctrlKey || event.metaKey) && !event.shiftKey) {
      if (propsValue.createMode) {
        // Save to active template, or open Save As if no active template
        if (activeTemplateShortName.value) {
          saveToActiveTemplate()
        } else {
          showSaveAsDialog()
        }
      } else if (propsValue.mode === 'edit') {
        // In regular edit mode: save manifest to cluster
        operations.saveManifest()
      }
      return true
    }

    // ─────────────────────────────────────────────────────────────────────────
    // Ctrl+Shift+D / Cmd+Shift+D → delete manifest (createMode only)
    // IMPORTANT: This must come BEFORE Ctrl+D check (more specific first)
    // ─────────────────────────────────────────────────────────────────────────
    if (
      event.code === 'KeyD' &&
      (event.ctrlKey || event.metaKey) &&
      event.shiftKey &&
      propsValue.createMode
    ) {
      operations.deleteManifest()
      return true
    }

    // ─────────────────────────────────────────────────────────────────────────
    // Ctrl+Shift+N / Cmd+Shift+N → new manifest (createMode only)
    // ─────────────────────────────────────────────────────────────────────────
    if (
      event.code === 'KeyN' &&
      (event.ctrlKey || event.metaKey) &&
      event.shiftKey &&
      propsValue.createMode
    ) {
      handleNew()
      return true
    }

    // ─────────────────────────────────────────────────────────────────────────
    // Ctrl+D / Cmd+D → toggle diff (only in edit mode with changes)
    // ─────────────────────────────────────────────────────────────────────────
    if (event.code === 'KeyD' && (event.ctrlKey || event.metaKey) && !event.shiftKey && propsValue.mode === 'edit') {
      // Only toggle if there are changes, otherwise just block the key
      if (state.hasUnsavedChanges.value) {
        editor.toggleDiff()
      }
      return true // Always block Ctrl+D to prevent Monaco's "delete line"
    }

    // ─────────────────────────────────────────────────────────────────────────
    // E key → switch to edit mode (both routed view AND panel view)
    // ─────────────────────────────────────────────────────────────────────────
    // Plain E only: Shift+E reaches this wildcard layer from any text field, where
    // it is a capital letter.
    const plainKey = !event.shiftKey && !event.ctrlKey && !event.metaKey && !event.altKey
    if (event.code === 'KeyE' && plainKey && propsValue.mode === 'view') {
      switchToEditMode()
      return true
    }

    // ─────────────────────────────────────────────────────────────────────────
    // Alt+F → switch to Full view mode
    // ─────────────────────────────────────────────────────────────────────────
    if (event.code === 'KeyF' && event.altKey && !event.ctrlKey && !event.metaKey) {
      operations.toggleViewMode('full')
      return true
    }

    // ─────────────────────────────────────────────────────────────────────────
    // Alt+C → switch to Clean view mode
    // ─────────────────────────────────────────────────────────────────────────
    if (event.code === 'KeyC' && event.altKey && !event.ctrlKey && !event.metaKey) {
      operations.toggleViewMode('clean')
      return true
    }

    // ─────────────────────────────────────────────────────────────────────────
    // Panel view mode: let other keys bubble to table layer
    // ─────────────────────────────────────────────────────────────────────────
    if (propsValue.compact && propsValue.mode === 'view') {
      return false
    }

    // ─────────────────────────────────────────────────────────────────────────
    // Let Monaco handle input when it's focused
    // ─────────────────────────────────────────────────────────────────────────
    if (context.isInputFocused || isMonacoFocused) {
      return 'pass' // Block table layers but let Monaco handle (no preventDefault)
    }

    // Block all other keys to prevent table actions
    return true
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Registration
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Register keyboard layer.
   */
  function register(): void {
    manager.registerLayer({
      id: editorId,
      priority: layerPriority.value,
      handlers: new Map([['*', handleEditorKey]]),
      enabled: isLayerEnabled.value,
    })
  }

  /**
   * Unregister keyboard layer.
   */
  function unregister(): void {
    manager.unregisterLayer(editorId)
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Watcher
  // ═══════════════════════════════════════════════════════════════════════════

  // Update layer enabled state when isActive changes (for panel tabs)
  watch(isLayerEnabled, (enabled) => {
    manager.setLayerEnabled(editorId, enabled)
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Return
  // ═══════════════════════════════════════════════════════════════════════════

  return {
    register,
    unregister,
  }
}
