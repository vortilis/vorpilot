/**
 * useYamlEditorState.ts — Foundation composable for YamlEditor.
 *
 * Manages core content state:
 * - editedManifest / originalManifest / cleanSnapshot
 * - resourceVersion / viewMode
 * - UI flags (loading, saving, errors, dialogs)
 * - hasUnsavedChanges computed
 *
 * This is the foundation layer with no dependencies on other composables.
 */
import { ref, computed } from 'vue'
import type { YamlEditorStateReturn, ConflictGroup } from './types'

/**
 * Foundation composable — core content state management.
 *
 * @returns State refs, computed values, and methods for content management
 */
export function useYamlEditorState(): YamlEditorStateReturn {
  // ═══════════════════════════════════════════════════════════════════════════
  // Content State
  // ═══════════════════════════════════════════════════════════════════════════

  /** Current edited content (what user sees/modifies) */
  const editedManifest = ref('')

  /** Original content (baseline for hasUnsavedChanges) */
  const originalManifest = ref('')

  /** Clean manifest snapshot for content-based conflict detection */
  const cleanSnapshot = ref('')

  /** Resource version from server */
  const resourceVersion = ref('')

  /** Display mode: full manifest or clean (no runtime metadata) */
  const viewMode = ref<'full' | 'clean'>('clean')

  // ═══════════════════════════════════════════════════════════════════════════
  // UI State
  // ═══════════════════════════════════════════════════════════════════════════

  /** Loading state for manifest fetch */
  const loading = ref(false)

  /** Saving state for apply operations */
  const saving = ref(false)

  /** Error message from failed load */
  const loadError = ref<string | null>(null)

  /** Show conflict resolution dialog */
  const showConflictDialog = ref(false)

  /**
   * Structured field-ownership conflicts grouped per document, surfaced in
   * the conflict dialog. Empty when the dialog is driven by a stale-resourceVersion
   * (Aborted) conflict rather than a returned conflicts[] payload.
   */
  const conflictDetails = ref<ConflictGroup[]>([])

  /** Show save template dialog */
  const showSaveTemplateDialog = ref(false)

  // ═══════════════════════════════════════════════════════════════════════════
  // Computed
  // ═══════════════════════════════════════════════════════════════════════════

  /** True when edited content differs from original */
  const hasUnsavedChanges = computed(() =>
    originalManifest.value !== editedManifest.value
  )

  // ═══════════════════════════════════════════════════════════════════════════
  // Methods
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Set both edited and original content.
   * Used when loading manifest or applying template.
   */
  function setContent(edited: string, original: string): void {
    editedManifest.value = edited
    originalManifest.value = original
  }

  /**
   * Reset edited content to original.
   * Used when discarding changes.
   */
  function resetToOriginal(): void {
    editedManifest.value = originalManifest.value
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Return
  // ═══════════════════════════════════════════════════════════════════════════

  return {
    // Content
    editedManifest,
    originalManifest,
    cleanSnapshot,
    resourceVersion,
    viewMode,

    // UI State
    loading,
    saving,
    loadError,
    showConflictDialog,
    conflictDetails,
    showSaveTemplateDialog,

    // Computed
    hasUnsavedChanges,

    // Methods
    setContent,
    resetToOriginal,
  }
}
