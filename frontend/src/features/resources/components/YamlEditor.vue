<template>
  <div ref="yamlEditorRef" class="yaml-editor" :class="{ compact: compact }">
    <!-- Header: save/deploy/status only (carousel removed) -->
    <YamlEditorHeader
      :create-mode="createMode"
      :mode="props.mode"
      :compact="compact"
      :indicator-state="indicatorState"
      :validation-status-text="validation.validationStatus.value.text"
      :is-over-size-limit="isOverSizeLimit"
      :content-size-bytes="contentSizeBytes"
      :resource-version="state.resourceVersion.value"
      :edited-manifest="state.editedManifest.value"
      :saving="state.saving.value"
      :loading="state.loading.value"
      :is-yaml-valid="validation.isYamlValid.value"
      :has-unsaved-changes="state.hasUnsavedChanges.value"
      :show-diff="editor.showDiff.value"
      :view-mode="state.viewMode.value"
      :active-template-short-name="templates.activeTemplateShortName.value"
      :active-template="templates.activeTemplate.value"
      :has-unsaved-template-changes="templates.hasUnsavedTemplateChanges.value"
      :has-history="history.hasHistory.value"
      :history-entries="history.entries.value"
      :alt-key="altKey"
      :format-entry-time="history.formatEntryTime"
      :is-default-template-modified="!!templates.activeTemplate.value && templatesStore.isBuiltinModified(templates.activeTemplate.value.shortName)"
      :macro-numbers="templatesStore.MACRO_NUMBERS"
      :get-macro-owner="templates.getMacroOwner"
      :inactive-builtin-mode="templates.activeBuiltinInactiveMode.value"
      @save-to-active-template="templates.saveToActiveTemplate"
      @show-save-template-dialog="state.showSaveTemplateDialog.value = true"
      @start-edit="templates.startEdit"
      @assign-macro="templates.assignMacroToTemplate"
      @clear-macro="templatesStore.clearMacro"
      @delete-template="templates.handleDeleteTemplate"
      @restore-default-template="templates.restoreDefaultTemplate"
      @load-history-entry="history.handleLoadHistoryEntry"
      @clear-history="history.clearHistory"
      @toggle-mode="toggleMode"
      @toggle-view-mode="operations.toggleViewMode"
      @deploy="operations.deployManifest"
      @delete-manifest="operations.deleteManifest"
      @save="operations.saveManifest"
      @toggle-diff="editor.toggleDiff"
      @discard="discardChanges"
    />

    <!-- Body: sidebar + editor (or loading/error) -->
    <div class="yaml-editor__body">
      <!-- Template sidebar (createMode only) -->
      <TemplateSidebar
        v-if="createMode"
        ref="sidebarRef"
        :macro-templates="templatesStore.macroTemplates"
        :other-templates="templatesStore.otherTemplates"
        :active-template-short-name="templates.activeTemplateShortName.value"
        :is-default-template-modified="templatesStore.isDefaultTemplateModified"
        :sidebar-width="templates.sidebarWidth.value"
        :alt-key="altKey"
        :builtin-mode="templatesStore.effectiveBuiltinMode"
        :can-set-builtin-mode="templatesStore.canSetBuiltinMode"
        @set-builtin-mode="templates.setBuiltinMode"
        @apply-template="templates.applyTemplate"
        @handle-new="templates.handleNew"
        @show-new-from-template-dialog="showNewFromTemplateDialog = true"
        @open-file-dialog="openFileDialog()"
        @resize="templates.saveSidebarWidth"
        @reorder="templates.reorderOtherTemplates"
      />

      <!-- Loading state -->
      <div v-if="state.loading.value" class="yaml-editor__loading">
        <Loader2 class="size-8 animate-spin text-muted-foreground" />
        <span class="mt-2 text-muted-foreground">Loading manifest...</span>
      </div>

      <!-- Error state -->
      <div v-else-if="state.loadError.value" class="yaml-editor__error">
        <AlertCircle class="size-8 text-destructive" />
        <span class="mt-2 text-destructive">{{ state.loadError.value }}</span>
        <Button variant="outline" size="sm" class="mt-4" @click="operations.loadManifest">
          Retry
        </Button>
      </div>

      <!-- Monaco Editor -->
      <div
        v-else
        ref="editorContainerRef"
        class="yaml-editor__monaco"
      />
    </div>

    <!-- Conflict Dialog -->
    <Dialog v-model:open="state.showConflictDialog.value">
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Conflict Detected</DialogTitle>
          <DialogDescription>
            This resource was modified by another process while you were editing.
            Your version: v{{ state.resourceVersion.value }}
          </DialogDescription>
        </DialogHeader>

        <!-- Structured per-document field-ownership conflicts -->
        <div
          v-if="state.conflictDetails.value.length > 0"
          class="flex flex-col gap-3 mt-2 text-sm"
        >
          <div
            v-for="group in state.conflictDetails.value"
            :key="group.resource"
            class="rounded-md border border-border p-3"
          >
            <div class="font-medium text-foreground">{{ group.resource }}</div>
            <ul class="mt-1 flex flex-col gap-1 text-muted-foreground">
              <li v-for="field in group.fields" :key="`${field.fieldPath} ${field.manager}`">
                <code class="text-foreground">{{ field.fieldPath }}</code>
                owned by <span class="text-foreground">{{ field.manager }}</span>
              </li>
            </ul>
          </div>
        </div>

        <div class="flex flex-col gap-3 mt-4">
          <Button variant="outline" @click="operations.reloadAndDiscard">
            <RefreshCw class="size-4 mr-2" />
            Discard my changes, reload latest
          </Button>
          <Button variant="destructive" @click="operations.forceApply">
            <AlertTriangle class="size-4 mr-2" />
            Overwrite with my changes
          </Button>
        </div>
      </DialogContent>
    </Dialog>

    <!-- Save Template Dialog -->
    <SaveTemplateDialog
      v-model:open="state.showSaveTemplateDialog.value"
      :content="state.editedManifest.value"
      @saved="templates.handleTemplateSaved"
      @delete-template="templates.handleDeleteTemplate"
    />

    <!-- New from Template Dialog -->
    <NewFromTemplateDialog
      v-model:open="showNewFromTemplateDialog"
      :cluster-id="props.clusterId ?? props.resource?.clusterId ?? ''"
      @generated="handleNewFromTemplateGenerated"
    />

    <!-- Edit Template Dialog -->
    <EditTemplateDialog
      :open="templates.showEditDialog.value"
      :short-name-value="templates.editShortNameValue.value"
      :description-value="templates.editDescriptionValue.value"
      :short-name-error="templates.editShortNameError.value"
      :can-edit="templates.canEdit.value"
      @update:open="templates.showEditDialog.value = $event"
      @update:short-name-value="templates.editShortNameValue.value = $event"
      @update:description-value="templates.editDescriptionValue.value = $event"
      @submit="templates.submitEdit"
    />

    <!-- Discard Template Changes Dialog -->
    <DiscardChangesDialog
      :open="templates.showDiscardDialog.value"
      :message="templates.discardDialogMessage.value"
      @update:open="templates.showDiscardDialog.value = $event"
      @cancel="templates.cancelSwitch"
      @discard="templates.discardAndSwitch"
    />
  </div>
