/**
 * useYamlLoadSave.ts — Load, save, and conflict resolution operations for YamlEditor.
 *
 * Handles:
 * - Load manifest (full/clean modes)
 * - Save manifest with conflict detection, classification, and dry-run; the
 *   confirmation shows the API server's warnings of the dry-run, and the
 *   warnings the write drew beyond them follow as a notice
 *   (useApplyWarningsNotice)
 * - Conflict resolution (reload/force apply — its notice has every warning of
 *   the write, there was no dry-run); notices are held while the conflict
 *   dialog is open
 * - View mode toggle (full/clean)
 *
 * Extracted from useYamlOperations.ts as part of large file refactoring.
 */
import { getCurrentScope, onScopeDispose, toValue, watch } from 'vue'
import { parseManifest, stringifyManifest } from '@/lib/manifestYaml'
import { useScoutClient } from '@/services/scoutClient'
import { useNotifications } from '@/composables/useNotifications'
import { useActionDialogsStore, type ConfirmResult } from '@/stores/actionDialogsStore'
import { classifyGrpcError } from '@/services/resourceActions-workload'
import {
  validateYamlSyntax,
  classifyDocuments,
  type ClassificationResult,
} from '@/features/resources/utils/yamlValidation'
import { partitionDryRunFailures, buildConflictLines } from '@/features/resources/utils/dryRunNamespace'
import type { ApplyManifestResponse, ApplyMode } from '@/services/adapters/types-actions'
import { APPLY_WARNED_TITLE, applyWarnings, confirmWarningLines } from '@/lib/applyWarnings'
import { useApplyWarningsNotice } from '@/composables/useApplyWarningsNotice'
import type { YamlEditorProps, YamlEditorStateReturn, YamlValidationReturn, MonacoEditorReturn, ConflictGroup } from './types'
import { useDeployValidation } from './useDeployValidation'

/**
 * Options for useYamlLoadSave composable.
 */
interface YamlLoadSaveOptions {
  props: () => YamlEditorProps
  state: YamlEditorStateReturn
  validation: YamlValidationReturn
  editor: MonacoEditorReturn
  onSaved: () => void
}

/**
 * Load, save, and conflict resolution composable.
 */
