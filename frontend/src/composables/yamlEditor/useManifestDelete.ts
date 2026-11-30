/**
 * useManifestDelete.ts — Reusable manifest-delete core.
 *
 * Extracted from useYamlDelete so both the YAML editor and the macro toolbar can
 * delete a manifest's resources through one code path. Handles the full flow:
 * parse manifest(s) → check existence on cluster → confirm → bulk delete with
 * progress tracking.
 *
 * Delete order: RBAC bindings go in a first pass of their own, the rest
 * in a second — bulk delete runs groups in parallel, and access must go first.
 * A binding counts as gone only on an explicit success or "not found" for it;
 * one that failed, got no status (a broken stream) or could not even be checked
 * keeps the ServiceAccounts it names, and their Namespaces, out of the second
 * pass (when the manifest carries them): deleting them would leave a binding
 * that anyone able to recreate the namespace and the ServiceAccount could
 * inherit (the Node debug pod's binding is cluster-admin). A pass with nothing
 * in it is skipped (executeDelete refuses an empty list).
 *
 * Several manifests: the macro removes the Node and the Shell set in one
 * go; with omitAbsentManifests a manifest none of whose resources exists stays
 * out of the dialog (a failed existence check does not count as existing).
 *
 * History recording is intentionally left to the caller via the onComplete
 * callback: the editor records to yamlEditorHistoryStore; macro deploy/undeploy
 * does not touch history. The caller also owns the `saving` busy flag (editor:
 * state.saving; macro: a private ref wrapped by its own executing guard).
 */
import type { Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useNotifications } from '@/composables/useNotifications'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { useContextStore } from '@/stores/contextStore'
import { useBulkAction } from '@/composables/useBulkAction'
import {
  extractResourceRefs,
  checkResourcesExist,
  buildResourceDisplayName,
  BINDING_RESOURCE_TYPES,
  type BindingSubject,
  type ResourceExistenceResult,
} from '@/features/resources/utils/yamlDelete'
import type { ResourceRef } from '@/composables/keyboard/types'
import type { BulkActionUpdate, JobSummary } from '@/services/adapters/types'

export interface ManifestDeleteOptions {
  /** Leave out of the dialog a manifest none of whose resources exists. */
  omitAbsentManifests?: boolean
  /** Do not warn "Nothing to delete": the caller decides (see nothingFound). */
  quietWhenNothing?: boolean
  /**
   * Passed to every delete. Scout puts a 30 s grace period on a delete that
   * names none, over the pod's own terminationGracePeriodSeconds — a pod whose
   * PID 1 ignores SIGTERM then lingers that long.
   */
  deleteParams?: { gracePeriodSeconds?: number; force?: boolean }
}

export interface ManifestDeleteOutcome {
  /** Existence was checked. False on an early exit (no valid resources, the check failed). */
  checked: boolean
  /** Checked, and none of the resources exists. */
  nothingFound: boolean
}

const NOT_CHECKED: ManifestDeleteOutcome = { checked: false, nothingFound: false }

const refKey = (r: ResourceRef) => `${r.resourceType}/${r.namespace ?? ''}/${r.name}`

/** Resources the second pass must keep because `binding` survived. */
function keptBy(subjects: BindingSubject[], candidates: ResourceRef[]): ResourceRef[] {
  const kept: ResourceRef[] = []
  for (const s of subjects) {
    if (s.kind !== 'ServiceAccount' || !s.namespace) continue
    for (const r of candidates) {
      const isSa = r.resourceType === 'serviceaccounts' && r.name === s.name && r.namespace === s.namespace
      const isNs = r.resourceType === 'namespaces' && r.name === s.namespace
      if (isSa || isNs) kept.push(r)
    }
  }
  return kept
}