</template>

<script setup lang="ts">
/**
 * YamlEditor - Monaco-based YAML editor with view/edit modes.
 *
 * Features:
 * - Full/Clean view toggle: full manifest (default) or clean (no runtime metadata)
 * - Content-based conflict detection (compares clean snapshots, not resourceVersion)
 * - Theme sync with app themes (dark/light/monokai/dracula)
 * - Conflict detection and resolution dialog (a local Dialog: queued notices of
 *   the action dialogs store are held while it is open, useYamlLoadSave)
 * - Side-by-side diff view for comparing changes (Ctrl+D)
 * - Keyboard shortcuts: ESC, E (view → edit), Ctrl+S/Cmd+S (save), Ctrl+D/Cmd+D (diff)
 * - Wildcard keyboard handler blocks table actions when active
 *
 * Refactored to use composables for better testability and maintainability.
 * See @/composables/yamlEditor for implementation details.
 */
import { ref, computed, watch, onMounted, onUnmounted, onBeforeUnmount } from 'vue'
import { useFileDialog } from '@vueuse/core'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useYamlTemplatesStore, MAX_TEMPLATE_SIZE_BYTES, getContentSizeBytes } from '@/stores/yamlTemplatesStore'
import { useYamlEditorSessionStore } from '@/stores/yamlEditorSessionStore'
import { isMac } from '@/composables/usePlatform'
import { useNotifications } from '@/composables/useNotifications'
import { onIdentityChange } from '@/composables/useIdentityChange'
import type { ResourceRef } from '@/stores/bottomPanelStore'
import type { ParsedDocument } from '@/features/resources/utils/yamlValidation'

