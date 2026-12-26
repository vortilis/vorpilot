/**
 * yamlEditor/types.ts — Shared types and interfaces for YamlEditor composables.
 *
 * Defines return type interfaces for each composable to ensure
 * type safety and proper dependency injection patterns.
 */
import type { Ref, ComputedRef, ShallowRef, WritableComputedRef } from 'vue'
import type { ResourceRef } from '@/stores/bottomPanelStore'
import type {
  ValidationResult,
  ResourceIdentity,
  ParsedDocument,
  NamespaceWarning,
} from '@/features/resources/utils/yamlValidation'
import type { YamlTemplate, BuiltinMode } from '@/stores/yamlTemplatesStore'
import type { HistoryEntry } from '@/stores/yamlEditorHistoryStore'
import type { monaco } from '@/lib/monacoWorker'
import type { ApplyManifestResponse, ResourceApplyResult } from '@/services/adapters/types-actions'

// ═══════════════════════════════════════════════════════════════════════════
// Component Props & Emits
// ═══════════════════════════════════════════════════════════════════════════

export interface YamlEditorProps {
  /** Resource to edit (required in edit mode, optional in createMode) */
  resource?: ResourceRef
  mode: 'view' | 'edit'
  /** Create mode: empty editor for deploying new manifests */
  createMode?: boolean
  /** Cluster ID (required in create mode) */
  clusterId?: string
  /** Compact mode for bottom panel (smaller header) */
  compact?: boolean
  /** Is this the active tab? (only relevant in compact/panel mode) */
  isActive?: boolean
}

export interface YamlEditorEmits {
  (e: 'update:mode', mode: 'view' | 'edit'): void
  (e: 'unsaved-change', hasChanges: boolean): void
  (e: 'saved'): void
  (e: 'deployed', resources: ParsedDocument[]): void
}

// ═══════════════════════════════════════════════════════════════════════════
// Composable Return Types
// ═══════════════════════════════════════════════════════════════════════════

/**
 * useYamlEditorState return type.
 * Foundation composable — core content state management.
 */
/**
 * One document's worth of field-ownership conflicts for the conflict dialog.
 * `resource` is "kind/name" (or "this resource" for the single-doc edit path); each field
 * carries its `fieldPath` and the owning `manager` (empty manager → "another controller").
 */
export interface ConflictGroup {
  resource: string
  fields: { fieldPath: string; manager: string }[]
}

export interface YamlEditorStateReturn {
  // Content refs
  editedManifest: Ref<string>
  originalManifest: Ref<string>
  cleanSnapshot: Ref<string>
  resourceVersion: Ref<string>
  viewMode: Ref<'full' | 'clean'>

  // UI state
  loading: Ref<boolean>
  saving: Ref<boolean>
  loadError: Ref<string | null>
  showConflictDialog: Ref<boolean>
  conflictDetails: Ref<ConflictGroup[]>
  showSaveTemplateDialog: Ref<boolean>

  // Computed
  hasUnsavedChanges: ComputedRef<boolean>

  // Methods
  setContent(edited: string, original: string): void
  resetToOriginal(): void
}

/**
 * useYamlValidation return type.
 * YAML validation with debouncing and Monaco markers.
 */
export interface YamlValidationReturn {
  validationResult: Ref<ValidationResult | null>
  originalIdentity: Ref<ResourceIdentity | null>
  isYamlValid: ComputedRef<boolean>
  validationStatus: ComputedRef<{ status: string; text: string }>

  // Methods
  validate(): void
  updateMarkers(): void
  setValidationResult(result: ValidationResult | null): void
  setOriginalIdentity(identity: ResourceIdentity | null): void
}

/**
 * useMonacoEditor return type.
 * Monaco editor lifecycle (create, destroy, focus, blur, diff toggle).
 */
export interface MonacoEditorReturn {
  editorRef: ShallowRef<monaco.editor.IStandaloneCodeEditor | null>
  diffEditorRef: ShallowRef<monaco.editor.IStandaloneDiffEditor | null>
  showDiff: Ref<boolean>

  // Lifecycle methods
  create(): void
  createDiff(): void
  destroy(): void
  focus(): void
  blur(): void

  // Content methods
  setValue(value: string): void
  /** setValue that keeps the cursor, the scroll position and undo. */
  replaceValue(value: string): void
  getModel(): monaco.editor.ITextModel | null
  getDiffModifiedModel(): monaco.editor.ITextModel | null

  // Diff toggle
  toggleDiff(): void
}

/**
 * useYamlTemplates return type.
 * Template sidebar state and interactions.
 */
export interface YamlTemplatesReturn {
  // State
  activeTemplateShortName: Ref<string | null>
  activeTemplateOriginalContent: Ref<string>
  activeTemplate: ComputedRef<YamlTemplate | null>
  hasUnsavedTemplateChanges: ComputedRef<boolean>

  // Discard dialog
  showDiscardDialog: Ref<boolean>
  discardDialogMessage: ComputedRef<string>
  discardAndSwitch(): void
  cancelSwitch(): void

  // Sidebar state (replaces carousel)
  sidebarWidth: Ref<number>
  saveSidebarWidth(width: number): void
  reorderOtherTemplates(fromIndex: number, toIndex: number): void

  // Actions
  applyTemplate(tpl: YamlTemplate): void
  saveToActiveTemplate(): void
  handleTemplateSaved(shortName: string): void
  handleDeleteTemplate(shortName: string): void
  clearTemplateState(): void
  handleNew(): void

  // Macro helpers
  assignMacroToTemplate(shortName: string, num: number): void
  getMacroOwner(num: number): string | undefined

