/**
 * useBuiltinPodSet.ts — deploy / undeploy of the two built-in templates
 * shared by the macro (Alt+1 / Ctrl+Alt+1) and the YAML editor when a
 * built-in is the active template. One flow, so a fix lands in one place.
 *
 * - prepare: Node content as is; Shell rendered as `vorp-shell-<id>` into the
 *   selected namespace — or a reason it cannot be yet (the identity is unknown:
 *   a name made now would not be found by a later undeploy; no namespace).
 * - runBuiltinDeploy: the deploy after preparation —
 *   - a Namespace of the set still being deleted (Ctrl+Alt+1 then Alt+1 at
 *     once) refuses writes with Forbidden: say "try again" instead of advising
 *     Shell mode; a failed read does not block. A Pod still being deleted is
 *     refused the same way (the Shell set has no Namespace of its own);
 *   - a Pod object outlives its process (activeDeadlineSeconds → phase
 *     Failed), and an apply of the same spec is then "unchanged"; a Pod whose
 *     spec changed in immutable fields cannot be updated (Invalid). Both are
 *     deleted and created again — the second only when the new Pod passes a
 *     dry-run as a create under `<name>-chk`, since Invalid also means a real
 *     error in the template, and a running Pod must not be deleted for that;
 *   - a namespace `edit` user may create the ServiceAccount and the Pod but not
 *     the RoleBinding: alone, that refusal offers the pod without access; with
 *     other refusals, "Deploy Anyway" leaves the RoleBinding out. It is never
 *     sent once known to fail, nor listed in the confirm dialog;
 *   - a refused Node set gets the advice to try Shell mode, once per run;
 *   - the confirm dialog shows the API server's warnings of the dry-run of the
 *     documents sent, and the outcome carries them (shownWarnings), so the
 *     caller's notice after the write tells only what is new — e.g. the
 *     warnings of a recreated Pod, which the dry-run did not create.
 * - showApplyFailures: the per-resource failures of a real apply (a
 *   PARTIAL_SUCCESS reports success, so they must be read).
 * - BUILTIN_DELETE_PARAMS: Scout puts a 30 s grace period on a delete that
 *   names none, over the pod's terminationGracePeriodSeconds: 0; the Shell
 *   pod's `sleep` is PID 1 and ignores SIGTERM, so it would linger that long.
 *
 * Imports are direct module paths, never the '@/composables/yamlEditor'
 * barrel: this module is on the startup path (useMacroToolbar), and the barrel
 * pulls the Monaco editor into the entry chunk.
 */
import { useScoutClient } from '@/services/scoutClient'
import { useNotifications } from '@/composables/useNotifications'
import { useBulkAction } from '@/composables/useBulkAction'
import { useIdentityState } from '@/composables/useIdentityState'
import { useDeployValidation } from '@/composables/yamlEditor/useDeployValidation'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useContextStore } from '@/stores/contextStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { useIdentity } from '@/composables/useIdentity'
import type { BuiltinMode } from '@/stores/yamlTemplatesStore'
import { validateYamlSyntax } from '@/features/resources/utils/yamlValidation'
import { checkResourcesExist } from '@/features/resources/utils/yamlDelete'
import {
  applyFailureText,
  partitionDryRunFailures,
  buildConfirmNotes,
  collectManifestServiceAccounts,
} from '@/features/resources/utils/dryRunNamespace'
import {
  renderShellManifest,
  renamePodForCheck,
  removeDocsByKind,
  shellPodId,
} from '@/features/resources/utils/shellPodRender'
import type { ResourceRef } from '@/composables/keyboard/types'
import type { ApplyManifestResponse, BulkActionUpdate, ResourceApplyResult } from '@/services/adapters/types'
import { applyWarnings, confirmWarningLines, type ApplyWarnings } from '@/lib/applyWarnings'
import { confirmedPreviews, deployPreviewView, olderHubNote, removesFields, withChangedValues } from '@/lib/deployPreview'

// ============================================================
// Constants and pure helpers
// ============================================================

/** Advice shown inside the error dialog when the cluster refuses the Node set. */
export const FORBIDDEN_HINT = 'Not allowed here? Switch to Shell pod in the Deploy view (sidebar, Alt+1 row).'

/** Delete parameters for the built-in sets: a short grace instead of Scout's default 30 s. */
export const BUILTIN_DELETE_PARAMS = { gracePeriodSeconds: 1 } as const

const TERMINATED_PHASES = new Set(['Failed', 'Succeeded'])
const RECREATE_POLL_MS = 1000
const RECREATE_TIMEOUT_MS = 60_000