// Composables
import {
  useYamlEditorState,
  useYamlValidation,
  useMonacoEditor,
  useYamlTemplates,
  useYamlOperations,
  useYamlKeyboard,
  useYamlHistory,
} from '@/composables/yamlEditor'

// UI Components
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
} from '@/components/ui/dialog'
import SaveTemplateDialog from './SaveTemplateDialog.vue'
import NewFromTemplateDialog from './NewFromTemplateDialog.vue'
import {
  YamlEditorHeader,
  EditTemplateDialog,
  DiscardChangesDialog,
  TemplateSidebar,
} from './yaml-editor'

// Icons
import {
  Loader2,
  AlertCircle,
  RefreshCw,
  AlertTriangle,
} from 'lucide-vue-next'

// ═══════════════════════════════════════════════════════════════════════════
// Props & Emits
// ═══════════════════════════════════════════════════════════════════════════

const props = defineProps<{
  resource?: ResourceRef
  mode: 'view' | 'edit'
  createMode?: boolean
  clusterId?: string
  compact?: boolean
  isActive?: boolean
}>()

const emit = defineEmits<{
  'update:mode': [mode: 'view' | 'edit']
  'unsaved-change': [hasChanges: boolean]
  'saved': []
  'deployed': [resources: ParsedDocument[]]
}>()

// ═══════════════════════════════════════════════════════════════════════════
// External Stores
// ═══════════════════════════════════════════════════════════════════════════

const dialogStore = useActionDialogsStore()
const templatesStore = useYamlTemplatesStore()
const sessionStore = useYamlEditorSessionStore()
const { success: notifySuccess, error: notifyError } = useNotifications()

// ═══════════════════════════════════════════════════════════════════════════
// Template Refs
// ═══════════════════════════════════════════════════════════════════════════

const yamlEditorRef = ref<HTMLElement | null>(null)
const editorContainerRef = ref<HTMLElement | null>(null)
const sidebarRef = ref<InstanceType<typeof TemplateSidebar> | null>(null)
const showNewFromTemplateDialog = ref(false)

// File dialog for "From File..." feature
const { open: openFileDialog, onChange: onFileSelected } = useFileDialog({
  accept: '.yaml,.yml',
  multiple: false,
})

// ═══════════════════════════════════════════════════════════════════════════
// Composables Setup
// ═══════════════════════════════════════════════════════════════════════════

// 1. Foundation state (no dependencies)
const state = useYamlEditorState()

// 2. Monaco editor (depends on state)
const editor = useMonacoEditor({
  containerRef: editorContainerRef,
  editedManifest: state.editedManifest,
  originalManifest: state.originalManifest,
  mode: () => props.mode,
  hasUnsavedChanges: state.hasUnsavedChanges,
  onContentChange: () => validation.validate(),
  onSave: () => props.createMode ? operations.deployManifest() : operations.saveManifest(),
  onEditRequest: () => switchToEditMode(),
})

// 3. Validation (depends on editor for model getters)
const validation = useYamlValidation({
  editedManifest: state.editedManifest,
  mode: () => props.mode,
  getEditorModel: () => editor.getModel(),
  showDiff: editor.showDiff,
  getDiffModifiedModel: () => editor.getDiffModifiedModel(),
})

