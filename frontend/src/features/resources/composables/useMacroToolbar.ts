/**
 * useMacroToolbar.ts — Composable for macro toolbar actions.
 *
 * Provides:
 * - executeMacro() to deploy a template by macro number
 * - hasMacrosAssigned computed for grid visibility
 * - getMacroInfo/getMacroLabel for button state
 * - canExecute guard (clusterId required, not executing)
 *
 * Flow: validate YAML → dry-run → confirm → apply
 *
 * Macro 1 is the built-in slot: it deploys the built-in template of the
 * built-in mode — Node (debugPod: privileged, node access) or Shell (shellPod:
 * one namespace, no host access) — through useBuiltinPodSet: the Shell set is
 * named and namespaced first (and waits for a known identity and a namespace),
 * a Namespace still being deleted stops the deploy, a Pod that ended or cannot
 * be updated in place is recreated, a refused RoleBinding offers the pod
 * without access, and a Forbidden Node set gets the advice to try Shell mode.
 * Undeploy removes both sets, whatever the mode. Macros 2-9 deploy their
 * template as written.
 *
 * Every macro reads the per-resource results of the real apply: a partial
 * success reports success, and its failures must still be shown. The confirm
 * dialog shows what the template no longer has and the cluster therefore loses
 * (lib/deployPreview.ts) and the API server's warnings of the dry-run; those the
 * write drew beyond them follow as a notice (useApplyWarningsNotice), queued
 * after the failures dialog.
 */
import { ref, computed, toValue, type MaybeRefOrGetter, type ComputedRef, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useNotifications } from '@/composables/useNotifications'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import {
  useYamlTemplatesStore,
  DEFAULT_MACRO_NUMBER,
  type AllMacroNumbers,
  type BuiltinMode,
} from '@/stores/yamlTemplatesStore'
import { validateYamlSyntax } from '@/features/resources/utils/yamlValidation'
import { injectNamespaceToManifest } from '@/features/resources/utils/yamlNamespace'
import { injectNodeTargeting, hasNodeInjectableResources } from '@/features/resources/utils/yamlNodeInjection'
import { sortDocsByApplyPriority } from '@/features/resources/utils/yamlApplyOrder'
import { expandManifestLists } from '@/features/resources/utils/yamlListExpand'
import {
  collectManifestNamespaces,
  collectManifestServiceAccounts,
  collectManifestKinds,
  partitionDryRunFailures,
  buildConfirmNotes,
} from '@/features/resources/utils/dryRunNamespace'
import { useKeyboardLayer } from '@/composables/keyboard'
import { isMac } from '@/composables/usePlatform'
import { useContextStore } from '@/stores/contextStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
// Imported from the module, NOT from the '@/composables/yamlEditor' barrel. The
// barrel re-exports useMonacoEditor, which pulls lib/monacoWorker — and that
// module assigns self.MonacoEnvironment at top level, so rollup cannot drop it
// once it is reachable. One barrel import from a module on the startup path is
// enough to put the whole 4 MB editor into the entry chunk.
import { useDeployValidation } from '@/composables/yamlEditor/useDeployValidation'
import { useManifestDelete } from '@/composables/yamlEditor/useManifestDelete'
import { useBuiltinPodSet, forbiddenHintLine, BUILTIN_DELETE_PARAMS } from './useBuiltinPodSet'
import type { ApplyManifestResponse, ResourceRow } from '@/services/adapters/types'
import { APPLY_WARNED_TITLE, applyWarnings, confirmWarningLines, type ApplyWarnings } from '@/lib/applyWarnings'
import { confirmedPreviews, deployPreviewView, olderHubNote, removesFields, withChangedValues } from '@/lib/deployPreview'
import { useApplyWarningsNotice } from '@/composables/useApplyWarningsNotice'

// ============================================================
// Types
// ============================================================

interface UseMacroToolbarOptions {
  clusterId: MaybeRefOrGetter<string> // string | Ref<string> | (() => string)
  /** Resource type of current table (e.g., 'nodes', 'pods'). Used to gate node injection. */
  resourceType?: MaybeRefOrGetter<string>
  /** Returns the currently focused row in the table. Used to read node name. */
  getFocusedItem?: () => ResourceRow | undefined
}

