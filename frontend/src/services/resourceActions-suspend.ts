/**
 * resourceActions-suspend.ts — Suspend and Resume of workloads (Deployments,
 * StatefulSets, ReplicaSets, DaemonSets).
 *
 * Suspend scales each workload to 0 and records its replica count (a
 * DaemonSet: its pods leave every node and its node selector is recorded);
 * Resume brings each back to what was recorded, with the Resume dialog's count
 * for those at 0 with nothing recorded. Scout reads and writes every workload
 * when its turn comes; 2+ run under the bulk progress dialog with Cancel, and a
 * row's note ("already at 0"…) shows there — for one workload, in the
 * notification. The notification counts only the workloads changed; those
 * left as they were are named apart, and a run that changed none says so.
 */
import type { ActionContext, ActionResult, ResourceRef } from './resourceActions-types'
import type { useWorkloadAction, WorkloadUpdateHandler } from '@/composables/useWorkloadAction'
import type { ResourceRef as KeyboardResourceRef } from '@/composables/keyboard/types'
import type { JobSummary } from '@/services/adapters/types'
import type { NotificationType } from '@/stores/notificationStore'
import { runWithBulkProgressIfMany, workloadProgressUpdater } from '@/composables/bulkProgressRun'
import { isProtectedNamespace } from '@/utils/protectedNamespaces'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform, kubectlTargetOf, workloadSuspendCommands } from '@/lib/kubectlEquivalent'

/** The Resume dialog's store entry (ResumeWorkloadsDialog.vue) */
export const RESUME_WORKLOADS_DIALOG = 'action.resumeWorkload'

/** Context of the Resume dialog: the workloads to resume */
export interface ResumeWorkloadsContext {
  resources: KeyboardResourceRef[]
}

/** What the Resume dialog resolves with */
export interface ResumeWorkloadsResult {
  /** Replicas for a workload at 0 with nothing recorded */
  defaultReplicas: number
}

interface SuspendContext extends ActionContext {
  workloadAction: ReturnType<typeof useWorkloadAction>
}

/** How one run is told in notifications */
interface RunWording {
  progressTitle: string
  doneSingular: string
  donePlural: string
  /** Title when every workload was left as it was ("already at 0"…) */
  nothingTitle: string
  failTitle: string
  errorTitle: string
}