// 4. Templates (depends on state, editor)
const templates = useYamlTemplates({
  editedManifest: state.editedManifest,
  originalManifest: state.originalManifest,
  isYamlValid: validation.isYamlValid,
  setEditorValue: (v) => editor.setValue(v),
  scrollToTemplateFn: (shortName) => sidebarRef.value?.scrollToTemplate(shortName),
})

// 5. Operations (depends on state, validation, editor, templates)
const operations = useYamlOperations({
  props: () => props,
  state,
  validation,
  editor,
  templates: {
    clearTemplateState: templates.clearTemplateState,
    activeTemplateShortName: templates.activeTemplateShortName,
    activeTemplate: templates.activeTemplate,
  },
  onSaved: () => emit('saved'),
  onDeployed: (resources) => emit('deployed', resources),
})

// 6. History (depends on state, editor, templates, validation)
const history = useYamlHistory({
  hasUnsavedChanges: computed(() =>
    templates.hasUnsavedTemplateChanges.value ||
    (state.editedManifest.value.trim() !== '' && !templates.activeTemplateShortName.value)
  ),
  setContent: (edited, original) => {
    state.editedManifest.value = edited
    state.originalManifest.value = original
  },
  setEditorValue: editor.setValue,
  setActiveTemplate: (shortName, originalContent) => {
    templates.activeTemplateShortName.value = shortName
    templates.activeTemplateOriginalContent.value = originalContent
  },
  validate: validation.validate,
})

// ═══════════════════════════════════════════════════════════════════════════
// Cross-Composable Computed (defined before keyboard which needs isAnyDialogOpen)
// ═══════════════════════════════════════════════════════════════════════════

/** Platform-specific Alt key display */
const altKey = computed(() => isMac() ? '⌥' : 'Alt+')

/** Check if any dialog is open (to skip keyboard handling) */
const isAnyDialogOpen = computed(() =>
  state.showConflictDialog.value ||
  state.showSaveTemplateDialog.value ||
  showNewFromTemplateDialog.value ||
  templates.showEditDialog.value ||
  templates.showDiscardDialog.value
)

/**
 * Indicator state: only one indicator shown at a time.
 * Priority: error > unsaved > mode badge
 */
const indicatorState = computed<'edit' | 'view' | 'unsaved' | 'error'>(() => {
  if (props.createMode) {
    if (!state.editedManifest.value) return 'edit'
    if (!validation.isYamlValid.value) return 'error'
    if (templates.activeTemplateShortName.value && !templates.hasUnsavedTemplateChanges.value) return 'edit'
    return 'unsaved'
  }
  if (props.mode === 'view') return 'view'
  if (!validation.isYamlValid.value) return 'error'
  if (state.hasUnsavedChanges.value) return 'unsaved'
  return 'edit'
})

/** Content size in bytes (for size limit check) */
const contentSizeBytes = computed(() =>
  getContentSizeBytes(state.editedManifest.value)
)

/** Size limit exceeded (createMode only) */
const isOverSizeLimit = computed(() =>
  props.createMode && contentSizeBytes.value > MAX_TEMPLATE_SIZE_BYTES
)

// ═══════════════════════════════════════════════════════════════════════════
// UI Handlers (defined before keyboard composable which needs them as callbacks)
// ═══════════════════════════════════════════════════════════════════════════

/** Toggle mode (used by button click) */
async function toggleMode() {
  const newMode = props.mode === 'view' ? 'edit' : 'view'

  if (props.mode === 'edit' && state.hasUnsavedChanges.value) {
    const confirmResult = await dialogStore.confirm({
      title: 'Discard unsaved changes?',
      message: 'You have unsaved changes that will be lost.',
      resourceNames: props.resource ? [props.resource.name] : ['New manifest'],
      confirmLabel: 'Discard',
      danger: true,
    })
    if (confirmResult !== 'confirm') return
  }

  emit('update:mode', newMode)
}