interface UseMacroToolbarReturn {
  executeMacro: (num: AllMacroNumbers) => Promise<void>
  undeployMacro: (num: AllMacroNumbers) => Promise<void>
  hasMacrosAssigned: ComputedRef<boolean>
  getMacroInfo: (num: AllMacroNumbers) => { assigned: boolean; shortName?: string; description?: string }
  getMacroLabel: (num: AllMacroNumbers) => string
  /** Built-in mode slot 1 follows: the toolbar button's label and icon. */
  builtinMode: ComputedRef<BuiltinMode>
  executing: Ref<boolean>
  canExecute: ComputedRef<boolean>
  altKey: ComputedRef<string>
  ctrlAltKey: ComputedRef<string>
}

/**
 * FAILED results with the dry-run's expected false positives and its
 * field-ownership conflicts dropped; both are the confirm dialog's notes.
 */
function genuineFailures(
  result: ApplyManifestResponse,
  providedNamespaces: Set<string>,
  providedServiceAccounts: Set<string>,
  providedKinds: Set<string>,
) {
  const partition = partitionDryRunFailures(result, providedNamespaces, providedServiceAccounts, providedKinds)
  const allFailedCount = (result.results ?? []).filter((r) => r.status === 'FAILED').length
  return {
    realFailures: partition.realFailures,
    infoLines: buildConfirmNotes(partition),
    genericFailure: !result.success && allFailedCount === 0,
  }
}

// ============================================================
// Composable
// ============================================================

