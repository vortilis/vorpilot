/**
 * useYamlTemplates.ts — Template sidebar state and interactions.
 *
 * Manages:
 * - Active template tracking
 * - Template apply/save/delete operations
 * - Discard dialog for unsaved template changes
 * - Edit dialog state
 * - Sidebar width persistence
 * - Drag & drop reorder helper
 * - Macro assignment
 *
 * NOTE: editInputRef stays in YamlEditor.vue as template ref.
 */
import { ref, computed, nextTick, toValue } from 'vue'
import {
  useYamlTemplatesStore,
  type YamlTemplate,
  type BuiltinMode,
  MAX_TEMPLATE_SIZE_BYTES,
  MAX_TOTAL_TEMPLATES_SIZE_BYTES,
  getContentSizeBytes,
} from '@/stores/yamlTemplatesStore'
import { useYamlEditorSessionStore } from '@/stores/yamlEditorSessionStore'
import { useNotifications } from '@/composables/useNotifications'
import type { YamlTemplatesReturn, YamlTemplatesOptions } from './types'

const SIDEBAR_WIDTH_KEY = 'vorp:template-sidebar-width'
const SIDEBAR_DEFAULT_WIDTH = 160
const SIDEBAR_MIN_WIDTH = 120
const SIDEBAR_MAX_WIDTH = 280

/**
 * Template sidebar composable.
 *
 * @param options - Configuration with content refs and editor helpers
 * @returns Template state, computed values, and methods
 */
