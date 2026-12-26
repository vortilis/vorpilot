/**
 * useYamlDeploy.ts — Deploy manifest operation for YamlEditor (createMode).
 *
 * Handles the full deploy flow:
 * - Lists and JSON arrays expanded into one document per item
 * - YAML syntax validation
 * - Namespace warnings and injection
 * - Dry-run validation
 * - User confirmation with force apply checkbox, what the file no longer has
 *   and the cluster therefore loses (lib/deployPreview.ts), and the API
 *   server's warnings of the dry-run
 * - Apply with partial success support
 * - A notice with the warnings the write drew beyond those
 *   (useApplyWarningsNotice)
 * - History recording
 *
 * Built-in templates: when the active template is one of them, the
 * editor content is prepared as macro slot 1 prepares it and deployed through
 * the same flow (useBuiltinPodSet.runBuiltinDeploy: checks, recreation, the
 * RoleBinding refusal, the Shell advice); apply failures show in one dialog.
 * Other templates deploy as written, failures as toasts.
 *
 * Extracted from useYamlOperations.ts as part of large file refactoring.
 */
import { toValue } from 'vue'
import type { Ref, ComputedRef } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useNotifications } from '@/composables/useNotifications'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { useContextStore } from '@/stores/contextStore'
import { useYamlEditorHistoryStore } from '@/stores/yamlEditorHistoryStore'
import { useYamlTemplatesStore } from '@/stores/yamlTemplatesStore'
import { validateYamlSyntax, type ParsedDocument } from '@/features/resources/utils/yamlValidation'
import { injectNamespaceToManifest } from '@/features/resources/utils/yamlNamespace'
import { sortDocsByApplyPriority } from '@/features/resources/utils/yamlApplyOrder'
import { expandManifestLists } from '@/features/resources/utils/yamlListExpand'
import {
  applyFailureText,
  collectManifestNamespaces,
  collectManifestServiceAccounts,
  collectManifestKinds,
  partitionDryRunFailures,
  buildConfirmNotes,
} from '@/features/resources/utils/dryRunNamespace'
import {
  useBuiltinPodSet,
  forbiddenHintLine,
} from '@/features/resources/composables/useBuiltinPodSet'
import type { ApplyManifestResponse } from '@/services/adapters/types'
import { APPLY_WARNED_TITLE, applyWarnings, confirmWarningLines, type ApplyWarnings } from '@/lib/applyWarnings'
import { confirmedPreviews, deployPreviewView, olderHubNote, removesFields, withChangedValues } from '@/lib/deployPreview'
import { useApplyWarningsNotice } from '@/composables/useApplyWarningsNotice'
import type { YamlEditorProps, YamlEditorStateReturn } from './types'
import type { YamlTemplate } from '@/stores/yamlTemplatesStore'
import { useDeployValidation } from './useDeployValidation'

/**
 * Options for useYamlDeploy composable.
 */
interface YamlDeployOptions {
  props: () => YamlEditorProps
  state: YamlEditorStateReturn
  templates: { activeTemplateShortName: Ref<string | null>; activeTemplate: ComputedRef<YamlTemplate | null> }
  onDeployed: (resources: ParsedDocument[]) => void
}

/**
 * Deploy manifest composable for createMode.
 */
