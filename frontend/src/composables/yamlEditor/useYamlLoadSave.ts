/**
 * useYamlLoadSave.ts — Load, save, and conflict resolution operations for YamlEditor.
 *
 * Handles:
 * - Load manifest (full/clean modes)
 * - Save manifest with conflict detection, classification, and dry-run; the
 *   confirmation shows the API server's warnings of the dry-run, and the
 *   warnings the write drew beyond them follow as a notice
 *   (useApplyWarningsNotice)
 * - Conflict resolution (reload/overwrite — its notice has every warning of
 *   the write, there was no dry-run); notices are held while the conflict
 *   dialog is open
 * - View mode toggle (full/clean)
 *
 * Extracted from useYamlOperations.ts as part of large file refactoring.
 */
import { getCurrentScope, onScopeDispose, toValue, watch } from 'vue'
import { parseManifest, sameManifest, stringifyManifest } from '@/lib/manifestYaml'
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
import type { ApplyManifestResponse, ApplyMode, ConfirmedPreview, ResourceApplyResult } from '@/services/adapters/types-actions'
import { APPLY_WARNED_TITLE, applyWarnings, confirmWarningLines } from '@/lib/applyWarnings'
import {
  confirmedPreviews, deployPreviewView, olderHubNote, ownerName, removesFields, withChangedValues,
} from '@/lib/deployPreview'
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

/** The object as the cluster has it: the text of a view, its version, and the clean text for conflict checks. */
interface ReadObject {
  text: string
  resourceVersion: string
  clean: string
}

/**
 * What a text to be written was made over: the clean text of the object, its
 * version and the view. Taken with the text and never read anew: the editor may
 * show something else by the time of the write.
 */
interface SeenObject {
  manifest: string
  resourceVersion: string
  /** The text is of the Clean view: it lacks what that view hides. */
  fromExport: boolean
}