export function useMacroToolbar(options: UseMacroToolbarOptions): UseMacroToolbarReturn {
  const client = useScoutClient()
  const { success, error: showError, warning } = useNotifications()
  const dialogStore = useActionDialogsStore()
  const templatesStore = useYamlTemplatesStore()
  const contextStore = useContextStore()
  const discoveryStore = useDiscoveryStore()
  const deployValidation = useDeployValidation()
  const manifestDelete = useManifestDelete()
  const podSet = useBuiltinPodSet()
  const warningsNotice = useApplyWarningsNotice()

  const executing = ref(false)

  const canExecute = computed(() => {
    const id = toValue(options.clusterId)
    return !executing.value && !!id
  })

  const builtinMode = computed<BuiltinMode>(() => templatesStore.effectiveBuiltinMode)

  // Custom macros grid (2-9); macro #1 renders separately in MacroToolbar.vue.
  const hasMacrosAssigned = computed(() =>
    templatesStore.templates.some((t) => t.macroNumber !== undefined),
  )

  function getMacroInfo(num: AllMacroNumbers): {
    assigned: boolean
    shortName?: string
    description?: string
  } {
    const template = templatesStore.getByMacroNumber(num)
    return {
      assigned: template !== undefined,
      shortName: template?.shortName,
      description: template?.description,
    }
  }

  function getMacroLabel(num: AllMacroNumbers): string {
    const template = templatesStore.getByMacroNumber(num)
    return template?.shortName ?? 'empty'
  }

  async function executeMacro(num: AllMacroNumbers): Promise<void> {
    const clusterId = toValue(options.clusterId)
    if (!clusterId || executing.value) return
    const builtin = num === DEFAULT_MACRO_NUMBER
    const mode = templatesStore.effectiveBuiltinMode

    // [1] Get template
    const template = templatesStore.getByMacroNumber(num)
    if (!template) {
      warning('Macro not assigned', `No template assigned to macro ${num}`)
      return
    }

    // [2] Guard: empty content
    if (!template.content.trim()) {
      warning('Empty template', `Template "${template.shortName}" has no content`)
      return
    }

    // [2.5] Built-in slot: Shell is named after the person and put into
    //       the selected namespace before anything reads it (the namespace
    //       warning of [3.1] would otherwise fire for every Shell document).
    let content = template.content
    if (builtin) {
      const prepared = podSet.prepare(mode, content)
      if (!prepared.ok) {
        podSet.warnSkipped(prepared.reason)
        return
      }
      content = prepared.manifest
    }

    // [2.7] A List or a JSON array deploys as its items, each a document
    content = expandManifestLists(content)

    // [3] Validate YAML syntax
    const validation = validateYamlSyntax(content)
    if (!validation.valid) {
      showError('Invalid YAML', `Template "${template.shortName}" has syntax errors`)
      return
    }

    // [3.1] Namespace warnings (BUG FIX)
    const validDocs = validation.documents.filter((d) => d.identity)
    const nsWarnings = deployValidation.checkNamespaceWarnings(validDocs)
    if (nsWarnings.length > 0) {
      const proceed = await deployValidation.showNamespaceWarnings(nsWarnings)
      if (!proceed) return
    }

    // [3.5] Inject namespace if context namespace is set
    let manifestToApply = injectNamespaceToManifest(
      content,
      contextStore.namespace,
      (rt) => discoveryStore.isNamespaced(rt)
    )

    // Set executing BEFORE the node injection dialog to prevent double-invocation.
    // The try/finally below guarantees executing is reset on any exit path.
    executing.value = true
    try {
      // [3.7] Node injection — only for the Node built-in on the Nodes table
      //       and only if manifest contains Pod, Deployment, or StatefulSet
      if (
        builtin &&
        mode === 'node' &&
        toValue(options.resourceType) === 'nodes' &&
        options.getFocusedItem &&
        hasNodeInjectableResources(manifestToApply)
      ) {
        const focusedRow = options.getFocusedItem()
        const nodeName = focusedRow?.name

        if (nodeName) {
          // Inject "default" namespace only when both manifest and contextStore lack namespace.
          // If contextStore.namespace was set, [3.5] already injected it → needsDefaultNs=false.
          const needsDefaultNs = !contextStore.namespace

          const preview = injectNodeTargeting(manifestToApply, nodeName, needsDefaultNs)

          // Build detail lines for dialog badges
          const details: string[] = []
          if (preview.injected.nodeSelector) {
            details.push(`nodeSelector: kubernetes.io/hostname=${nodeName}`)
          }
          if (preview.injected.tolerations) {
            details.push('tolerations: [{ operator: Exists }]')
          }
          if (preview.injected.namespace) {
            details.push('namespace: default')
          }
          if (preview.injected.nameSuffix) {
            details.push(`name suffix: -${preview.nameSuffix}`)
          }

          const warningText =
            preview.warnings.length > 0
              ? `\n\nWarnings:\n${preview.warnings.map((w) => `• ${w}`).join('\n')}`
              : ''

          const nodeConfirm = await dialogStore.confirm({
            title: `Target node "${nodeName}"?`,
            message: `Inject into manifest:${warningText}`,
            resourceNames: details,
            confirmLabel: 'Inject & Deploy',
            warning: preview.warnings.length > 0,
          })

          if (nodeConfirm === 'confirm') {
            manifestToApply = preview.yaml
          }
          // 'cancel' → continue with unmodified manifestToApply (deploy without injection)
        }
      }

      // [3.8] Reorder by apply priority (Namespace/CRD/RBAC before dependents) so a
      // multi-doc template that creates a Namespace and places resources into it
      // succeeds on the first apply — Scout applies best-effort in manifest order.
      manifestToApply = sortDocsByApplyPriority(manifestToApply)

      // [4] Check adapter support
      if (!client.applyManifest) {
        throw new Error('applyManifest not supported by this adapter')
      }

      const providedNamespaces = collectManifestNamespaces(validation.documents)
      let result: ApplyManifestResponse
      let planned: number
      let hintShown = false
      // The API server's warnings the confirmation showed (lib/applyWarnings.ts)
      let shownWarnings: ApplyWarnings

      if (builtin) {
        // [5-9] Built-in slot: the flow shared with the YAML editor
        const outcome = await podSet.runBuiltinDeploy({
          mode,
          clusterId,
          manifest: manifestToApply,
          providedNamespaces,
          confirm: {
            title: `Deploy "${template.shortName}"?`,
            checkboxId: 'force-macro-deploy',
            emptyMessage: (count) => `Apply ${count} resource(s)`,
          },
        })
        if (outcome.status === 'stopped') return
        ;({ result, planned, hintShown, shownWarnings } = outcome)
      } else {
        // [5] Dry-run
        const dryRunResult = await client.applyManifest({
          clusterId,
          manifest: manifestToApply,
          dryRun: true,
          force: false, // surface conflicts honestly
          removeMissing: true,
        })

        // [6] Show dry-run errors with "Deploy Anyway" option.
        //     Drop false positives for namespaces and ServiceAccounts this
        //     manifest itself creates (dry-run can't see them; [3.8] ordering
        //     creates them first on real apply); conflicts go to the confirm
        //     dialog. Genuine failures — and a generic failure with no
        //     per-resource FAILED entries — still block; Deploy Anyway skips
        //     them and never forces.
        const docsToApply = validateYamlSyntax(manifestToApply).documents
        const { realFailures, infoLines, genericFailure } = genuineFailures(
          dryRunResult, providedNamespaces, collectManifestServiceAccounts(docsToApply), collectManifestKinds(docsToApply))
        if (realFailures.length > 0 || genericFailure) {
          const deployAnyway = await deployValidation.showDeployDryRunErrors(dryRunResult, undefined, realFailures)
          if (!deployAnyway) return
        }

        // [7] Build confirmation message
        const results = dryRunResult.results ?? []
        const created = results.filter((r) => r.action === 'CREATED').length
        const updated = results.filter((r) => r.action === 'UPDATED').length
        const unchanged = results.filter((r) => r.action === 'UNCHANGED').length

        const parts: string[] = []
        if (created > 0) parts.push(`${created} to create`)
        if (updated > 0) parts.push(`${updated} to update`)
        if (unchanged > 0) parts.push(`${unchanged} unchanged`)
        const detailMessage = parts.join(', ') || `Apply ${results.length} resource(s)`
        const dryRunWarnings = applyWarnings(results)
        shownWarnings = withChangedValues(dryRunWarnings, results)
        const deployPreview = deployPreviewView(results)

        // [8] User confirmation with force apply checkbox
        const { result: confirmResult, checkboxValue: forceChecked } = await dialogStore.confirmWithCheckbox({
          title: `Deploy "${template.shortName}"?`,
          message: detailMessage,
          resourceNames: results.map((r) => `${r.kind}/${r.name} (${(r.action ?? 'unknown').toLowerCase()})`),
          notes: [...infoLines, ...olderHubNote(results)],
          deployPreview,
          clusterWarnings: confirmWarningLines(dryRunWarnings),
          confirmLabel: 'Deploy',
          danger: updated > 0 || removesFields(deployPreview),
          checkbox: {
            label: 'Force apply (override conflicting field owners)',
            defaultChecked: false, // no silent ownership theft by default
            id: 'force-macro-deploy',
          },
        })
        if (confirmResult !== 'confirm') return

        // [9] Apply — force only when the person checked it
        result = await client.applyManifest({
          clusterId,
          manifest: manifestToApply,
          dryRun: false,
          force: forceChecked,
          removeMissing: true,
          confirmed: confirmedPreviews(results),
        })
        planned = results.length
      }

      // [10] Show result — per-resource failures first: PARTIAL_SUCCESS reports success
      const failures = (result.results ?? []).filter((r) => r.status === 'FAILED')
      if (failures.length > 0) {
        const hint = builtin && !hintShown ? forbiddenHintLine(mode, failures) : undefined
        await podSet.showApplyFailures(result, hint)
      } else if (result.success) {
        const changed = (result.successful ?? 0) > 0
        if (!changed && (result.unchanged ?? 0) > 0) {
          // All resources unchanged — honest neutral, mirrors useYamlDeploy.ts.
          success('No changes', `${result.unchanged} resource(s) unchanged`)
        } else {
          success(
            `Deployed "${template.shortName}"`,
            `${result.successful ?? planned} resource(s) applied`
          )
        }
      } else {
        showError('Deploy failed', result.message)
      }
      // [11] What the write drew beyond the confirmation's warnings; queued
      //      after the failures dialog, whatever the slot
      warningsNotice.noticeUnseen({
        clusterId,
        title: APPLY_WARNED_TITLE,
        before: shownWarnings,
        after: withChangedValues(applyWarnings(result.results), result.results),
      })
    } catch (err: unknown) {
      const message = err instanceof Error ? err.message : 'Unknown error'
      showError('Deploy failed', message)
    } finally {
      executing.value = false
    }
  }

  async function undeployMacro(num: AllMacroNumbers): Promise<void> {
    const clusterId = toValue(options.clusterId)
    if (!clusterId || executing.value) return

    const template = templatesStore.getByMacroNumber(num)
    if (!template) {
      warning('Macro not assigned', `No template assigned to macro ${num}`)
      return
    }
    if (!template.content.trim()) {
      warning('Empty template', `Template "${template.shortName}" has no content`)
      return
    }

    // Hold `executing` for the whole flow (mirrors executeMacro).
    // The delete core toggles its OWN saving ref false before the confirm dialog,
    // so we must NOT hand it `executing` — that would unlock deploy buttons/hotkeys
    // mid-undeploy. innerSaving is a throwaway ref the core drives internally.
    executing.value = true
    try {
      const innerSaving = ref(false)
      if (num !== DEFAULT_MACRO_NUMBER) {
        await manifestDelete.deleteManifestResources(template.content, clusterId, innerSaving)
        // No onComplete → macro undeploy records no history (mirrors executeMacro).
        return
      }

      // Built-in slot: remove both sets whatever the mode — a switch
      // after a deploy must not leave the Node set's cluster-admin binding.
      // Shell is found in the selected namespace under the person's name; with
      // no namespace or no known identity it is skipped.
      const shell = podSet.prepare('shell', templatesStore.getBuiltin('shell').content)
      const manifests = [templatesStore.getBuiltin('node').content]
      if (shell.ok) manifests.push(shell.manifest)
      const outcome = await manifestDelete.deleteManifestResources(
        manifests, clusterId, innerSaving, undefined,
        { omitAbsentManifests: true, quietWhenNothing: true, deleteParams: BUILTIN_DELETE_PARAMS },
      )
      if (outcome.checked && outcome.nothingFound) {
        // The skipped Shell set is the likely target only in Shell mode.
        if (!shell.ok && templatesStore.effectiveBuiltinMode === 'shell') podSet.warnSkipped(shell.reason)
        else warning('Nothing to delete', 'None of the resources exist')
      }
    } finally {
      executing.value = false
    }
  }

  // ============================================================
  // Keyboard Layer (deploy Alt+1-9, undeploy Ctrl+Alt+1-9)
  // ============================================================

  useKeyboardLayer({
    id: 'macro',
    enabled: canExecute,
    handlers: {
      'macro.execute1': () => { executeMacro(1); return true },
      'macro.execute2': () => { executeMacro(2); return true },
      'macro.execute3': () => { executeMacro(3); return true },
      'macro.execute4': () => { executeMacro(4); return true },
      'macro.execute5': () => { executeMacro(5); return true },
      'macro.execute6': () => { executeMacro(6); return true },
      'macro.execute7': () => { executeMacro(7); return true },
      'macro.execute8': () => { executeMacro(8); return true },
      'macro.execute9': () => { executeMacro(9); return true },
      'macro.undeploy1': () => { undeployMacro(1); return true },
      'macro.undeploy2': () => { undeployMacro(2); return true },
      'macro.undeploy3': () => { undeployMacro(3); return true },
      'macro.undeploy4': () => { undeployMacro(4); return true },
      'macro.undeploy5': () => { undeployMacro(5); return true },
      'macro.undeploy6': () => { undeployMacro(6); return true },
      'macro.undeploy7': () => { undeployMacro(7); return true },
      'macro.undeploy8': () => { undeployMacro(8); return true },
      'macro.undeploy9': () => { undeployMacro(9); return true },
    },
  })

  // Platform-specific modifier display
  const altKey = computed(() => isMac() ? '⌥' : 'Alt+')
  const ctrlAltKey = computed(() => isMac() ? '⌃⌥' : 'Ctrl+Alt+')

  return {
    executeMacro,
    undeployMacro,
    hasMacrosAssigned,
    getMacroInfo,
    getMacroLabel,
    builtinMode,
    executing,
    canExecute,
    altKey,
    ctrlAltKey,
  }
}