export function useYamlDeploy(options: YamlDeployOptions) {
  const { props, state, templates, onDeployed } = options

  const client = useScoutClient()
  const { success, error: showError } = useNotifications()
  const dialogStore = useActionDialogsStore()
  const discoveryStore = useDiscoveryStore()
  const contextStore = useContextStore()
  const historyStore = useYamlEditorHistoryStore()
  const templatesStore = useYamlTemplatesStore()
  const deployValidation = useDeployValidation()
  const podSet = useBuiltinPodSet()
  const warningsNotice = useApplyWarningsNotice()

  /**
   * Deploy manifest in createMode.
   */
  async function deployManifest(): Promise<void> {
    const propsValue = toValue(props)

    // Guard: deployManifest is for createMode only
    const targetClusterId = propsValue.clusterId
    if (!targetClusterId) {
      showError('Cannot deploy', 'No cluster ID specified')
      return
    }

    // [0] Built-in template: prepared as macro slot 1 prepares it
    const activeName = templates.activeTemplateShortName.value
    const builtinMode = activeName ? templatesStore.getBuiltinMode(activeName) : null
    let content = state.editedManifest.value
    if (builtinMode) {
      const prepared = podSet.prepare(builtinMode, content)
      if (!prepared.ok) {
        podSet.warnSkipped(prepared.reason)
        return
      }
      content = prepared.manifest
    }

    // [0.5] A List or a JSON array deploys as its items, each a document
    content = expandManifestLists(content)

    // [1] Validate YAML syntax
    const validationResult = validateYamlSyntax(content)
    if (!validationResult.valid) {
      showError('Cannot deploy', 'Fix YAML syntax errors first')
      return
    }

    // [2] Filter documents with valid identity
    const validDocs = validationResult.documents.filter((d) => d.identity)
    if (validDocs.length === 0) {
      showError('Cannot deploy', 'No valid Kubernetes resources found')
      return
    }

    // [3] Namespace warnings (optional, non-blocking)
    const nsWarnings = deployValidation.checkNamespaceWarnings(validDocs)
    if (nsWarnings.length > 0) {
      const proceed = await deployValidation.showNamespaceWarnings(nsWarnings)
      if (!proceed) return
    }

    // [3.5] Inject namespace into manifest
    const manifestWithNs = injectNamespaceToManifest(
      content,
      contextStore.namespace,
      (rt) => discoveryStore.isNamespaced(rt)
    )

    // [3.6] Reorder by apply priority (Namespace/CRD/RBAC before dependents) so a
    // multi-doc manifest that creates a Namespace and places resources into it
    // succeeds on the first apply — Scout applies best-effort in manifest order.
    const manifestSorted = sortDocsByApplyPriority(manifestWithNs)
    const providedNamespaces = collectManifestNamespaces(validationResult.documents)

    // [4] Dry-run validation
    state.saving.value = true
    try {
      if (!client.applyManifest) {
        throw new Error('applyManifest not supported by this adapter')
      }

      let result: ApplyManifestResponse
      let hintShown = false
      // The API server's warnings the confirmation showed (lib/applyWarnings.ts)
      let shownWarnings: ApplyWarnings
      if (builtinMode) {
        // [4-7] Built-in: the flow shared with macro slot 1
        const outcome = await podSet.runBuiltinDeploy({
          mode: builtinMode,
          clusterId: targetClusterId,
          manifest: manifestSorted,
          providedNamespaces,
          confirm: {
            title: 'Deploy resources?',
            checkboxId: 'force-deploy',
            emptyMessage: () => `Apply ${validDocs.length} resource(s) to cluster`,
          },
        })
        if (outcome.status === 'stopped') return
        ;({ result, hintShown, shownWarnings } = outcome)
      } else {
        const dryRunResult = await client.applyManifest({
          clusterId: targetClusterId,
          manifest: manifestSorted,
          dryRun: true,
          force: false, // surface conflicts honestly; do not pre-resolve ownership
          removeMissing: true,
        })

        // Partition dry-run failures: drop false positives for namespaces and
        // ServiceAccounts this manifest itself creates (dry-run can't see them;
        // real apply creates them first via [3.6] ordering). Field-ownership
        // conflicts go to the confirm dialog. Genuine failures — and a generic
        // failure with no per-resource FAILED entries — still block; Deploy
        // Anyway skips them and never forces.
        const sortedDocs = validateYamlSyntax(manifestSorted).documents
        const providedServiceAccounts = collectManifestServiceAccounts(sortedDocs)
        const partition = partitionDryRunFailures(
          dryRunResult, providedNamespaces, providedServiceAccounts, collectManifestKinds(sortedDocs))
        const { realFailures } = partition
        const notes = buildConfirmNotes(partition)
        const allFailedCount = (dryRunResult.results ?? []).filter((r) => r.status === 'FAILED').length
        const genericFailure = !dryRunResult.success && allFailedCount === 0
        if (realFailures.length > 0 || genericFailure) {
          const deployAnyway = await deployValidation.showDeployDryRunErrors(dryRunResult, undefined, realFailures)
          if (!deployAnyway) return
        }

        // [5] Build confirmation message using action enum from dry-run
        const results = dryRunResult.results ?? []
        const created = results.filter((r) => r.action === 'CREATED').length
        const updated = results.filter((r) => r.action === 'UPDATED').length
        const unchanged = results.filter((r) => r.action === 'UNCHANGED').length

        const parts: string[] = []
        if (created > 0) parts.push(`${created} to create`)
        if (updated > 0) parts.push(`${updated} to update`)
        if (unchanged > 0) parts.push(`${unchanged} unchanged`)
        const detailMessage = parts.join(', ')
        const dryRunWarnings = applyWarnings(results)
        shownWarnings = withChangedValues(dryRunWarnings, results)
        const deployPreview = deployPreviewView(results)

        // [6] User confirmation with force apply checkbox
        const { result: confirmResult, checkboxValue: forceChecked } = await dialogStore.confirmWithCheckbox({
          title: 'Deploy resources?',
          message: detailMessage || `Apply ${validDocs.length} resource(s) to cluster`,
          resourceNames: results.map(
            (r) => `${r.kind}/${r.name} (${(r.action ?? 'unknown').toLowerCase()})`
          ),
          notes: [...notes, ...olderHubNote(results)],
          deployPreview,
          clusterWarnings: confirmWarningLines(dryRunWarnings),
          confirmLabel: 'Deploy',
          danger: updated > 0 || removesFields(deployPreview),
          checkbox: {
            label: 'Force apply (override conflicting field owners)',
            defaultChecked: false, // no silent ownership theft by default
            id: 'force-deploy',
          },
        })
        if (confirmResult !== 'confirm') return

        // [7] Apply — force only when the person checked it
        result = await client.applyManifest({
          clusterId: targetClusterId,
          manifest: manifestSorted,
          dryRun: false,
          force: forceChecked,
          removeMissing: true,
          confirmed: confirmedPreviews(results),
        })
      }

      // Handle apply result with proper partial success support
      const successCount = result.successful ?? 0
      const unchangedCount = result.unchanged ?? 0
      const failedCount = result.failed ?? 0
      const failedResources = result.results?.filter((r) => r.status === 'FAILED') ?? []

      // Show errors for failed resources: one dialog for a built-in (with the
      // Shell advice when not shown yet), a toast each otherwise
      if (builtinMode && failedResources.length > 0) {
        const hint = !hintShown ? forbiddenHintLine(builtinMode, failedResources) : undefined
        await podSet.showApplyFailures(result, hint)
      } else if (failedCount > 0 || failedResources.length > 0) {
        for (const r of failedResources) {
          showError(`${r.kind}/${r.name}`, applyFailureText(r))
        }
      }

      // What the write drew beyond the confirmation's warnings: documents the
      // dry-run deferred (a namespace this manifest creates), a changed cluster
      warningsNotice.noticeUnseen({
        clusterId: targetClusterId,
        title: APPLY_WARNED_TITLE,
        before: shownWarnings,
        after: withChangedValues(applyWarnings(result.results), result.results),
      })

      // Show success notification (keep manifest in editor for re-deploy)
      if (successCount > 0) {
        success(`Deployed ${successCount} resource(s)`)
        onDeployed(validDocs)

        // Record to history
        historyStore.addEntry({
          timestamp: Date.now(),
          templateId: templates.activeTemplateShortName.value ?? null,
          templateName: templates.activeTemplate.value?.shortName ?? null,
          action: 'deploy',
          result: 'success',
          message: failedCount > 0 ? `${failedCount} resource(s) failed` : undefined,
          resourceList: validDocs
            .filter((d) => d.identity)
            .map((d) => ({
              kind: d.identity!.kind,
              name: d.identity!.name,
              namespace: d.identity!.namespace || undefined,
            })),
          manifest: state.editedManifest.value,
        })
      } else if (unchangedCount > 0) {
        // All resources unchanged — still a success
        success(`No changes (${unchangedCount} resource(s) unchanged)`)
        onDeployed(validDocs)

        // Record to history (unchanged = success, no actual changes applied)
        historyStore.addEntry({
          timestamp: Date.now(),
          templateId: templates.activeTemplateShortName.value ?? null,
          templateName: templates.activeTemplate.value?.shortName ?? null,
          action: 'deploy',
          result: 'success',
          resourceList: validDocs
            .filter((d) => d.identity)
            .map((d) => ({
              kind: d.identity!.kind,
              name: d.identity!.name,
              namespace: d.identity!.namespace || undefined,
            })),
          manifest: state.editedManifest.value,
        })
      } else if (failedCount === 0 && failedResources.length === 0) {
        // Fallback for unexpected empty response
        showError('Deploy failed', result.message || 'Unknown error')
      }
    } catch (err: unknown) {
      const message = err instanceof Error ? err.message : 'Unknown error'
      showError('Deploy failed', message)

      // Record error to history
      historyStore.addEntry({
        timestamp: Date.now(),
        templateId: templates.activeTemplateShortName.value ?? null,
        templateName: templates.activeTemplate.value?.shortName ?? null,
        action: 'deploy',
        result: 'error',
        message,
        resourceList: [],
        manifest: state.editedManifest.value,
      })
    } finally {
      state.saving.value = false
    }
  }

  return {
    deployManifest,
  }
}