  // Edit dialog (NOTE: editInputRef stays in YamlEditor.vue as template ref)
  showEditDialog: WritableComputedRef<boolean>
  editTemplateShortName: Ref<string | null>
  editShortNameValue: Ref<string>
  editDescriptionValue: Ref<string>
  editShortNameError: ComputedRef<string | null>
  canEdit: ComputedRef<boolean>
  startEdit(shortName: string): void
  submitEdit(): void

  // Built-in templates: restore the active one
  restoreDefaultTemplate(): void
  /** Pick Node or Shell for macro slot 1; an open built-in follows. */
  setBuiltinMode(mode: BuiltinMode): void
  /** 'Node' / 'Shell' when the open built-in is not the one slot 1 deploys now. */
  activeBuiltinInactiveMode: ComputedRef<'Node' | 'Shell' | null>
}

/**
 * useYamlOperations return type.
 * API operations — load, save, deploy, conflict handling.
 */
export interface YamlOperationsReturn {
  loadManifest(): Promise<void>
  /** Re-read after a changed identity unless edited or in create mode. */
  reloadForIdentity(): void
  saveManifest(): Promise<void>
  deployManifest(): Promise<void>
  deleteManifest(): Promise<void>
  checkForConflict(): Promise<boolean>
  reloadAndDiscard(): Promise<void>
  forceApply(): Promise<void>
  toggleViewMode(newMode: 'full' | 'clean'): Promise<void>
}

/**
 * useYamlKeyboard return type.
 * Keyboard layer registration and event handling.
 */
export interface YamlKeyboardReturn {
  register(): void
  unregister(): void
}

// ═══════════════════════════════════════════════════════════════════════════
// Composable Options (Input Types)
// ═══════════════════════════════════════════════════════════════════════════

/**
 * Options for useYamlValidation composable.
 */
export interface YamlValidationOptions {
  editedManifest: Ref<string>
  mode: () => 'view' | 'edit'
  getEditorModel: () => monaco.editor.ITextModel | null
  showDiff: Ref<boolean>
  getDiffModifiedModel: () => monaco.editor.ITextModel | null
}

/**
 * Options for useMonacoEditor composable.
 */
export interface MonacoEditorOptions {
  containerRef: Ref<HTMLElement | null>
  editedManifest: Ref<string>
  originalManifest: Ref<string>
  mode: () => 'view' | 'edit'
  hasUnsavedChanges: ComputedRef<boolean>
  onContentChange: () => void
  onSave: () => void
  /** E pressed with the focus in the manifest in view mode. */
  onEditRequest: () => void
}

/**
 * Options for useYamlTemplates composable.
 */
export interface YamlTemplatesOptions {
  editedManifest: Ref<string>
  originalManifest: Ref<string>
  isYamlValid: ComputedRef<boolean>
  setEditorValue: (value: string) => void
  /** Callback to scroll sidebar to a template by shortName (injected from YamlEditor.vue) */
  scrollToTemplateFn?: (shortName: string) => void
}

/**
 * Options for useYamlOperations composable.
 */
export interface YamlOperationsOptions {
  props: () => YamlEditorProps
  state: YamlEditorStateReturn
  validation: YamlValidationReturn
  editor: MonacoEditorReturn
  templates: {
    clearTemplateState: () => void
    activeTemplateShortName: Ref<string | null>
    activeTemplate: ComputedRef<YamlTemplate | null>
  }
  onSaved: () => void
  onDeployed: (resources: ParsedDocument[]) => void
}

/**
 * Options for useYamlKeyboard composable.
 */
export interface YamlKeyboardOptions {
  props: () => YamlEditorProps
  state: YamlEditorStateReturn
  editor: MonacoEditorReturn
  operations: YamlOperationsReturn
  editorContainerRef: Ref<HTMLElement | null>
  isAnyDialogOpen: ComputedRef<boolean>
  discardAndSwitchToView: () => Promise<void>
  switchToEditMode: () => void
  handleNew: () => void
  saveToActiveTemplate: () => void
  showSaveAsDialog: () => void
  activeTemplateShortName: Ref<string | null>
}

// ═══════════════════════════════════════════════════════════════════════════
// History Types
// ═══════════════════════════════════════════════════════════════════════════

/**
 * useYamlHistory return type.
 * History UI logic for loading entries.
 */
export interface YamlHistoryReturn {
  entries: ComputedRef<HistoryEntry[]>
  hasHistory: ComputedRef<boolean>
  formatEntryTime: (timestamp: number) => string
  handleLoadHistoryEntry: (entryId: string) => Promise<void>
  clearHistory: () => void
}

/**
 * Options for useYamlHistory composable.
 */
export interface YamlHistoryOptions {
  hasUnsavedChanges: ComputedRef<boolean>
  setContent: (edited: string, original: string) => void
  setEditorValue: (value: string) => void
  setActiveTemplate: (shortName: string | null, originalContent: string) => void
  validate: () => void
}

/**
 * useDeployValidation return type.
 * Deploy validation dialogs and namespace checks.
 */
export interface UseDeployValidationReturn {
  checkNamespaceWarnings: (documents: ParsedDocument[]) => NamespaceWarning[]
  showNamespaceWarnings: (warnings: NamespaceWarning[]) => Promise<boolean>
  /** `hint`: one line of advice shown under the message. */
  showDeployDryRunErrors: (result: ApplyManifestResponse, actionLabel?: string, failuresOverride?: ResourceApplyResult[], hint?: string) => Promise<boolean>
}