export function createSuspendActions(ctx: SuspendContext) {
  const { dialogStore, notifications, workloadAction, toKeyboardRef } = ctx

  function notify(type: NotificationType, title: string, message: string) {
    notifications.addNotification({
      id: crypto.randomUUID(), type, title, message, createdAt: Date.now(), dismissed: false,
    })
  }

  /**
   * Run one Suspend or Resume and tell its outcome: the workloads it changed
   * and those it left as they were (each with its note), and the ones that
   * failed (each with its reason). Only the changed ones count as suspended
   * or resumed. A cancelled run is told by the progress dialog, which stays
   * with its result.
   */
  async function runAndNotify(
    refs: KeyboardResourceRef[],
    wording: RunWording,
    execute: (onUpdate: WorkloadUpdateHandler, signal?: AbortSignal) => Promise<JobSummary>
  ): Promise<ActionResult> {
    const changed: string[] = []
    const unchanged: string[] = []
    const failed: string[] = []
    const toProgress = workloadProgressUpdater(dialogStore)
    const showProgress = refs.length > 1
    const onUpdate: WorkloadUpdateHandler = (update, target) => {
      if (update.case !== 'workloadStatus') return
      const status = update.value
      if (status.status === 'SUCCESS') {
        const named = status.note ? `${status.workloadName} (${status.note})` : status.workloadName
        if (status.change === 'NONE') unchanged.push(named)
        else changed.push(named)
      } else if (status.status === 'FAILED') {
        failed.push(`${status.workloadName}: ${status.errorMessage ?? 'failed'}`)
      }
      if (showProgress) toProgress(update, target)
    }

    const run = await runWithBulkProgressIfMany(dialogStore, wording.progressTitle, refs, (signal) =>
      execute(onUpdate, signal))
    if (run.kind === 'cancelled') return { success: false, cancelled: true }
    if (run.kind === 'failed') {
      const message = run.error instanceof Error ? run.error.message : String(run.error)
      notify('error', wording.errorTitle, message)
      return { success: false, message }
    }

    const summary = run.value
    const changedCount = summary.successful - unchanged.length
    const leftAsTheyWere = unchanged.length > 0 ? `left as they were: ${unchanged.join(', ')}` : ''
    if (changedCount > 0) {
      notify('success',
        changedCount === 1 ? wording.doneSingular : `${changedCount} ${wording.donePlural}`,
        [changed.join(', '), leftAsTheyWere].filter(Boolean).join('; '))
    } else if (unchanged.length > 0) {
      notify('info', wording.nothingTitle, unchanged.join(', '))
    }
    if (summary.failed > 0) {
      notify('error', `${summary.failed} ${wording.failTitle}`,
        failed.length > 0 ? failed.join('; ') : summary.failedTargets.join(', '))
    }
    return { success: summary.failed === 0 }
  }

  /**
   * Suspend workloads: each to 0 with its count recorded (a DaemonSet off
   * every node with its selector recorded). Asks first; workloads in a
   * protected namespace (kube-system…) make the question a warning.
   */
  async function suspendWorkload(resources: ResourceRef[]): Promise<ActionResult> {
    const refs = resources.map(toKeyboardRef)
    const protectedNamespaces = [...new Set(refs.map((r) => r.namespace ?? ''))].filter(isProtectedNamespace)
    const warning = protectedNamespaces.length > 0
      ? `\n\nSystem workloads in ${protectedNamespaces.join(', ')}: suspending them can break the cluster.`
      : ''
    const confirm = await dialogStore.confirm({
      title: refs.length > 1 ? `Suspend ${refs.length} workloads?` : 'Suspend workload?',
      message:
        'Each workload scales to 0 and its replica count is recorded; ' +
        "a DaemonSet's pods leave every node and its node selector is recorded. " +
        `Resume brings them back.${warning}`,
      resourceNames: refs.map((r) => r.name),
      confirmLabel: 'Suspend',
      danger: protectedNamespaces.length > 0,
      warning: protectedNamespaces.length === 0,
      kubectlCommands: workloadSuspendCommands(refs.map(kubectlTargetOf), contextOfPlatform(isDesktopMode())),
    })
    if (confirm !== 'confirm') return { success: false, cancelled: true }

    return runAndNotify(refs, {
      progressTitle: 'Suspending Workloads',
      doneSingular: 'Workload suspended',
      donePlural: 'workload(s) suspended',
      nothingTitle: 'Nothing to suspend',
      failTitle: 'suspend(s) failed',
      errorTitle: 'Suspend failed',
    }, (onUpdate, signal) => workloadAction.executeSuspend(refs, onUpdate, signal))
  }

  /**
   * Resume workloads to what Suspend recorded; the Resume dialog gives the
   * count for those at 0 with nothing recorded.
   */
  async function resumeWorkload(resources: ResourceRef[]): Promise<ActionResult> {
    const refs = resources.map(toKeyboardRef)
    const context: ResumeWorkloadsContext = { resources: refs }
    const choice = await dialogStore.showCustomDialog<ResumeWorkloadsResult>(RESUME_WORKLOADS_DIALOG, context)
    if (!choice) return { success: false, cancelled: true }

    return runAndNotify(refs, {
      progressTitle: 'Resuming Workloads',
      doneSingular: 'Workload resumed',
      donePlural: 'workload(s) resumed',
      nothingTitle: 'Nothing to resume',
      failTitle: 'resume(s) failed',
      errorTitle: 'Resume failed',
    }, (onUpdate, signal) => workloadAction.executeResume(refs, choice.defaultReplicas, onUpdate, signal))
  }

  return { suspendWorkload, resumeWorkload }
}