/** How many times one write is tried over versions that differ only in hidden fields. */
const REPLACE_ATTEMPTS = 3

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

  async function readObject(viewMode: 'full' | 'clean'): Promise<ReadObject> {
    if (!client.getManifest) {
      throw new Error('getManifest not supported by this adapter')
    }
    if (viewMode === 'clean') {
      const { manifest, resourceVersion } = await client.getManifest(buildManifestRequest(true))
      return { text: manifest, resourceVersion, clean: manifest }
    }
    const [display, clean] = await Promise.all([
      client.getManifest(buildManifestRequest(false)),
      client.getManifest(buildManifestRequest(true)),
    ])
    return { text: display.manifest, resourceVersion: display.resourceVersion, clean: clean.manifest }
  }

  function takeObject(read: ReadObject): void {
    state.originalManifest.value = read.text
    state.editedManifest.value = read.text
    state.resourceVersion.value = read.resourceVersion
    state.cleanSnapshot.value = read.clean
  }

  /**
   * Load manifest from server.
   */
  async function loadManifest(): Promise<void> {
    state.loading.value = true
    state.loadError.value = null

    try {
      takeObject(await readObject(state.viewMode.value))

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
   * Throws when it cannot be read: a deleted object or a cluster out of reach
   * is no edit by someone else (objectFailure).
   */
  async function checkForConflict(): Promise<boolean> {
    if (!client.getManifest) return false
    const current = await client.getManifest(buildManifestRequest(true))
    if (current.manifest !== state.cleanSnapshot.value) return true
    // A newer version differs only in what the Clean view hides (the status, as
    // a rule), and a write from that view keeps it: the text is of that version
    // too. The Full view shows those fields, and would write the old ones.
    if (state.viewMode.value === 'clean') state.resourceVersion.value = current.resourceVersion
    return false
  }

  /**
   * Replaces the edited object as a whole with text (UPDATE) over the version in
   * seen. From the Clean view a conflict is one only when what that view shows
   * has changed: a new status alone gives a new version, and the write is
   * repeated over it. Any other conflict is thrown, nothing written.
   */
  async function replaceObject(text: string, seen: SeenObject, dryRun: boolean): Promise<ApplyManifestResponse> {
    if (!client.applyManifest || !client.getManifest) {
      throw new Error('applyManifest not supported by this adapter')
    }
    const { fromExport } = seen
    let version = seen.resourceVersion
    for (let attempt = 1; ; attempt++) {
      try {
        return await client.applyManifest({
          clusterId: toValue(props).resource!.clusterId,
          manifest: injectResourceVersion(text, version),
          dryRun,
          mode: 'UPDATE',
          force: false,
          fromExport,
        })
      } catch (err: unknown) {
        if (!fromExport || attempt === REPLACE_ATTEMPTS || !classifyGrpcError(err).isConflict) throw err
        const current = await client.getManifest(buildManifestRequest(true))
        if (current.manifest !== seen.manifest) throw err
        version = current.resourceVersion
      }
    }
  }

  /**
   * Several documents (or a renamed object): each by a server-side apply that
   * removes what we wrote before and the text no longer has.
   */
  async function applyDocuments(
    text: string,
    fromExport: boolean,
    how: { dryRun: boolean; force: boolean; confirmed?: ConfirmedPreview[] },
  ): Promise<ApplyManifestResponse> {
    if (!client.applyManifest) {
      throw new Error('applyManifest not supported by this adapter')
    }
    return client.applyManifest({
      clusterId: toValue(props).resource!.clusterId,
      manifest: text,
      mode: 'SERVER_SIDE_APPLY',
      fromExport,
      removeMissing: true,
      ...how,
    })
  }

  /**
   * Overwrites with several documents: what they no longer have is shown and
   * agreed to first, as for a deploy. undefined: the person said no.
   */
  async function overwriteDocuments(text: string, fromExport: boolean): Promise<ApplyManifestResponse | undefined> {
    const preview = await applyDocuments(text, fromExport, { dryRun: true, force: true })
    const results = preview.results ?? []
    const deployPreview = deployPreviewView(results)
    const notes = olderHubNote(results)
    if (removesFields(deployPreview) || notes.length > 0) {
      const agreed = await dialogStore.confirm({
        title: 'Overwrite with my changes?',
        message: notes.length > 0 ? '' : 'Fields your text no longer has leave the cluster.',
        resourceNames: results.map((r) => `${r.kind}/${r.name}`),
        notes,
        deployPreview,
        confirmLabel: 'Overwrite',
        danger: true,
      })
      if (agreed !== 'confirm') return undefined
    }
    return applyDocuments(text, fromExport, { dryRun: false, force: true, confirmed: confirmedPreviews(results) })
  }

  /**
   * Why the object could not be read or replaced, in plain words. "Not found"
   * may also be of the cluster or the kind: the API server names the object.
   */
  function objectFailure(err: unknown): string {
    const { code, friendlyMessage } = classifyGrpcError(err)
    const name = toValue(props).resource?.name
    return code === 'not_found' && friendlyMessage.includes(`"${name}" not found`)
      ? 'This object no longer exists in the cluster. Your text is still in the editor.'
      : friendlyMessage
  }

  /**
   * Some documents of an apply were not written: names them and why. The
   * editor keeps its text as unsaved. A document whose object changed in the
   * cluster, or whose fields others own, opens the conflict dialog instead.
   * When the edited object itself was written, the next save is over what it is
   * now: our own write is no conflict.
   */
  async function reportNotWritten(title: string, result: ApplyManifestResponse, sent: string): Promise<void> {
    const failed = (result.results ?? []).filter((r) => r.status === 'FAILED')
    const conflictGroups = groupConflictsByDocument(result)
    if (conflictGroups.length > 0) {
      state.conflictDetails.value = conflictGroups
      state.showConflictDialog.value = true
      warning(
        'Field ownership conflict',
        `${conflictGroups.length} resource(s) have fields owned by another manager`
      )
    } else if (failed.some((r) => r.reason === 'Conflict')) {
      state.showConflictDialog.value = true
      warning('Resource changed on server', failed.map((r) => `${r.kind}/${r.name}`).join(', '))
    } else {
      const total = result.total ?? 1
      const causes = failed.map((r) => `${r.kind}/${r.name}: ${r.errorMessage || 'not applied'}`)
      showError(title, total > 1 && causes.length > 0
        ? `${causes.length} of ${total} resources not applied. ${causes.join('; ')}`
        : result.message)
    }
    const edited = validation.originalIdentity.value
    const editedWritten = (result.results ?? []).some((r) =>
      r.status !== 'FAILED' && r.kind === edited?.kind && r.name === edited?.name && r.namespace === (edited?.namespace ?? ''))
    if (editedWritten) await showWritten(sent, false)
  }

  /** One document, the edited object itself: written as a whole (UPDATE); all else by server-side apply. */
  function isSingleExistingEdit(classification: ClassificationResult): boolean {
    return classification.documents.length === 1 &&
      classification.editCount === 1 &&
      classification.createCount === 0 &&
      !classification.hasIdentityChanges
  }

  /**
   * After a write: the editor shows the object as the cluster has it now.
   * Others may have changed it since (a finalizer, a default, a webhook), and
   * the next save of the old text would delete that without a word. sent is the
   * text that was written; alone: it was the edited object alone, not several
   * documents, which stay in the editor.
   */
  async function showWritten(sent: string, alone: boolean): Promise<void> {
    try {
      const now = await readObject(state.viewMode.value)
      if (alone && state.editedManifest.value === sent) {
        takeObject(now)
        if (now.text !== sent) editor.replaceValue(now.text)
      } else if (!alone || sameManifest(sent, now.clean)) {
        state.cleanSnapshot.value = now.clean
        state.resourceVersion.value = now.resourceVersion
      }
      // Else the person typed on, and the object is not what was sent: the old
      // snapshot stays, and the next save asks.
    } catch {
      // Non-critical: next save will detect conflict if needed
    }
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Save Operations
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * One write at a time, from its first check to the reading of what it made: a
   * second one would meet the first as someone else's change.
   */
  async function whileSaving(write: () => Promise<void>): Promise<void> {
    if (state.saving.value) return
    state.saving.value = true
    try {
      await write()
    } finally {
      state.saving.value = false
    }
  }

  /**
   * Save manifest (for edit mode, not createMode).
   */
  function saveManifest(): Promise<void> {
    return whileSaving(saveEdited)
  }

  async function saveEdited(): Promise<void> {
    const propsValue = toValue(props)
    const sent = state.editedManifest.value

    // Guard: saveManifest is for edit mode only
    if (!propsValue.resource) {
      showError('Cannot save', 'No resource specified (use deployManifest for createMode)')
      return
    }

    // [1] Validate YAML syntax
    const validationResult = validateYamlSyntax(sent)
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
      let hasConflict: boolean
      try {
        hasConflict = await checkForConflict()
      } catch (err: unknown) {
        showError('Cannot save', objectFailure(err))
        return
      }
      if (hasConflict) {
        state.showConflictDialog.value = true
        warning('Conflict detected', 'Resource was modified while you were editing')
        return
      }
    }

    // Single existing resource → UPDATE (optimistic-lock PUT); else SSA.
    const applyMode: ApplyMode = isSingleExistingEdit(classification) ? 'UPDATE' : 'SERVER_SIDE_APPLY'
    const clusterId = propsValue.resource.clusterId
    const seen: SeenObject = {
      manifest: state.cleanSnapshot.value,
      resourceVersion: state.resourceVersion.value,
      fromExport: state.viewMode.value === 'clean',
    }

    // One path for the dry-run and the write: the dry-run validates the ACTUAL one.
    async function write(dryRun: boolean, force: boolean, confirmed?: ConfirmedPreview[]): Promise<ApplyManifestResponse> {
      if (applyMode === 'UPDATE') return replaceObject(sent, seen, dryRun)
      return applyDocuments(sent, seen.fromExport, { dryRun, force, confirmed })
    }

    // [5] Dry-run validation
    try {
      const dryRunResult = await write(true, false) // no force: surface conflicts honestly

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

      const dryRunResults = dryRunResult.results ?? []
      const dryRunWarnings = applyWarnings(dryRunResults)
      // Of several documents; one object is replaced by exactly the text shown
      const byApply = applyMode === 'SERVER_SIDE_APPLY'
      const deployPreview = byApply ? deployPreviewView(dryRunResults) : undefined

      // [6] User confirmation. The "Force apply" checkbox only makes sense for the SSA
      // path (force-conflicts). UPDATE (PUT) has no force semantics — Scout ignores the
      // flag — so a single-existing-resource edit shows a plain confirm with no
      // misleading toggle; the SSA sub-cases (multi-doc / create / identity change) keep
      // the checkbox, defaulted OFF (force is an explicit opt-in).
      const confirmOptions = {
        title: 'Apply changes?',
        message: buildApplyMessage(classification, dryRunResults),
        resourceNames: classification.documents.map((d) =>
          d.identity ? `${d.identity.kind}/${d.identity.name}` : `Document ${d.index + 1}`
        ),
        notes: [...buildConflictLines(conflicts), ...(byApply ? olderHubNote(dryRunResults) : [])],
        deployPreview,
        clusterWarnings: confirmWarningLines(dryRunWarnings),
        confirmLabel: 'Apply',
        danger: removesFields(deployPreview),
      }

      let confirmResult: ConfirmResult
      let forceChecked = false
      if (byApply) {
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
      // branch offers.
      const result = await write(false, forceChecked, confirmedPreviews(dryRunResults))

      await handleApplyResult(result, sent, applyMode === 'UPDATE')
      // What the write drew beyond the confirmation's warnings. A conflict
      // opened by handleApplyResult holds the notice until it is resolved.
      warningsNotice.noticeUnseen({
        clusterId,
        title: APPLY_WARNED_TITLE,
        before: withChangedValues(dryRunWarnings, dryRunResults),
        after: withChangedValues(applyWarnings(result.results), result.results),
      })
    } catch (err: unknown) {
      // Route a thrown gRPC error by structured code (dual-transport).
      const cls = classifyGrpcError(err)
      if (cls.isConflict) {
        // Aborted = stale resourceVersion → reuse the existing conflict dialog machinery.
        state.showConflictDialog.value = true
        warning('Conflict detected', 'The object changed in the cluster while you were editing. Nothing was written.')
      } else {
        showError('Apply failed', objectFailure(err))
      }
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
      const doc = parseManifest(manifest, { exactIntegers: true }) as Record<string, unknown> | null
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
    // The reload made a new editor, and the focus left with the old one.
    editor.focus()
  }

  /** Whether text is the edited object alone (isSingleExistingEdit). */
  function isTheObjectAlone(text: string): boolean {
    const identity = validation.originalIdentity.value
    const { valid, documents } = validateYamlSyntax(text)
    return valid && !!identity && isSingleExistingEdit(classifyDocuments(documents, identity))
  }

  /**
   * "Overwrite with my changes": the object becomes the editor's text. One
   * object is replaced as a whole, over the version the cluster has now: a
   * server-side apply, forced or not, leaves the removed lines other managers
   * own. Several documents go by a forced server-side apply (overwriteDocuments).
   */
  function forceApply(): Promise<void> {
    return whileSaving(overwrite)
  }

  async function overwrite(): Promise<void> {
    const clusterId = toValue(props).resource!.clusterId
    const sent = state.editedManifest.value
    const alone = isTheObjectAlone(sent)
    const fromExport = state.viewMode.value === 'clean'
    state.showConflictDialog.value = false
    state.conflictDetails.value = [] // clear surfaced conflicts on resolve

    try {
      if (!client.applyManifest || !client.getManifest) {
        throw new Error('applyManifest not supported by this adapter')
      }

      const result = alone
        ? await replaceObject(sent, { ...await client.getManifest(buildManifestRequest(true)), fromExport }, false)
        : await overwriteDocuments(sent, fromExport)
      if (!result) return
      // No warnings were shown before the write: every one of them is new.
      warningsNotice.noticeUnseen({
        clusterId,
        title: APPLY_WARNED_TITLE,
        after: withChangedValues(applyWarnings(result.results), result.results),
      })

      if (allWritten(result)) {
        state.resourceVersion.value = result.resourceVersion ?? state.resourceVersion.value
        state.originalManifest.value = sent
        // UNCHANGED is not a change — report an honest neutral state,
        // not a fake "Resource updated" success (no-fake-results constraint).
        // The notifier in scope exposes success/warning/showError (no info), so the
        // neutral channel is warning() with neutral copy.
        if (result.status === 'UNCHANGED') {
          warning('No changes', 'Resource already matches the applied manifest')
        } else if (alone) {
          success('Resource overwritten')
        } else {
          // Not "overwritten": an apply leaves the removed fields others own.
          success('Applied', `${result.total ?? 1} resources applied with force`)
        }
        await finishSaved(sent, alone)
      } else {
        await reportNotWritten('Overwrite failed', result, sent)
      }
    } catch (err: unknown) {
      if (classifyGrpcError(err).isConflict) {
        // Changed again between the read and the write: ask again.
        state.showConflictDialog.value = true
        warning('Conflict detected', 'The object changed again. Nothing was written.')
      } else {
        showError('Overwrite failed', objectFailure(err))
      }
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
    // Not during a write: what it reads afterwards is for the view it began in.
    if (newMode === state.viewMode.value || state.saving.value) return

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
      // The mode changes with the text, never before it: a save tells the hub
      // by the mode what the text lacks.
      const text = state.editedManifest.value
      const read = await readObject(newMode)
      if (state.editedManifest.value !== text || state.saving.value) {
        warning('View not switched', 'The text was edited or saved meanwhile. Try again.')
        return
      }
      state.viewMode.value = newMode
      takeObject(read)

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
      warnings.push(`${creates.length} more resource(s) will be applied besides the one you opened`)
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


  /** What the write does, as the dry-run found it: a document besides the edited one may be there already. */
  function buildApplyMessage(classification: ClassificationResult, results: ResourceApplyResult[]): string {
    const count = (action: ResourceApplyResult['action']) => results.filter((r) => r.action === action).length
    const known = results.length === classification.documents.length && results.every((r) => r.action)
    const creates = known ? count('CREATED') : classification.createCount
    const updates = known ? count('UPDATED') : classification.editCount
    const unchanged = known ? count('UNCHANGED') : 0
    const parts: string[] = []
    if (updates > 0) parts.push(`Update ${updates} resource(s)`)
    if (creates > 0) parts.push(`Create ${creates} new resource(s)`)
    if (unchanged > 0) parts.push(`${unchanged} unchanged`)
    return parts.join(', ') + '.'
  }

  /** sent and alone: as showWritten takes them. */
  async function handleApplyResult(result: ApplyManifestResponse, sent: string, alone: boolean): Promise<void> {
    if (allWritten(result)) {
      state.resourceVersion.value = result.resourceVersion ?? state.resourceVersion.value
      state.originalManifest.value = sent

      if (result.total && result.total > 1) {
        const unchanged = result.unchanged ? `, ${result.unchanged} unchanged` : ''
        success('Applied', `${result.successful ?? 0} resources applied${unchanged}`)
      } else if (result.status === 'UNCHANGED') {
        // no diff applied — honest neutral state, not a fake success.
        warning('No changes', 'Resource already matches the edited manifest')
      } else {
        success('Resource updated')
      }

      await finishSaved(sent, alone)
    } else {
      await reportNotWritten('Apply failed', result, sent)
    }
  }

  /** The panel closes its tab on onSaved: not while it holds text typed since the write began. */
  async function finishSaved(sent: string, alone: boolean): Promise<void> {
    if (state.editedManifest.value === sent) onSaved()
    await showWritten(sent, alone)
  }

  /** success also covers a partial one, where some documents failed. */
  function allWritten(result: ApplyManifestResponse): boolean {
    return result.success && !result.failed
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
            manager: ownerName(c.manager),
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
          manager: ownerName(c.manager),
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
    reloadAndDiscard,
    forceApply,
    toggleViewMode,
    reloadForIdentity,
  }
}