export function useYamlTemplates(options: YamlTemplatesOptions): YamlTemplatesReturn {
  const {
    editedManifest,
    originalManifest,
    // NOTE: isYamlValid is passed but not used here - validation is in YamlEditor.vue
    setEditorValue,
  } = options

  const templatesStore = useYamlTemplatesStore()
  const sessionStore = useYamlEditorSessionStore()
  const { success, error: showError } = useNotifications()

  // ═══════════════════════════════════════════════════════════════════════════
  // Active Template State
  // ═══════════════════════════════════════════════════════════════════════════

  /** Currently active template shortName */
  const activeTemplateShortName = ref<string | null>(null)

  /** Original content of active template (for change detection) */
  const activeTemplateOriginalContent = ref<string>('')

  /** Active template object */
  const activeTemplate = computed(() =>
    activeTemplateShortName.value
      ? templatesStore.getByShortName(activeTemplateShortName.value) ?? null
      : null
  )

  /** Has unsaved changes vs original template content */
  const hasUnsavedTemplateChanges = computed(() => {
    if (!activeTemplateShortName.value) return false
    return toValue(editedManifest) !== activeTemplateOriginalContent.value
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Discard Dialog State
  // ═══════════════════════════════════════════════════════════════════════════

  /** Pending template to switch to (after discard confirmation) */
  const pendingSwitchTemplate = ref<YamlTemplate | null>(null)

  /** Pending action type for discard dialog */
  const pendingAction = ref<'switch' | 'new' | null>(null)

  /** Show discard dialog */
  const showDiscardDialog = ref(false)

  /** Dynamic message for discard dialog */
  const discardDialogMessage = computed(() => {
    if (pendingAction.value === 'new') {
      return 'Current content will be discarded. This cannot be undone.'
    }
    if (activeTemplateShortName.value) {
      return `You have unsaved changes to "${activeTemplate.value?.shortName}". Switching templates will discard these changes.`
    }
    return 'You have content in the editor. Applying a template will replace it.'
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Sidebar State
  // ═══════════════════════════════════════════════════════════════════════════

  /** Sidebar width persisted in localStorage */
  const sidebarWidth = ref<number>(
    parseInt(localStorage.getItem(SIDEBAR_WIDTH_KEY) ?? '', 10) || SIDEBAR_DEFAULT_WIDTH
  )

  /** Save sidebar width to localStorage (clamped to valid range) */
  function saveSidebarWidth(width: number): void {
    const clamped = Math.min(SIDEBAR_MAX_WIDTH, Math.max(SIDEBAR_MIN_WIDTH, width))
    sidebarWidth.value = clamped
    localStorage.setItem(SIDEBAR_WIDTH_KEY, String(clamped))
  }

  /**
   * Reorder templates in OTHER section.
   * @param fromIndex - Source index in otherTemplates array
   * @param toIndex - Target index in otherTemplates array
   */
  function reorderOtherTemplates(fromIndex: number, toIndex: number): void {
    const order = templatesStore.otherTemplates.map((t) => t.shortName)
    const [moved] = order.splice(fromIndex, 1)
    order.splice(toIndex, 0, moved)
    templatesStore.setOtherTemplatesOrder(order)
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Template Actions
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Apply template to editor (with discard confirmation if needed).
   */
  function applyTemplate(tpl: YamlTemplate): void {
    // Case 1: Switching from active template with unsaved changes
    if (hasUnsavedTemplateChanges.value) {
      pendingSwitchTemplate.value = tpl
      pendingAction.value = 'switch'
      showDiscardDialog.value = true
      return
    }

    // Case 2: No active template, but editor has user content
    if (!activeTemplateShortName.value && toValue(editedManifest).trim()) {
      pendingSwitchTemplate.value = tpl
      pendingAction.value = 'switch'
      showDiscardDialog.value = true
      return
    }

    // Apply template
    doApplyTemplate(tpl)
  }

  /**
   * Actually apply template (no confirmation).
   */
  function doApplyTemplate(tpl: YamlTemplate): void {
    activeTemplateShortName.value = tpl.shortName
    activeTemplateOriginalContent.value = tpl.content
    // Update both manifests so diff works correctly
    originalManifest.value = tpl.content
    editedManifest.value = tpl.content
    setEditorValue(tpl.content)
  }

  /**
   * Discard dialog: confirm discard and switch (or new).
   */
  function discardAndSwitch(): void {
    showDiscardDialog.value = false
    if (pendingAction.value === 'new') {
      doNew()
    } else if (pendingSwitchTemplate.value) {
      doApplyTemplate(pendingSwitchTemplate.value)
    }
    pendingSwitchTemplate.value = null
    pendingAction.value = null
  }

  /**
   * Discard dialog: cancel switch.
   */
  function cancelSwitch(): void {
    showDiscardDialog.value = false
    pendingSwitchTemplate.value = null
    pendingAction.value = null
  }

  /**
   * Save changes to active template.
   */
  function saveToActiveTemplate(): void {
    if (!activeTemplateShortName.value || !hasUnsavedTemplateChanges.value) return

    const content = toValue(editedManifest)
    const contentSize = getContentSizeBytes(content)

    // Check single template size limit
    if (contentSize > MAX_TEMPLATE_SIZE_BYTES) {
      showError('Save failed', 'Manifest too large (max 512 KB)')
      return
    }

    // Check total storage limit (excluding current template's old size)
    const currentTemplateSize = getContentSizeBytes(activeTemplateOriginalContent.value)
    const newTotalSize = templatesStore.totalTemplatesSize - currentTemplateSize + contentSize
    if (newTotalSize > MAX_TOTAL_TEMPLATES_SIZE_BYTES) {
      showError('Save failed', 'Storage limit exceeded (max 3 MB total)')
      return
    }

    if (templatesStore.updateContent(activeTemplateShortName.value, content)) {
      activeTemplateOriginalContent.value = content
      // Update originalManifest so diff baseline is updated
      originalManifest.value = content
      success('Template updated', `Saved changes to "${activeTemplate.value?.shortName}"`)
    } else {
      // Fallback for unexpected store failure
      showError('Save failed', 'Could not save template')
    }
  }

  /**
   * Handle template saved (from SaveTemplateDialog).
   */
  function handleTemplateSaved(shortName: string): void {
    success('Template saved', `"${shortName}" added to templates`)

    // Make the new template active
    const newTemplate = templatesStore.getByShortName(shortName)
    if (newTemplate) {
      activeTemplateShortName.value = shortName
      activeTemplateOriginalContent.value = newTemplate.content
      // Update originalManifest so diff baseline is updated
      originalManifest.value = newTemplate.content

      // Scroll sidebar to newly saved template
      nextTick(() => options.scrollToTemplateFn?.(shortName))
    }
  }

  /**
   * Handle template deletion with active template cleanup.
   */
  function handleDeleteTemplate(shortName: string): void {
    // Clear active state if deleting active template
    if (activeTemplateShortName.value === shortName) {
      activeTemplateShortName.value = null
      activeTemplateOriginalContent.value = ''
    }
    templatesStore.remove(shortName)
  }

  /**
   * Clear template state (called after deploy success).
   */
  function clearTemplateState(): void {
    activeTemplateShortName.value = null
    activeTemplateOriginalContent.value = ''
  }

  /**
   * Reset editor to empty state (New manifest).
   * Shows confirmation if there's content in editor.
   */
  function handleNew(): void {
    // Show discard only if there are unsaved template changes or unattached content
    const hasContent = toValue(editedManifest).trim()
    if (hasUnsavedTemplateChanges.value || (!activeTemplateShortName.value && hasContent)) {
      pendingAction.value = 'new'
      showDiscardDialog.value = true
      return
    }

    // Already empty, just ensure clean state
    doNew()
  }

  /**
   * Execute new action (clear editor and session).
   */
  function doNew(): void {
    clearTemplateState() // DRY: reuse existing helper
    originalManifest.value = ''
    editedManifest.value = ''
    setEditorValue('')
    sessionStore.clear() // Clear saved session to prevent restore of old state
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Macro Helpers
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Assign macro number to template with notification.
   */
  function assignMacroToTemplate(shortName: string, num: number): void {
    const previousOwner = templatesStore.getMacroOwnerShortName(num)
    templatesStore.assignMacro(shortName, num as 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9)

    if (previousOwner && previousOwner !== shortName) {
      success('Macro reassigned', `Macro ${num} moved from "${previousOwner}" to "${shortName}"`)
    } else {
      success('Macro assigned', `"${shortName}" is now macro ${num}`)
    }
  }

  /**
   * Get shortName of template that owns a macro number.
   */
  function getMacroOwner(num: number): string | undefined {
    return templatesStore.getMacroOwnerShortName(num)
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Edit Dialog State
  // ═══════════════════════════════════════════════════════════════════════════

  /** Template being edited (null = dialog closed) */
  const editTemplateShortName = ref<string | null>(null)

  /** Edit dialog form values */
  const editShortNameValue = ref('')
  const editDescriptionValue = ref('')

  /** Writable computed for v-model:open */
  const showEditDialog = computed({
    get: () => editTemplateShortName.value !== null,
    set: (v) => { if (!v) editTemplateShortName.value = null },
  })

  /** Validation: short name error */
  const editShortNameError = computed(() => {
    const shortName = editShortNameValue.value.trim()
    if (!shortName) return null
    if (!templatesStore.isValidShortName(shortName)) return 'Max 2 words'
    // Check duplicate only if changed
    if (shortName !== editTemplateShortName.value && templatesStore.isDuplicateShortName(shortName)) {
      return 'Already exists'
    }
    return null
  })

  /** Can submit edit form */
  const canEdit = computed(() => {
    const shortName = editShortNameValue.value.trim()
    if (!shortName) return false
    if (editShortNameError.value) return false
    // Allow save if any field changed
    const template = editTemplateShortName.value
      ? templatesStore.getByShortName(editTemplateShortName.value)
      : null
    if (!template) return false
    const shortNameChanged = shortName !== template.shortName
    const descChanged = editDescriptionValue.value.trim() !== (template.description ?? '')
    return shortNameChanged || descChanged
  })

  /**
   * Start editing template.
   */
  function startEdit(shortName: string): void {
    const template = templatesStore.getByShortName(shortName)
    if (!template) return
    editTemplateShortName.value = shortName
    editShortNameValue.value = template.shortName
    editDescriptionValue.value = template.description ?? ''
    // NOTE: Focus is handled in YamlEditor.vue with editInputRef
  }

  /**
   * Submit edit form.
   */
  function submitEdit(): void {
    if (!canEdit.value || !editTemplateShortName.value) return
    const newShortName = editShortNameValue.value.trim()
    const description = editDescriptionValue.value.trim() || undefined

    if (templatesStore.update(editTemplateShortName.value, newShortName, description)) {
      // Update activeTemplateShortName if we renamed the active template
      if (activeTemplateShortName.value === editTemplateShortName.value) {
        activeTemplateShortName.value = newShortName
      }
      success('Template updated', `Saved "${newShortName}"`)
    }

    editTemplateShortName.value = null
    editShortNameValue.value = ''
    editDescriptionValue.value = ''
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Default Template
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Restore the active built-in template to its original content and show it
   * in the editor. The header offers Restore only on an active built-in (each
   * built-in keeps its own edits); anything else is a no-op.
   */
  function restoreDefaultTemplate(): void {
    const shortName = activeTemplateShortName.value
    if (!shortName || !templatesStore.isDefaultTemplate(shortName)) return

    const originalContent = templatesStore.getDefaultTemplateOriginalContent(shortName)
    templatesStore.restoreDefaultTemplate(shortName)

    activeTemplateOriginalContent.value = originalContent
    originalManifest.value = originalContent
    editedManifest.value = originalContent
    setEditorValue(originalContent)

    success('Template restored', `"${shortName}" restored to original content`)
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Built-in mode
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * The person picks Node or Shell for macro slot 1 (sidebar segment). When a
   * built-in template is open in the editor, the editor follows to the other
   * one — through applyTemplate, so unsaved edits ask first (cancelling keeps
   * the editor as it was; the mode is chosen either way). A default that
   * changes by itself (once the user is named) never switches the editor.
   */
  function setBuiltinMode(mode: BuiltinMode): void {
    const active = activeTemplateShortName.value
    const builtinOpen = !!active && templatesStore.isDefaultTemplate(active)
    if (!templatesStore.setBuiltinMode(mode)) return
    const target = templatesStore.getBuiltin(mode)
    if (builtinOpen && target.shortName !== active) applyTemplate(target)
  }

  /**
   * For an open built-in template that slot 1 does not deploy now, the mode
   * that would make it deploy ('Node' / 'Shell'); null otherwise.
   */
  const activeBuiltinInactiveMode = computed<'Node' | 'Shell' | null>(() => {
    const name = activeTemplateShortName.value
    const mode = name ? templatesStore.getBuiltinMode(name) : null
    if (!mode || mode === templatesStore.effectiveBuiltinMode) return null
    return mode === 'node' ? 'Node' : 'Shell'
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Return
  // ═══════════════════════════════════════════════════════════════════════════

  return {
    // State
    activeTemplateShortName,
    activeTemplateOriginalContent,
    activeTemplate,
    hasUnsavedTemplateChanges,

    // Discard dialog
    showDiscardDialog,
    discardDialogMessage,
    discardAndSwitch,
    cancelSwitch,

    // Sidebar state
    sidebarWidth,
    saveSidebarWidth,
    reorderOtherTemplates,

    // Actions
    applyTemplate,
    saveToActiveTemplate,
    handleTemplateSaved,
    handleDeleteTemplate,
    clearTemplateState,
    handleNew,

    // Macro helpers
    assignMacroToTemplate,
    getMacroOwner,

    // Edit dialog
    showEditDialog,
    editTemplateShortName,
    editShortNameValue,
    editDescriptionValue,
    editShortNameError,
    canEdit,
    startEdit,
    submitEdit,

    // Built-in templates
    restoreDefaultTemplate,
    setBuiltinMode,
    activeBuiltinInactiveMode,
  }
}