export function useYamlLoadSave(options: YamlLoadSaveOptions) {
  const { props, state, validation, editor, onSaved } = options

  const client = useScoutClient()
  const { success, error: showError, warning } = useNotifications()
  const dialogStore = useActionDialogsStore()
  const deployValidation = useDeployValidation()
  const warningsNotice = useApplyWarningsNotice()

  // The conflict dialog is YamlEditor's own, not the store's: hold notices
  // while it is open so one does not cover it. Synchronous, so a notice queued
  // in the same tick as the conflict never shows first.
  let releaseConflictHold: (() => void) | null = null
  watch(state.showConflictDialog, (open) => {
    if (open) releaseConflictHold ??= dialogStore.holdNotices()
    else {
      releaseConflictHold?.()
      releaseConflictHold = null
    }
  }, { immediate: true, flush: 'sync' })
  if (getCurrentScope()) onScopeDispose(() => releaseConflictHold?.())

  // ═══════════════════════════════════════════════════════════════════════════
  // Helper Functions
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Build common manifest request params (DRY helper for load/check/refresh/toggle).
   * Only valid when props.resource is defined (not in createMode).
   */
  function buildManifestRequest(exportMode: boolean) {
    const propsValue = toValue(props)
    if (!propsValue.resource) {
      throw new Error('buildManifestRequest called without resource (createMode?)')
    }
    return {
      clusterId: propsValue.resource.clusterId,
      namespace: propsValue.resource.namespace,
      resourceType: propsValue.resource.kind,
      name: propsValue.resource.name,
      format: 'yaml' as const,
      exportMode,
    }
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Load Operations
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Load manifest from server.
   */
  async function loadManifest(): Promise<void> {
    state.loading.value = true
    state.loadError.value = null

    try {
      if (!client.getManifest) {
        throw new Error('getManifest not supported by this adapter')
      }

      const isClean = state.viewMode.value === 'clean'

      if (isClean) {
        // Clean mode: single request — display and snapshot are identical
        const result = await client.getManifest(buildManifestRequest(true))
        state.originalManifest.value = result.manifest
        state.editedManifest.value = result.manifest
        state.resourceVersion.value = result.resourceVersion
        state.cleanSnapshot.value = result.manifest
      } else {
        // Full mode: parallel requests for display (full) and snapshot (clean)
        const [displayResult, cleanResult] = await Promise.all([
          client.getManifest(buildManifestRequest(false)),
          client.getManifest(buildManifestRequest(true)),
        ])
        state.originalManifest.value = displayResult.manifest
        state.editedManifest.value = displayResult.manifest
        state.resourceVersion.value = displayResult.resourceVersion
        state.cleanSnapshot.value = cleanResult.manifest
      }

      // Update editor content
      editor.setValue(state.editedManifest.value)

      // Extract original identity for classification
      const initialValidation = validateYamlSyntax(state.cleanSnapshot.value)
      if (initialValidation.valid && initialValidation.documents[0]?.identity) {
        validation.setOriginalIdentity(initialValidation.documents[0].identity)
      } else {
        validation.setOriginalIdentity(null)
      }

      // Trigger initial validation for UI indicator
      validation.setValidationResult(validateYamlSyntax(state.editedManifest.value))
      // NOTE: updateMarkers() called in onMounted after createEditor()
    } catch (err: unknown) {
      const message = err instanceof Error ? err.message : 'Failed to load manifest'
      state.loadError.value = message
      showError('Failed to load YAML', message)
    } finally {
      state.loading.value = false
    }
  }

  /**
   * Content-based conflict detection.
   * Compares current clean manifest from server against saved cleanSnapshot.
   */
  async function checkForConflict(): Promise<boolean> {
    try {
      if (!client.getManifest) return false
      const current = await client.getManifest(buildManifestRequest(true))
      return current.manifest !== state.cleanSnapshot.value
    } catch {
      return true // Resource deleted or unreachable = treat as conflict
    }
  }

  /**
   * Refresh clean snapshot after successful save/forceApply.
   */
  async function refreshCleanSnapshot(): Promise<void> {
    try {
      if (!client.getManifest) return
      const result = await client.getManifest(buildManifestRequest(true))
      state.cleanSnapshot.value = result.manifest
      state.resourceVersion.value = result.resourceVersion
    } catch {
      // Non-critical: next save will detect conflict if needed
    }
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Save Operations
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Save manifest (for edit mode, not createMode).
   */
  async function saveManifest(): Promise<void> {
    const propsValue = toValue(props)

    // Guard: saveManifest is for edit mode only
    if (!propsValue.resource) {
      showError('Cannot save', 'No resource specified (use deployManifest for createMode)')
      return
    }

    // [1] Validate YAML syntax
    const validationResult = validateYamlSyntax(state.editedManifest.value)
    if (!validationResult.valid) {
      showError('Cannot save', 'Fix YAML syntax errors first')
      return
    }

    // [2] Classify documents
    const originalIdentity = validation.originalIdentity.value
    if (!originalIdentity) {
      showError('Cannot save', 'Original resource identity unknown')
      return
    }
    const classification = classifyDocuments(validationResult.documents, originalIdentity)

    // [3] Show warnings if needed
    if (classification.hasIdentityChanges || classification.hasNewResources) {
      const proceed = await showClassificationWarnings(classification)
      if (!proceed) return
    }

    // [4] Conflict check (only for EDIT documents)
    if (classification.editCount > 0) {
      const hasConflict = await checkForConflict()
      if (hasConflict) {
        state.showConflictDialog.value = true
        warning('Conflict detected', 'Resource was modified while you were editing')
        return
      }
    }

    // Single existing resource → UPDATE (optimistic-lock PUT); else SSA.
    const isSingleExistingEdit =
      classification.documents.length === 1 &&
      classification.editCount === 1 &&
      classification.createCount === 0 &&
      !classification.hasIdentityChanges
    const applyMode: ApplyMode = isSingleExistingEdit ? 'UPDATE' : 'SERVER_SIDE_APPLY'

    // Inject the captured resourceVersion for optimistic locking on the UPDATE
    // path. resourceVersion already lives in state (captured at load) — no new fetch.
    const manifestForApply =
      applyMode === 'UPDATE'
        ? injectResourceVersion(state.editedManifest.value, state.resourceVersion.value)
        : state.editedManifest.value

    // [5] Dry-run validation
    state.saving.value = true
    try {
      if (!client.applyManifest) {
        throw new Error('applyManifest not supported by this adapter')
      }

      const dryRunResult = await client.applyManifest({
        clusterId: propsValue.resource.clusterId,
        manifest: manifestForApply,
        dryRun: true,
        mode: applyMode, // dry-run validates the ACTUAL path
        force: false, // surface conflicts honestly
      })

      // Field-ownership conflicts (SSA only) are not errors: the confirm dialog
      // lists them under its Force apply checkbox. Apply Anyway skips the rest
      // and never forces.
      const { realFailures, conflicts } = partitionDryRunFailures(dryRunResult, new Set())
      const allFailedCount = (dryRunResult.results ?? []).filter((r) => r.status === 'FAILED').length
      const genericFailure = !dryRunResult.success && allFailedCount === 0
      if (realFailures.length > 0 || genericFailure) {
        const applyAnyway = await deployValidation.showDeployDryRunErrors(dryRunResult, 'Apply Anyway', realFailures)
        if (!applyAnyway) return
      }

      const shownWarnings = applyWarnings(dryRunResult.results)

      // [6] User confirmation. The "Force apply" checkbox only makes sense for the SSA
      // path (force-conflicts). UPDATE (PUT) has no force semantics — Scout ignores the
      // flag — so a single-existing-resource edit shows a plain confirm with no
      // misleading toggle; the SSA sub-cases (multi-doc / create / identity change) keep
      // the checkbox, defaulted OFF (force is an explicit opt-in).
      const confirmOptions = {
        title: 'Apply changes?',
        message: buildApplyMessage(classification),
        resourceNames: classification.documents.map((d) =>
          d.identity ? `${d.identity.kind}/${d.identity.name}` : `Document ${d.index + 1}`
        ),
        notes: buildConflictLines(conflicts),
        clusterWarnings: confirmWarningLines(shownWarnings),
        confirmLabel: 'Apply',
        danger: false,
      }

      let confirmResult: ConfirmResult
      let forceChecked = false
      if (applyMode === 'SERVER_SIDE_APPLY') {
        const res = await dialogStore.confirmWithCheckbox({
          ...confirmOptions,
          checkbox: {
            label: 'Force apply (resolve field ownership conflicts)',
            defaultChecked: false,
            id: 'force-apply',
          },
        })
        confirmResult = res.result
        forceChecked = res.checkboxValue
      } else {
        confirmResult = await dialogStore.confirm(confirmOptions)
      }

      if (confirmResult !== 'confirm') return

      // [7] Apply — force only when the person checked it, which only the SSA
      // branch offers; UPDATE (PUT) ignores it server-side anyway.
      const result = await client.applyManifest({
        clusterId: propsValue.resource.clusterId,
        manifest: manifestForApply,
        dryRun: false,
        mode: applyMode, // identical mode to the dry-run
        force: applyMode === 'UPDATE' ? false : forceChecked,
      })

      await handleApplyResult(result)
      // What the write drew beyond the confirmation's warnings. A conflict
      // opened by handleApplyResult holds the notice until it is resolved.
      warningsNotice.noticeUnseen({
        clusterId: propsValue.resource.clusterId,
        title: APPLY_WARNED_TITLE,
        before: shownWarnings,
        after: applyWarnings(result.results),
      })
    } catch (err: unknown) {
      // Route a thrown gRPC error by structured code (dual-transport).
      const cls = classifyGrpcError(err)
      if (cls.isConflict) {
        // Aborted = stale resourceVersion → reuse the existing conflict dialog machinery.
        state.showConflictDialog.value = true
        warning('Resource changed on server', cls.friendlyMessage)
      } else {
        showError('Apply failed', cls.friendlyMessage)
      }
    } finally {
      state.saving.value = false
    }
  }

  /**
   * Inject `metadata.resourceVersion` into a single-document manifest for the
   * UPDATE (optimistic-lock) path. The predicate guarantees a single document here, so a
   * parse/stringify round-trip (manifestYaml: as Scout reads it) is safe. If the value is empty or the manifest is not
   * a mapping, the manifest is returned unchanged (the server then rejects a missing RV).
   */
  function injectResourceVersion(manifest: string, resourceVersion: string): string {
    if (!resourceVersion) return manifest
    try {
      const doc = parseManifest(manifest) as Record<string, unknown> | null
      if (!doc || typeof doc !== 'object') return manifest
      const metadata = (doc.metadata as Record<string, unknown> | undefined) ?? {}
      metadata.resourceVersion = resourceVersion
      doc.metadata = metadata
      return stringifyManifest(doc)
    } catch {
      return manifest
    }
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Conflict Resolution
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Reload manifest and discard local changes.
   */
  async function reloadAndDiscard(): Promise<void> {
    state.showConflictDialog.value = false
    state.conflictDetails.value = [] // clear surfaced conflicts on resolve
    await loadManifest()
  }

  /**
   * Force apply (overwrite server version).
   */
  async function forceApply(): Promise<void> {
    const propsValue = toValue(props)
    state.showConflictDialog.value = false
    state.conflictDetails.value = [] // clear surfaced conflicts on resolve
    state.saving.value = true

    try {
      if (!client.applyManifest) {
        throw new Error('applyManifest not supported by this adapter')
      }

      const result = await client.applyManifest({
        clusterId: propsValue.resource!.clusterId,
        manifest: state.editedManifest.value,
        force: true,
      })
      // No dry-run before a force apply: every warning of the write is new.
      warningsNotice.noticeUnseen({
        clusterId: propsValue.resource!.clusterId,
        title: APPLY_WARNED_TITLE,
        after: applyWarnings(result.results),
      })

      if (result.success) {
        state.resourceVersion.value = result.resourceVersion ?? state.resourceVersion.value
        state.originalManifest.value = state.editedManifest.value
        // UNCHANGED is not a change — report an honest neutral state,
        // not a fake "Resource updated" success (no-fake-results constraint).
        // The notifier in scope exposes success/warning/showError (no info), so the
        // neutral channel is warning() with neutral copy.
        if (result.status === 'UNCHANGED') {
          warning('No changes', 'Resource already matches the applied manifest')
        } else {
          success('Resource updated (forced)')
        }
        onSaved()
        await refreshCleanSnapshot()
      } else {
        showError('Force apply failed', result.message)
      }
    } catch (err: unknown) {
      const message = err instanceof Error ? err.message : 'Unknown error'
      showError('Force apply failed', message)
    } finally {
      state.saving.value = false
    }
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // View Mode Toggle
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Switch between Full and Clean view modes.
   */
  async function toggleViewMode(newMode: 'full' | 'clean'): Promise<void> {
    const propsValue = toValue(props)
    if (newMode === state.viewMode.value) return

    if (state.hasUnsavedChanges.value) {
      const confirmResult = await dialogStore.confirm({
        title: 'Discard unsaved changes?',
        message: 'Switching view mode will reload the manifest. Your changes will be lost.',
        resourceNames: [propsValue.resource!.name],
        confirmLabel: 'Discard & Switch',
        danger: true,
      })
      if (confirmResult !== 'confirm') return
    }

    try {
      if (!client.getManifest) throw new Error('getManifest not supported')

      state.viewMode.value = newMode
      const isClean = newMode === 'clean'

      if (isClean) {
        const result = await client.getManifest(buildManifestRequest(true))
        state.originalManifest.value = result.manifest
        state.editedManifest.value = result.manifest
        state.resourceVersion.value = result.resourceVersion
        state.cleanSnapshot.value = result.manifest
      } else {
        const [displayResult, cleanResult] = await Promise.all([
          client.getManifest(buildManifestRequest(false)),
          client.getManifest(buildManifestRequest(true)),
        ])
        state.originalManifest.value = displayResult.manifest
        state.editedManifest.value = displayResult.manifest
        state.resourceVersion.value = displayResult.resourceVersion
        state.cleanSnapshot.value = cleanResult.manifest
      }

      // Update editor directly (without destroying container)
      if (editor.showDiff.value) {
        // Exit diff mode since there are no unsaved changes after reload
        editor.toggleDiff()
      } else {
        editor.setValue(state.editedManifest.value)
      }
    } catch (err: unknown) {
      const message = err instanceof Error ? err.message : 'Unknown error'
      showError('Failed to switch view mode', message)
    }
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Dialog Helpers (internal)
  // ═══════════════════════════════════════════════════════════════════════════

  async function showClassificationWarnings(classification: ClassificationResult): Promise<boolean> {
    const warnings: string[] = []

    if (classification.hasIdentityChanges) {
      const changed = classification.documents.find((d) => d.action === 'IDENTITY_CHANGED')
      if (changed?.originalIdentity && changed.identity) {
        warnings.push(
          `Resource identity changed:\n` +
            `  From: ${changed.originalIdentity.kind}/${changed.originalIdentity.namespace || 'cluster'}/${changed.originalIdentity.name}\n` +
            `  To: ${changed.identity.kind}/${changed.identity.namespace || 'cluster'}/${changed.identity.name}\n\n` +
            `This will CREATE a new resource. Original will remain unchanged.`
        )
      }
    }

    if (classification.createCount > 0) {
      const creates = classification.documents.filter((d) => d.action === 'CREATE')
      warnings.push(`Will create ${creates.length} new resource(s)`)
    }

    const resourceNames = classification.documents
      .filter((d) => d.identity)
      .map((d) => d.identity!.name)

    const result = await dialogStore.confirm({
      title: 'Review Changes',
      message: warnings.join('\n\n'),
      resourceNames,
      confirmLabel: 'Continue',
      danger: classification.hasIdentityChanges,
    })
    return result === 'confirm'
  }


  function buildApplyMessage(classification: ClassificationResult): string {
    const parts: string[] = []
    if (classification.editCount > 0) {
      parts.push(`Update ${classification.editCount} resource(s)`)
    }
    if (classification.createCount > 0) {
      parts.push(`Create ${classification.createCount} new resource(s)`)
    }
    return parts.join(', ') + '.'
  }

  async function handleApplyResult(result: ApplyManifestResponse): Promise<void> {
    if (result.success) {
      state.resourceVersion.value = result.resourceVersion ?? state.resourceVersion.value
      state.originalManifest.value = state.editedManifest.value

      if (result.total && result.total > 1) {
        success('Applied', `${result.successful}/${result.total} resources applied`)
      } else if (result.status === 'UNCHANGED') {
        // no diff applied — honest neutral state, not a fake success.
        warning('No changes', 'Resource already matches the edited manifest')
      } else {
        success('Resource updated')
      }

      onSaved()
      await refreshCleanSnapshot()
    } else {
      // route on STRUCTURED conflicts[], not a string match.
      const conflictGroups = groupConflictsByDocument(result)
      if (conflictGroups.length > 0) {
        state.conflictDetails.value = conflictGroups
        state.showConflictDialog.value = true
        warning(
          'Field ownership conflict',
          `${conflictGroups.length} resource(s) have fields owned by another manager`
        )
      } else {
        showError('Apply failed', result.message)
      }
    }
  }

  /**
   * Group returned field-ownership conflicts per document for the conflict
   * dialog. Reads per-doc `results[].conflicts` (multi-doc deploy/macro) and falls back to
   * the aggregate `conflicts[]` (single-doc edit path). Empty manager → "another controller"
   * — never blank, never block on empty.
   */
  function groupConflictsByDocument(result: ApplyManifestResponse): ConflictGroup[] {
    const groups: ConflictGroup[] = []
    for (const r of result.results ?? []) {
      if (r.conflicts && r.conflicts.length > 0) {
        groups.push({
          resource: `${r.kind}/${r.name}`,
          fields: r.conflicts.map((c) => ({
            fieldPath: c.fieldPath,
            manager: c.manager || 'another controller',
          })),
        })
      }
    }
    // Aggregate conflicts with no per-doc attribution (single-doc edit path).
    if (groups.length === 0 && (result.conflicts?.length ?? 0) > 0) {
      groups.push({
        resource: 'this resource',
        fields: result.conflicts!.map((c) => ({
          fieldPath: c.fieldPath,
          manager: c.manager || 'another controller',
        })),
      })
    }
    return groups
  }

  /**
   * The session's groups changed: the shown manifest was read
   * under the old ones, so re-read it. Not for a new manifest (create mode) and
   * not over unsaved edits — applying them goes out under the current identity
   * anyway, and losing them silently would be worse than a stale view.
   */
  function reloadForIdentity(): void {
    const propsValue = toValue(props)
    if (propsValue.createMode || !propsValue.resource || state.hasUnsavedChanges.value) return
    void loadManifest()
  }

  return {
    loadManifest,
    saveManifest,
    checkForConflict,
    refreshCleanSnapshot,
    reloadAndDiscard,
    forceApply,
    toggleViewMode,
    reloadForIdentity,
  }
}