/** Switch to edit mode (from keyboard shortcut) */
function switchToEditMode() {
  if (props.mode === 'view') {
    emit('update:mode', 'edit')
  }
}

/** Discard changes and switch to view mode (from ESC key) */
async function discardAndSwitchToView() {
  if (!state.hasUnsavedChanges.value) {
    emit('update:mode', 'view')
    return
  }

  const confirmResult = await dialogStore.confirm({
    title: 'Discard unsaved changes?',
    message: 'Your changes will be lost.',
    resourceNames: props.resource ? [props.resource.name] : ['New manifest'],
    confirmLabel: 'Discard',
    danger: true,
  })

  if (confirmResult !== 'confirm') return

  state.resetToOriginal()
  if (editor.showDiff.value) {
    editor.toggleDiff()
  } else {
    editor.setValue(state.originalManifest.value)
  }
  emit('update:mode', 'view')
}

// 7. Keyboard (depends on all above + isAnyDialogOpen + callbacks)
const keyboard = useYamlKeyboard({
  props: () => props,
  state,
  editor,
  operations,
  editorContainerRef,
  isAnyDialogOpen,
  discardAndSwitchToView,
  switchToEditMode,
  handleNew: templates.handleNew,
  saveToActiveTemplate: templates.saveToActiveTemplate,
  showSaveAsDialog: () => { state.showSaveTemplateDialog.value = true },
  activeTemplateShortName: templates.activeTemplateShortName,
})

/**
 * Handle generated manifest from NewFromTemplateDialog.
 * Clears active template state (like "New") and populates editor.
 */
function handleNewFromTemplateGenerated(yaml: string): void {
  templates.clearTemplateState()
  state.editedManifest.value = yaml
  state.originalManifest.value = yaml
  editor.setValue(yaml)
  validation.validate()
}

/**
 * Handle file selected from "From File..." dialog.
 * Reads YAML content and populates editor.
 */
onFileSelected((files) => {
  if (!files?.length) return
  const file = files[0]

  // Validate file size (max 1MB for safety)
  const maxSize = 1024 * 1024
  if (file.size > maxSize) {
    notifyError('File too large', `Maximum size is 1MB, got ${Math.round(file.size / 1024)}KB`)
    return
  }

  const reader = new FileReader()

  reader.onload = (e) => {
    const content = e.target?.result as string
    if (!content?.trim()) {
      notifyError('Empty file', 'The selected file is empty')
      return
    }
    templates.clearTemplateState()
    state.editedManifest.value = content
    state.originalManifest.value = content
    editor.setValue(content)
    validation.validate()
    notifySuccess(`Loaded ${file.name}`)
  }

  reader.onerror = () => {
    notifyError('Failed to read file', reader.error?.message || 'Unknown error')
  }

  reader.readAsText(file)
})

/** Discard changes (from button click) */
async function discardChanges() {
  const confirmResult = await dialogStore.confirm({
    title: 'Discard all changes?',
    message: 'Your changes will be lost.',
    resourceNames: props.resource ? [props.resource.name] : ['New manifest'],
    confirmLabel: 'Discard',
    danger: true,
  })

  if (confirmResult === 'confirm') {
    state.resetToOriginal()
    if (editor.showDiff.value) {
      editor.toggleDiff()
    } else {
      editor.setValue(state.originalManifest.value)
    }
  }
}

// ═══════════════════════════════════════════════════════════════════════════
// Watchers
// ═══════════════════════════════════════════════════════════════════════════

// Emit unsaved changes
watch(state.hasUnsavedChanges, (value) => {
  emit('unsaved-change', value)
})

// Reload on resource change
watch(() => props.resource, () => {
  validation.setValidationResult(null)
  validation.setOriginalIdentity(null)
  operations.loadManifest()
}, { deep: true })

// Re-read the manifest after a changed identity; the guard
// (unsaved edits, create mode) lives in useYamlLoadSave.reloadForIdentity.
onIdentityChange(operations.reloadForIdentity)