/** True when the only genuine failures are RoleBindings refused as Forbidden. */
export function rbOnlyForbidden(failures: ResourceApplyResult[]): boolean {
  return failures.length > 0 && failures.every((r) => r.kind === 'RoleBinding' && r.reason === 'Forbidden')
}

/** The Shell-mode advice for a Node set the cluster refused, else undefined. */
export function forbiddenHintLine(mode: BuiltinMode, results: ResourceApplyResult[]): string | undefined {
  if (mode !== 'node') return undefined
  return results.some((r) => r.status === 'FAILED' && r.reason === 'Forbidden') ? FORBIDDEN_HINT : undefined
}

/** kind/name/namespace of each document that has them. */
function identities(manifest: string) {
  return validateYamlSyntax(manifest).documents.flatMap((d) => (d.identity ? [d.identity] : []))
}

const isRefusedRoleBinding = (r: ResourceApplyResult) => r.kind === 'RoleBinding' && r.reason === 'Forbidden'

// ============================================================
// Types
// ============================================================

export type PrepareResult =
  | { ok: true; manifest: string }
  | { ok: false; reason: 'session' | 'namespace' }

export interface InspectedPod {
  name: string
  namespace: string
  exists: boolean
  /** status.phase when the Pod exists. */
  phase?: string
  /** metadata.deletionTimestamp is set: the Pod is on its way out. */
  deleting?: boolean
}

export interface PodRef {
  name: string
  namespace: string
}

/** Why a Pod of the set is recreated, shown in the confirm dialog. */
export type RecreateReason = 'terminated' | 'spec changed'

/** Pods to delete and create again, and what the inspection saw. */
export interface RecreatePlan {
  /** Keyed by podKey. */
  pods: Map<string, PodRef & { reason: RecreateReason }>
  /** Pods of the manifest that exist now. */
  existing: Set<string>
  /** Pods of the manifest still being deleted. */
  deleting: PodRef[]
}

export const podKey = (name: string, namespace?: string) => `${namespace ?? ''}/${name}`

export function emptyRecreatePlan(): RecreatePlan {
  return { pods: new Map(), existing: new Set(), deleting: [] }
}

/** The confirm-dialog note of a result whose Pod is recreated, else undefined. */
export function recreateNote(plan: RecreatePlan, r: ResourceApplyResult): string | undefined {
  const again = r.kind === 'Pod' ? plan.pods.get(podKey(r.name, r.namespace)) : undefined
  return again ? `(${again.reason}, will be recreated)` : undefined
}

export interface BuiltinDeployInput {
  mode: BuiltinMode
  clusterId: string
  /** After preparation, namespace injection, node targeting and apply ordering. */
  manifest: string
  /** Namespaces the manifest creates: their "not found" on dry-run is expected. */
  providedNamespaces: Set<string>
  /** The confirm dialog of the caller. */
  confirm: { title: string; checkboxId: string; emptyMessage: (resultCount: number) => string }
}

export type BuiltinDeployOutcome =
  | { status: 'stopped' }
  | {
      status: 'applied'
      result: ApplyManifestResponse
      /** The Shell-mode advice was already shown (on the dry-run). */
      hintShown: boolean
      /** Resources the dry-run listed (after a dropped RoleBinding). */
      planned: number
      /**
       * The API server's warnings the confirmation showed — of the documents
       * sent, never of a dropped RoleBinding. The caller's notice after the
       * write leaves them out (useApplyWarningsNotice).
       */
      shownWarnings: ApplyWarnings
    }

// ============================================================
// Composable
// ============================================================