export function useManifestDelete() {
  const client = useScoutClient()
  const { success, error: showError, warning } = useNotifications()
  const dialogStore = useActionDialogsStore()
  const discoveryStore = useDiscoveryStore()
  const contextStore = useContextStore()
  const bulkAction = useBulkAction()

  /**
   * Delete all resources defined in one or several manifests from the cluster.
   * Flow: parse → check existence → confirm → bulk delete (bindings first).
   *
   * @param manifests   Raw manifest YAML (single or multi-doc), or several
   * @param clusterId   Target cluster (caller guarantees non-empty)
   * @param saving      UI busy flag toggled across async phases
   * @param onComplete  Called after a delete round with the job summary and the
   *                    refs that were targeted (used by the editor for history)
   * @param options     See ManifestDeleteOptions
   */
  async function deleteManifestResources(
    manifests: string | string[],
    clusterId: string,
    saving: Ref<boolean>,
    onComplete?: (summary: JobSummary, deleted: ResourceRef[]) => void,
    options: ManifestDeleteOptions = {},
  ): Promise<ManifestDeleteOutcome> {
    const list = Array.isArray(manifests) ? manifests : [manifests]

    // [1] Extract ResourceRefs per manifest (validates YAML internally)
    const extracted = list.map((m) =>
      extractResourceRefs(m, clusterId, contextStore.namespace, (rt) => discoveryStore.isNamespaced(rt)),
    )
    const invalidDocuments = extracted.flatMap((e) => e.invalidDocuments)
    const allResources = extracted.flatMap((e) => e.resources)
    const subjectsByBinding = new Map(
      extracted.flatMap((e) => e.bindingSubjects).map((b) => [refKey(b.ref), b.subjects] as const),
    )

    // [2] Show warnings for invalid documents
    if (invalidDocuments.length > 0) {
      const reasons = invalidDocuments
        .slice(0, 3) // Limit to first 3
        .map((d) => `Document ${d.index + 1}: ${d.reason}`)
      if (invalidDocuments.length > 3) {
        reasons.push(`... and ${invalidDocuments.length - 3} more`)
      }
      warning('Some documents skipped', reasons.join('; '))
    }

    // [3] Check if any valid resources found
    if (allResources.length === 0) {
      if (invalidDocuments.length > 0) {
        showError('No valid resources', invalidDocuments[0].reason)
      } else {
        showError('Cannot delete', 'Manifest is empty or contains no Kubernetes resources')
      }
      return NOT_CHECKED
    }

    // [4] Dry-run: check existence
    saving.value = true
    let existenceResults: ResourceExistenceResult[]
    try {
      if (!client.getResource) {
        throw new Error('getResource not supported')
      }
      // Use arrow wrapper to preserve 'this' binding of adapter method
      existenceResults = await checkResourcesExist(
        allResources,
        (p) => client.getResource!(p),
      )
    } catch (err) {
      saving.value = false
      showError('Delete check failed', err instanceof Error ? err.message : 'Unknown error')
      return NOT_CHECKED
    }

    // [4.1] Drop manifests none of whose resources exists (check errors do not count)
    if (options.omitAbsentManifests) {
      let offset = 0
      const shown: ResourceExistenceResult[] = []
      for (const e of extracted) {
        const part = existenceResults.slice(offset, offset + e.resources.length)
        offset += e.resources.length
        if (part.some((r) => r.exists)) shown.push(...part)
      }
      existenceResults = shown
    }

    // [5] Build confirmation
    const existing = existenceResults.filter((r) => r.exists)
    const missing = existenceResults.filter((r) => !r.exists && !r.error)
    const errors = existenceResults.filter((r) => r.error)

    if (existing.length === 0) {
      saving.value = false
      if (!options.quietWhenNothing) {
        warning('Nothing to delete', 'None of the resources exist')
      }
      return { checked: true, nothingFound: true }
    }

    // Build resource names for dialog
    const resourceNames: string[] = [
      ...existing.map((r) => `✓ ${buildResourceDisplayName(r.ref)}`),
      ...missing.map((r) => `⚠ ${buildResourceDisplayName(r.ref)} (not found)`),
      ...errors.map((r) => `⚠ ${buildResourceDisplayName(r.ref)} (${r.error})`),
    ]

    saving.value = false // Reset before confirmation dialog
    const confirmResult = await dialogStore.confirm({
      title: 'Delete resources?',
      message: `${existing.length} resource(s) will be deleted`,
      resourceNames,
      confirmLabel: 'Delete',
      danger: true,
    })

    if (confirmResult !== 'confirm') {
      return { checked: true, nothingFound: false }
    }

    // [6] Execute delete: bindings first, then the rest
    saving.value = true
    const toDelete = existing.map((r) => r.ref)
    const progressId = 'delete-manifest'
    const bindings = toDelete.filter((r) => BINDING_RESOURCE_TYPES.has(r.resourceType))
    const rest = toDelete.filter((r) => !BINDING_RESOURCE_TYPES.has(r.resourceType))
    // A binding that could not be checked may well exist: it is not deleted, and what it names stays.
    const uncheckedBindings = errors.map((r) => r.ref).filter((r) => BINDING_RESOURCE_TYPES.has(r.resourceType))

    try {
      dialogStore.startBulkProgress(
        progressId,
        'Deleting resources',
        toDelete.map((r) => buildResourceDisplayName(r)),
      )

      const summaries: JobSummary[] = []
      const goneBindings = new Set<string>()

      const progress = (pass: ResourceRef[], onTerminal?: (ref: ResourceRef, gone: boolean) => void) =>
        (update: BulkActionUpdate) => {
          if (!update.resourceName) return
          // The type tells a ServiceAccount from a Pod of the same name (the Shell set).
          const ref = pass.find(
            (r) => r.name === update.resourceName && (r.namespace || '') === update.resourceNamespace
              && (!update.resourceType || r.resourceType === update.resourceType),
          )
          if (!ref) return
          // Only update status for terminal states:
          // - success=true -> 'done'
          // - success=false && message -> 'error'
          // Skip PENDING/IN_PROGRESS updates (success=false, no message)
          if (update.success || update.message) {
            dialogStore.updateBulkNodeStatus(
              progressId,
              buildResourceDisplayName(ref),
              update.success ? 'done' : 'error',
              update.success ? undefined : update.message,
            )
            // Already gone counts as deleted.
            onTerminal?.(ref, update.success || update.message.toLowerCase().includes('not found'))
          }
        }

      if (bindings.length > 0) {
        summaries.push(await bulkAction.executeDelete(bindings, options.deleteParams, progress(bindings, (ref, gone) => {
          if (gone) goneBindings.add(refKey(ref))
        })))
      }

      // A binding not seen gone — failed, no status, or not checkable — keeps what it names.
      const survivors = [
        ...bindings.filter((b) => !goneBindings.has(refKey(b))).map((b) => ({ binding: b, why: 'could not be deleted' })),
        ...uncheckedBindings.map((b) => ({ binding: b, why: 'could not be checked' })),
      ]
      const kept = new Map<string, { ref: ResourceRef; binding: ResourceRef; why: string }>()
      for (const { binding, why } of survivors) {
        for (const ref of keptBy(subjectsByBinding.get(refKey(binding)) ?? [], rest)) {
          kept.set(refKey(ref), { ref, binding, why })
        }
      }
      for (const { ref, binding, why } of kept.values()) {
        dialogStore.updateBulkNodeStatus(
          progressId,
          buildResourceDisplayName(ref),
          'error',
          `kept: ${buildResourceDisplayName(binding)} ${why}`,
        )
      }

      const secondPass = rest.filter((r) => !kept.has(refKey(r)))
      if (secondPass.length > 0) {
        summaries.push(await bulkAction.executeDelete(secondPass, options.deleteParams, progress(secondPass)))
      }

      const successful = summaries.reduce((n, s) => n + s.successful, 0)
      const summary: JobSummary = {
        totalTargets: toDelete.length,
        successful,
        failed: toDelete.length - successful,
        failedTargets: [
          ...summaries.flatMap((s) => s.failedTargets ?? []),
          ...[...kept.values()].map(({ ref }) => buildResourceDisplayName(ref)),
        ],
        startedAt: summaries[0]?.startedAt ?? new Date(),
        completedAt: summaries[summaries.length - 1]?.completedAt ?? new Date(),
      }

      if (summary.failed === 0) {
        success(`Deleted ${summary.successful} resource(s)`)
      } else {
        warning(`Deleted ${summary.successful}/${summary.totalTargets}`, `${summary.failed} failed or kept`)
      }

      // History (or any post-delete bookkeeping) is the caller's concern.
      onComplete?.(summary, toDelete)
    } catch (err) {
      showError('Delete failed', err instanceof Error ? err.message : 'Unknown error')
    } finally {
      saving.value = false
      // Note: BulkProgressDialog closes via user action (Close button)
    }
    return { checked: true, nothingFound: false }
  }

  return { deleteManifestResources }
}
