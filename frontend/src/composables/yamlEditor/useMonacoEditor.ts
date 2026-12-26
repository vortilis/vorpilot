/**
 * useMonacoEditor.ts — Monaco editor lifecycle management.
 *
 * Manages:
 * - Editor creation/destruction (regular and diff modes)
 * - Theme synchronization with app themes
 * - Focus/blur handling for keyboard layer
 * - Mode sync (readOnly, domReadOnly)
 * - Auto-exit diff when no unsaved changes
 *
 * IMPORTANT: Ctrl+S is handled ONLY via onSave callback, NOT Monaco addCommand.
 * This ensures proper createMode detection and prevents duplicate handlers.
 */
import { ref, shallowRef, watch, nextTick, toValue } from 'vue'
import { monaco } from '@/lib/monacoWorker'
import { monacoThemeMap, registerMonacoThemes } from '@/lib/monacoThemes'
import { useThemeStore } from '@/stores/themeStore'
import type { MonacoEditorReturn, MonacoEditorOptions } from './types'

/** Default Monaco editor options */
const editorOptions: monaco.editor.IStandaloneEditorConstructionOptions = {
  language: 'yaml',
  readOnly: true,
  // Keeps the textarea in Chromium (Chrome, Windows Desktop's WebView2) too.
  // EditContext replaces it with a div, which the keyboard layers do not take for
  // an input: they then handle keys meant for the editor, such as `:` while a
  // logs tab is open. WebKit has no EditContext and always ran the textarea.
  editContext: false,
  minimap: { enabled: false },
  lineNumbers: 'on',
  scrollBeyondLastLine: false,
  wordWrap: 'on',
  fontSize: 13,
  tabSize: 2,
  automaticLayout: true,
  folding: true,
  renderWhitespace: 'selection',
  scrollbar: {
    verticalScrollbarSize: 10,
    horizontalScrollbarSize: 10,
  },
}

/**
 * Monaco editor lifecycle composable.
 *
 * @param options - Configuration with refs, callbacks, and mode getter
 * @returns Editor refs and lifecycle methods
 */