// ═══════════════════════════════════════════════════════════════════════════
// Session State Preservation (createMode only)
// ═══════════════════════════════════════════════════════════════════════════

function saveSessionState(): void {
  if (!state.editedManifest.value.trim()) return

  sessionStore.save({
    editedManifest: state.editedManifest.value,
    originalManifest: state.originalManifest.value,
    activeTemplateShortName: templates.activeTemplateShortName.value,
    activeTemplateOriginalContent: templates.activeTemplateOriginalContent.value,
    showDiff: editor.showDiff.value,
    validationResult: validation.validationResult.value,
    savedAt: Date.now(),
  })
}

function restoreSessionState(): boolean {
  const saved = sessionStore.get()
  if (!saved) return false

  state.editedManifest.value = saved.editedManifest
  state.originalManifest.value = saved.originalManifest

  if (saved.activeTemplateShortName) {
    const template = templatesStore.getByShortName(saved.activeTemplateShortName)
    if (template) {
      templates.activeTemplateShortName.value = saved.activeTemplateShortName
      templates.activeTemplateOriginalContent.value = saved.activeTemplateOriginalContent
    } else {
      templates.activeTemplateShortName.value = null
      templates.activeTemplateOriginalContent.value = ''
    }
  } else {
    templates.activeTemplateShortName.value = null
    templates.activeTemplateOriginalContent.value = ''
  }

  editor.showDiff.value = saved.showDiff
  validation.setValidationResult(saved.validationResult)

  return true
}

// ═══════════════════════════════════════════════════════════════════════════
// Click-outside handling (panel mode only)
// ═══════════════════════════════════════════════════════════════════════════

function handleClickOutside(event: MouseEvent) {
  if (!props.compact || props.mode !== 'edit') return

  const target = event.target as HTMLElement

  if (target.closest('[data-dialog-overlay]') ||
      target.closest('[data-dialog-content]') ||
      target.closest('[role="dialog"]') ||
      target.closest('[role="alertdialog"]')) {
    return
  }

  if (yamlEditorRef.value && !yamlEditorRef.value.contains(target)) {
    discardAndSwitchToView()
  }
}

// ═══════════════════════════════════════════════════════════════════════════
// Lifecycle
// ═══════════════════════════════════════════════════════════════════════════

// onMounted awaits the manifest. An editor removed meanwhile (Esc during the
// load, a new target remounting the routed view) must not create
// Monaco, the keyboard layer or the document listener afterwards: onUnmounted
// has already run and would never remove them, and the dead wildcard layer
// would swallow keys app-wide.
let unmounted = false

onMounted(async () => {
  if (props.createMode) {
    const restored = restoreSessionState()
    if (!restored) {
      state.editedManifest.value = ''
      state.originalManifest.value = ''
    }
  } else {
    await operations.loadManifest()
    if (unmounted) return
  }

  // Create editor based on showDiff state
  if (editor.showDiff.value && state.editedManifest.value !== state.originalManifest.value) {
    editor.createDiff()
  } else {
    if (editor.showDiff.value) editor.showDiff.value = false
    editor.create()
  }

  // Apply initial validation markers after editor is created
  validation.updateMarkers()
  keyboard.register()

  // Focus editor if already in edit mode on mount
  if (props.mode === 'edit' || props.createMode) {
    editor.focus()
  }

  document.addEventListener('mousedown', handleClickOutside)
})

onBeforeUnmount(() => {
  if (props.createMode) {
    saveSessionState()
  }
})

onUnmounted(() => {
  unmounted = true
  keyboard.unregister()
  editor.destroy()
  document.removeEventListener('mousedown', handleClickOutside)
})
</script>

<style scoped>
.yaml-editor {
  display: flex;
  flex-direction: column;
  height: 100%;
  background: var(--background);
}

.yaml-editor__body {
  display: flex;
  flex-direction: row;
  flex: 1;
  min-height: 0;
}

.yaml-editor__loading,
.yaml-editor__error {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
}

.yaml-editor__monaco {
  flex: 1;
  min-height: 200px;
}
</style>