export function useBuiltinPodSet() {
  const client = useScoutClient()
  const { warning } = useNotifications()
  const bulkAction = useBulkAction()
  const identity = useIdentityState()
  const deployValidation = useDeployValidation()
  const dialogStore = useActionDialogsStore()
  const contextStore = useContextStore()
  const discoveryStore = useDiscoveryStore()
  const facts = useIdentity()

  /**
   * The manifest to deploy or undeploy for `mode`. Shell needs a known
   * identity and a selected namespace; no warning is shown here (see warnSkipped).
   */
  function prepare(mode: BuiltinMode, content: string): PrepareResult {
    if (mode === 'node') return { ok: true, manifest: content }
    const id = shellPodId(identity.value, facts.value.user)
    if (!id) return { ok: false, reason: 'session' }
    const namespace = contextStore.namespace
    if (!namespace) return { ok: false, reason: 'namespace' }
    return {
      ok: true,
      manifest: renderShellManifest(content, {
        id,
        namespace,
        owner: identity.value === 'user' ? facts.value.user : undefined,
        isNamespaced: (rt) => discoveryStore.isNamespaced(rt),
      }),
    }
  }

  /** The warning for a Shell set that cannot be prepared yet. */
  function warnSkipped(reason: 'session' | 'namespace'): void {
    if (reason === 'session') {
      warning('Session is loading', 'The shell pod is named after you; try again in a moment.')
    } else {
      warning('Select a namespace', 'The shell pod goes into the selected namespace, not into All namespaces.')
    }
  }

  /** False (with a warning) when a Namespace of the set is still being deleted. */
  async function checkNamespacesNotTerminating(manifest: string, clusterId: string): Promise<boolean> {
    if (!client.getResource) return true
    for (const id of identities(manifest)) {
      if (id.kind !== 'Namespace') continue
      try {
        const res = await client.getResource({ clusterId, namespace: '', resourceType: 'namespaces', name: id.name })
        const phase = (res.object?.status as { phase?: string } | undefined)?.phase
        if (phase === 'Terminating') {
          warning('Namespace is still being deleted', `Namespace "${id.name}" is still being deleted; try again in a few seconds.`)
          return false
        }
      } catch {
        // Not there, or no right to read it: nothing to wait for.
      }
    }
    return true
  }

  /** Every Pod of the manifest: existence, phase, deletion. A failed read counts as absent. */
  async function inspectPods(manifest: string, clusterId: string): Promise<InspectedPod[]> {
    const pods = identities(manifest).filter((id) => id.kind === 'Pod')
    return Promise.all(pods.map(async (pod): Promise<InspectedPod> => {
      const namespace = pod.namespace ?? ''
      try {
        if (!client.getResource) throw new Error('getResource not supported')
        const res = await client.getResource({ clusterId, namespace, resourceType: 'pods', name: pod.name })
        const phase = (res.object?.status as { phase?: string } | undefined)?.phase
        const deleting = !!(res.object?.metadata as { deletionTimestamp?: string } | undefined)?.deletionTimestamp
        return { name: pod.name, namespace, exists: true, phase, deleting }
      } catch {
        return { name: pod.name, namespace, exists: false }
      }
    }))
  }

  /** Existing Pods whose process ended: the object stays, an apply would change nothing. */
  function terminated(pods: InspectedPod[]): PodRef[] {
    return pods
      .filter((p) => p.exists && !p.deleting && p.phase !== undefined && TERMINATED_PHASES.has(p.phase))
      .map(({ name, namespace }) => ({ name, namespace }))
  }

  /**
   * Whether the Pod `podName` of `manifest` is valid as a new Pod — a dry-run
   * create under `<podName>-chk`. Its Invalid on update is then about
   * immutable fields, and recreating it is safe.
   */
  async function checkRecreatable(manifest: string, clusterId: string, podName: string): Promise<boolean> {
    const probe = renamePodForCheck(manifest, podName)
    if (!probe || !client.applyManifest) return false
    try {
      const res = await client.applyManifest({ clusterId, manifest: probe, dryRun: true, force: false })
      const results = res.results ?? []
      return results.length > 0 && results.every((r) => r.status !== 'FAILED')
    } catch {
      return false
    }
  }

  /** Before the dry-run: which Pods exist, which ended (recreate those), which are being deleted. */
  async function planRecreation(manifest: string, clusterId: string): Promise<RecreatePlan> {
    const plan = emptyRecreatePlan()
    const pods = await inspectPods(manifest, clusterId)
    for (const p of pods) {
      if (!p.exists) continue
      plan.existing.add(podKey(p.name, p.namespace))
      if (p.deleting) plan.deleting.push({ name: p.name, namespace: p.namespace })
    }
    for (const p of terminated(pods)) plan.pods.set(podKey(p.name, p.namespace), { ...p, reason: 'terminated' })
    return plan
  }

  /**
   * After the dry-run: the failures that still count. An Invalid of a Pod
   * recreated anyway is dropped; an Invalid of an existing Pod that passes as
   * new (checkRecreatable) joins the plan as "spec changed". Anything else —
   * other reasons, a Pod that fails as new — stays a failure.
   */
  async function settleFailures(
    plan: RecreatePlan,
    failures: ResourceApplyResult[],
    manifest: string,
    clusterId: string,
  ): Promise<ResourceApplyResult[]> {
    const remaining: ResourceApplyResult[] = []
    for (const f of failures) {
      const key = podKey(f.name, f.namespace)
      if (f.kind === 'Pod' && f.reason === 'Invalid') {
        if (plan.pods.has(key)) continue
        if (plan.existing.has(key) && await checkRecreatable(manifest, clusterId, f.name)) {
          plan.pods.set(key, { name: f.name, namespace: f.namespace, reason: 'spec changed' })
          continue
        }
      }
      remaining.push(f)
    }
    return remaining
  }

  /**
   * Delete `pods` (short grace) and wait up to 60 s until they are gone. A
   * refused delete fails at once with its reason; a read that fails is not
   * taken for "gone".
   */
  async function recreatePods(pods: PodRef[], clusterId: string): Promise<void> {
    if (pods.length === 0) return
    const refs: ResourceRef[] = pods.map((p) => ({
      uid: '', name: p.name, namespace: p.namespace, resourceType: 'pods', clusterId,
    }))
    // A refusal fails at once, and so does a broken stream: executeDelete
    // rejects with its error and nothing is waited for. Otherwise the wait
    // below tells when the Pods are gone.
    const refused: string[] = []
    await bulkAction.executeDelete(refs, BUILTIN_DELETE_PARAMS, (u: BulkActionUpdate) => {
      if (u.resourceName && !u.success && u.message && !u.message.toLowerCase().includes('not found')) {
        refused.push(`pod/${u.resourceName}: ${u.message}`)
      }
    })
    if (refused.length > 0) {
      throw new Error(`Could not delete for recreation: ${refused.join('; ')}`)
    }
    const deadline = Date.now() + RECREATE_TIMEOUT_MS
    for (;;) {
      const results = await checkResourcesExist(refs, (p) => client.getResource!(p))
      const remaining = results.filter((r) => r.exists || r.error)
      if (remaining.length === 0) return
      if (Date.now() >= deadline) {
        const names = remaining.map((r) => `pod/${r.ref.name}${r.error ? ` (${r.error})` : ''}`)
        throw new Error(`Still being deleted after 60 s: ${names.join(', ')}`)
      }
      await new Promise((resolve) => setTimeout(resolve, RECREATE_POLL_MS))
    }
  }

  /** Ask to deploy the Shell pod without its RoleBinding. */
  async function confirmDeployWithoutAccess(namespace: string): Promise<boolean> {
    const result = await dialogStore.confirm({
      title: 'Deploy without kubectl access?',
      message:
        `kubectl in the pod will have no access: you cannot grant roles in namespace "${namespace}".\n\n`
        + 'Deploy the pod without access?',
      resourceNames: [],
      confirmLabel: 'Deploy without access',
      warning: true,
    })
    return result === 'confirm'
  }

  /**
   * The per-resource failures of a real apply. Shown even when the response
   * reports success: PARTIAL_SUCCESS counts as success.
   */
  async function showApplyFailures(result: ApplyManifestResponse, hint?: string): Promise<void> {
    const results = result.results ?? []
    const failures = results.filter((r) => r.status === 'FAILED')
    if (failures.length === 0) return
    const message = `${failures.length} of ${results.length} resource(s) failed.`
    await dialogStore.confirm({
      title: failures.length === results.length ? 'Deploy failed' : 'Deploy partially failed',
      message: hint ? `${message}\n\n${hint}` : message,
      resourceNames: failures.map((r) => `${r.kind}/${r.name}: ${applyFailureText(r)}`),
      confirmLabel: 'Close',
      danger: true,
      wide: true,
    })
  }

  /**
   * Checks → dry-run → refusals → confirm → recreate → apply, for a prepared
   * built-in set. 'stopped' means nothing was applied (a check stopped it, or
   * the person declined); the caller then shows nothing more. On 'applied' the
   * caller reports the result (showApplyFailures for failed documents).
   */
  async function runBuiltinDeploy(input: BuiltinDeployInput): Promise<BuiltinDeployOutcome> {
    const { mode, clusterId, providedNamespaces } = input
    let manifest = input.manifest
    if (!client.applyManifest) throw new Error('applyManifest not supported by this adapter')

    // [1] Something of the set still being deleted refuses writes
    if (mode === 'node' && !(await checkNamespacesNotTerminating(manifest, clusterId))) return { status: 'stopped' }
    const plan = await planRecreation(manifest, clusterId)
    if (plan.deleting.length > 0) {
      const names = plan.deleting.map((p) => `pod/${p.name}`).join(', ')
      warning('Pod is still being deleted', `${names} is still being deleted; try again in a few seconds.`)
      return { status: 'stopped' }
    }

    // [2] Dry-run and the failures that still count. The set creates its own
    //     ServiceAccount: the Pod's "service account not found" is expected.
    const providedServiceAccounts = collectManifestServiceAccounts(validateYamlSyntax(manifest).documents)
    const dryRun = () => client.applyManifest!({ clusterId, manifest, dryRun: true, force: false, removeMissing: true })
    const classify = async (result: ApplyManifestResponse) => {
      const partition = partitionDryRunFailures(result, providedNamespaces, providedServiceAccounts)
      const allFailedCount = (result.results ?? []).filter((r) => r.status === 'FAILED').length
      return {
        failures: await settleFailures(plan, partition.realFailures, manifest, clusterId),
        infoLines: buildConfirmNotes(partition),
        genericFailure: !result.success && allFailedCount === 0,
      }
    }
    let dryRunResult = await dryRun()
    let { failures, infoLines, genericFailure } = await classify(dryRunResult)

    // [3] Refusals: the RoleBinding alone → the pod without access; else the
    //     dialog, whose Deploy Anyway skips them and never forces
    let rbDropped = false
    let hintShown = false
    if (mode === 'shell' && !genericFailure && rbOnlyForbidden(failures)) {
      if (!(await confirmDeployWithoutAccess(contextStore.namespace ?? ''))) return { status: 'stopped' }
      manifest = removeDocsByKind(manifest, 'RoleBinding')
      rbDropped = true
      dryRunResult = await dryRun()
      ;({ failures, infoLines, genericFailure } = await classify(dryRunResult))
    }
    if (failures.length > 0 || genericFailure) {
      const hint = forbiddenHintLine(mode, failures)
      hintShown = !!hint
      if (!(await deployValidation.showDeployDryRunErrors(dryRunResult, undefined, failures, hint))) return { status: 'stopped' }
      if (failures.some(isRefusedRoleBinding)) {
        manifest = removeDocsByKind(manifest, 'RoleBinding')
        rbDropped = true
      }
    }

    // [4] Confirm — what will be sent, recreated Pods marked
    const results = (dryRunResult.results ?? []).filter((r) => !(rbDropped && r.kind === 'RoleBinding'))
    const created = results.filter((r) => r.action === 'CREATED').length
    const updated = results.filter((r) => r.action === 'UPDATED').length
    const unchanged = results.filter((r) => r.action === 'UNCHANGED').length
    const parts: string[] = []
    if (created > 0) parts.push(`${created} to create`)
    if (updated > 0) parts.push(`${updated} to update`)
    if (unchanged > 0) parts.push(`${unchanged} unchanged`)
    if (plan.pods.size > 0) parts.push(`${plan.pods.size} to recreate`)
    const warnings = applyWarnings(results)
    // A recreated Pod is written anew: what an update would take from it says nothing
    const updates = results.map((r) => (recreateNote(plan, r) ? { ...r, preview: undefined } : r))
    const deployPreview = deployPreviewView(updates)

    const { result: confirmResult, checkboxValue: forceChecked } = await dialogStore.confirmWithCheckbox({
      title: input.confirm.title,
      message: parts.join(', ') || input.confirm.emptyMessage(results.length),
      resourceNames: results.map((r) => `${r.kind}/${r.name} ${recreateNote(plan, r) ?? `(${(r.action ?? 'unknown').toLowerCase()})`}`),
      notes: [...infoLines, ...olderHubNote(results)],
      deployPreview,
      clusterWarnings: confirmWarningLines(warnings),
      confirmLabel: 'Deploy',
      danger: updated > 0 || plan.pods.size > 0 || removesFields(deployPreview),
      checkbox: {
        label: 'Force apply (override conflicting field owners)',
        defaultChecked: false, // no silent ownership theft by default
        id: input.confirm.checkboxId,
      },
    })
    if (confirmResult !== 'confirm') return { status: 'stopped' }

    // [5] Recreate, then apply
    await recreatePods([...plan.pods.values()], clusterId)
    const result = await client.applyManifest({
      clusterId, manifest, dryRun: false, force: forceChecked,
      removeMissing: true, confirmed: confirmedPreviews(updates),
    })
    return {
      status: 'applied', result, hintShown, planned: results.length,
      shownWarnings: withChangedValues(warnings, updates),
    }
  }

  return {
    prepare,
    warnSkipped,
    checkNamespacesNotTerminating,
    inspectPods,
    terminated,
    checkRecreatable,
    planRecreation,
    settleFailures,
    recreatePods,
    confirmDeployWithoutAccess,
    showApplyFailures,
    runBuiltinDeploy,
  }
}