export function useMonacoEditor(options: MonacoEditorOptions): MonacoEditorReturn {
  const {
    containerRef,
    editedManifest,
    originalManifest,
    mode,
    hasUnsavedChanges,
    onContentChange,
    onEditRequest,
    // NOTE: onSave is intentionally unused here - Ctrl+S is handled by useYamlKeyboard
  } = options

  const themeStore = useThemeStore()

  // Register the custom themes here rather than at app startup: this module is
  // the only one that constructs editors or calls setTheme, and it lives in the
  // lazily-loaded monaco chunk. Registering from main.ts instead put the whole
  // editor on the boot critical path. Idempotent, and it must precede both
  // create()/createDiff() (they name a theme in the constructor options) and the
  // theme watcher below (setTheme throws on an unknown theme id).
  registerMonacoThemes()

  // ═══════════════════════════════════════════════════════════════════════════
  // State
  // ═══════════════════════════════════════════════════════════════════════════

  /** Regular Monaco editor instance */
  const editorRef = shallowRef<monaco.editor.IStandaloneCodeEditor | null>(null)

  /** Diff Monaco editor instance */
  const diffEditorRef = shallowRef<monaco.editor.IStandaloneDiffEditor | null>(null)

  /**
   * Models of the diff editor. createModel() hands ownership to the caller: they
   * live in Monaco's global ModelService until disposed here (the diff
   * editor's own dispose() never touches them, Monaco 0.58).
   */
  let diffModels: monaco.editor.ITextModel[] = []

  /** Whether diff view is active (owned by this composable) */
  const showDiff = ref(false)

  /** Asked for by create()/createDiff() and not destroyed since: see the container watcher. */
  let wanted = false

  /** The container the editor was made in. */
  let madeIn: HTMLElement | null = null

  // ═══════════════════════════════════════════════════════════════════════════
  // Editor Lifecycle
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Create regular Monaco editor.
   * NOTE: Ctrl+S is NOT handled via addCommand to avoid duplicate handlers.
   */
  function create(): void {
    wanted = true
    const container = toValue(containerRef)
    if (!container) return
    madeIn = container

    const isViewMode = toValue(mode) === 'view'

    editorRef.value = monaco.editor.create(container, {
      ...editorOptions,
      value: toValue(editedManifest),
      theme: monacoThemeMap[themeStore.theme] || 'vs-dark',
      readOnly: isViewMode,
      // domReadOnly makes the textarea read-only as well; it still takes the focus
      domReadOnly: isViewMode,
    })

    // A click into the manifest leaves the focus in Monaco's textarea, which the
    // keyboard manager treats as typing, so E has to be caught here. Its default
    // is cancelled: the textarea turns writable before the key's input event.
    editorRef.value.onKeyDown((event) => {
      const plain = !event.ctrlKey && !event.metaKey && !event.altKey && !event.shiftKey
      if (plain && event.code === 'KeyE' && toValue(mode) === 'view') {
        event.preventDefault()
        onEditRequest()
      }
    })

    // Listen for content changes
    editorRef.value.onDidChangeModelContent(() => {
      editedManifest.value = editorRef.value?.getValue() ?? ''
      // Trigger validation callback (only in edit mode, checked by caller)
      onContentChange()
    })

    // NOTE: NO addCommand for Ctrl+S here!
    // Ctrl+S is handled by useYamlKeyboard layer via onSave callback.
  }

  /**
   * Create Monaco Diff Editor (side-by-side comparison).
   * NOTE: Ctrl+S is NOT handled via addCommand to avoid duplicate handlers.
   */
  function createDiff(): void {
    wanted = true
    const container = toValue(containerRef)
    if (!container) return
    madeIn = container

    diffEditorRef.value = monaco.editor.createDiffEditor(container, {
      ...editorOptions,
      readOnly: false, // Allow editing in diff mode
      theme: monacoThemeMap[themeStore.theme] || 'vs-dark',
      renderSideBySide: true,
      enableSplitViewResizing: true,
    })

    // Create models (owned by this composable, disposed in destroy())
    const originalModel = monaco.editor.createModel(toValue(originalManifest), 'yaml')
    const modifiedModel = monaco.editor.createModel(toValue(editedManifest), 'yaml')
    diffModels = [originalModel, modifiedModel]

    // Set models
    diffEditorRef.value.setModel({
      original: originalModel,
      modified: modifiedModel,
    })

    // Listen for changes in modified editor
    const modifiedEditor = diffEditorRef.value.getModifiedEditor()
    modifiedEditor.onDidChangeModelContent(() => {
      editedManifest.value = modifiedEditor.getValue()
      // Trigger validation callback
      onContentChange()
    })

    // NOTE: NO addCommand for Ctrl+S here!
    // Ctrl+S is handled by useYamlKeyboard layer via onSave callback.
  }

  /**
   * Destroy all editors and clean up.
   */
  function destroy(): void {
    wanted = false
    disposeEditors()
  }

  function disposeEditors(): void {
    madeIn = null
    editorRef.value?.dispose()
    editorRef.value = null

    if (diffEditorRef.value) {
      diffEditorRef.value.dispose()
      diffEditorRef.value = null
    }

    // Models only after the editor: disposing them first lets the editor's
    // pending diff computation touch a disposed model. Their validation markers
    // go with them (inmemory models, markerDecorationsService).
    for (const model of diffModels) model.dispose()
    diffModels = []
  }

  /**
   * Focus Monaco editor (used when switching to edit mode).
   */
  function focus(): void {
    nextTick(() => {
      if (showDiff.value) {
        diffEditorRef.value?.getModifiedEditor().focus()
      } else {
        editorRef.value?.focus()
      }
    })
  }

  /**
   * Blur Monaco editor (used when switching to view mode).
   * Ensures keydown events reach the keyboard layer instead of being
   * early-bailed as "input typing" in useKeyboardManager.
   */
  function blur(): void {
    nextTick(() => {
      const container = toValue(containerRef)
      container?.focus()
      // Actually blur completely to ensure no input element has focus
      if (document.activeElement instanceof HTMLElement) {
        document.activeElement.blur()
      }
    })
  }

  /**
   * Set editor value programmatically.
   */
  function setValue(value: string): void {
    editorRef.value?.setValue(value)
  }

  /**
   * setValue for the same object read again: the cursor and the scroll stay, and
   * undo brings the text before it back.
   */
  function replaceValue(value: string): void {
    const editor = editorRef.value
    const model = editor?.getModel()
    if (!editor || !model) return
    const view = editor.saveViewState()
    // On the model: the editor itself refuses edits in view mode.
    model.pushStackElement()
    model.pushEditOperations([], [{ range: model.getFullModelRange(), text: value }], () => null)
    model.pushStackElement()
    if (view) editor.restoreViewState(view)
  }

  /**
   * Get current editor model (for validation markers).
   */
  function getModel(): monaco.editor.ITextModel | null {
    return editorRef.value?.getModel() ?? null
  }

  /**
   * Get diff editor's modified model (for validation markers in diff mode).
   */
  function getDiffModifiedModel(): monaco.editor.ITextModel | null {
    return diffEditorRef.value?.getModifiedEditor().getModel() ?? null
  }

  /**
   * Toggle between regular and diff editor.
   */
  function toggleDiff(): void {
    destroy()
    showDiff.value = !showDiff.value

    if (showDiff.value) {
      createDiff()
    } else {
      create()
    }

    // Focus editor after switch
    if (toValue(mode) === 'edit') {
      focus()
    }
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Internal Watchers
  // ═══════════════════════════════════════════════════════════════════════════

  // Every load of the manifest takes the container off the page (the loading and
  // the error state stand in its place) and puts a new one: the editor moves to
  // it, or the page stays empty after a reload. One made in this very container
  // before the watcher ran (the first load) stays.
  watch(() => toValue(containerRef), (container) => {
    if (container && container === madeIn) return
    disposeEditors()
    if (!container || !wanted) return
    if (showDiff.value) createDiff()
    else create()
  })

  // Theme sync
  watch(() => themeStore.theme, (newTheme) => {
    monaco.editor.setTheme(monacoThemeMap[newTheme] || 'vs-dark')
  }, { immediate: true })

  // Mode sync: readOnly, domReadOnly, focus/blur, exit diff on view
  watch(mode, (newMode) => {
    const isViewMode = newMode === 'view'

    // Exit diff mode when switching to view
    if (isViewMode && showDiff.value) {
      showDiff.value = false
      destroy()
      create()
    }

    // Update editor options
    editorRef.value?.updateOptions({
      readOnly: isViewMode,
      domReadOnly: isViewMode,
    })

    // Focus/blur
    if (newMode === 'edit') {
      focus()
    } else {
      blur()
    }
  })

  // Auto-exit diff when no unsaved changes
  watch(hasUnsavedChanges, (value) => {
    if (!value && showDiff.value) {
      showDiff.value = false
      destroy()
      create()
    }
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Return
  // ═══════════════════════════════════════════════════════════════════════════

  return {
    // Refs
    editorRef,
    diffEditorRef,
    showDiff,

    // Lifecycle
    create,
    createDiff,
    destroy,
    focus,
    blur,

    // Content
    setValue,
    replaceValue,
    getModel,
    getDiffModifiedModel,

    // Diff toggle
    toggleDiff,
  }
}
