/**
 * resourceActions-namespace.ts — Namespace suspend/resume actions.
 *
 * Actions: suspendNamespace, resumeNamespace
 * Uses useNamespaceAction composable for gRPC operations. Both run under the
 * bulk progress dialog with Cancel, which stops them where they are: what was
 * done stays done and the namespace stays marked, so the action can go on.
 */
import type { ActionContext, ActionResult, ResourceRef } from './resourceActions-types'
import type { useNamespaceAction, SuspendStats, GitOpsChoice } from '@/composables/namespace'
import { emptyStats, type SuspendResult, type SuspendUpdate } from '@/composables/namespace/types'
import { FORCE_CLEANUP_ROW } from '@/composables/namespace/useNamespaceAction'
import {
  isProtectedNamespace,
  getProtectionReason,
} from '@/utils/protectedNamespaces'
import { BULK_PROGRESS_ID } from '@/composables/bulkProgressRun'
import { holdReload } from '@/lib/reloadGuard'
import type { ProgressItemStatus } from '@/stores/actionDialogsStore'
import type { NotificationType } from '@/stores/notificationStore'

interface NamespaceContext extends ActionContext {
  namespaceAction: ReturnType<typeof useNamespaceAction>
}

/** A suspend/resume update's status as its progress row's */
function suspendRowStatus(status: SuspendUpdate['status']): ProgressItemStatus {
  switch (status) {
    case 'success':
      return 'done'
    case 'error':
      return 'error'
    default:
      return 'in_progress'
  }
}

/** How many errors a notification lists before "and N more" */
const LISTED_ERRORS = 5

/** A run's errors as notification lines */
function errorList(errors: SuspendResult['errors']): string {
  const lines = errors.slice(0, LISTED_ERRORS).map((e) => `• ${e.resource}: ${e.error}`)
  if (errors.length > LISTED_ERRORS) lines.push(`…and ${errors.length - LISTED_ERRORS} more`)
  return lines.join('\n')
}

/** Workloads a run changed: what a rollback would have to undo */
function changedCount(stats: SuspendStats): number {
  return stats.deployments + stats.statefulsets + stats.cronjobs + stats.daemonsets + stats.replicasets
}

/**
 * A Suspend that changed nothing for sure: no workload counted as changed and
 * none caught in progress by a cancel (its change may have gone through)
 */
function suspendedNothing(result: SuspendResult): boolean {
  return changedCount(result.stats) === 0 && (result.unsettled ?? 0) === 0
}

/** Format stats as compact message (only non-zero counts) */
function formatStats(stats: SuspendStats): string {
  const parts: string[] = []
  if (stats.deployments) parts.push(`${stats.deployments} deploy`)
  if (stats.statefulsets) parts.push(`${stats.statefulsets} sts`)
  if (stats.cronjobs) parts.push(`${stats.cronjobs} cron`)
  if (stats.daemonsets) parts.push(`${stats.daemonsets} ds`)
  if (stats.replicasets) parts.push(`${stats.replicasets} rs`)
  if (stats.jobs) parts.push(`${stats.jobs} jobs`)
  if (stats.orphanPods) parts.push(`${stats.orphanPods} pods`)
  return parts.join(', ') || 'no workloads'
}

/** The Resume question's list: one line per kind it brings back, none for a kind it has none of */
function resumeLines(stats: SuspendStats): string {
  const kinds: Array<[number, string]> = [
    [stats.deployments, 'Deployment(s)'],
    [stats.statefulsets, 'StatefulSet(s)'],
    [stats.cronjobs, 'CronJob(s)'],
    [stats.daemonsets, 'DaemonSet(s)'],
    [stats.replicasets, 'Orphan ReplicaSet(s)'],
  ]
  return kinds.filter(([count]) => count > 0).map(([count, kind]) => `• ${count} ${kind}\n`).join('')
}

/** Check if stats have any workloads OR cleanup items */
function hasWorkloads(stats: SuspendStats): boolean {
  return changedCount(stats) > 0 || stats.jobs > 0 || stats.orphanPods > 0
}

export function createNamespaceActions(ctx: NamespaceContext) {
  const { dialogStore, notifications, namespaceAction } = ctx

  function notify(type: NotificationType, title: string, message: string) {
    notifications.addNotification({
      id: crypto.randomUUID(),
      type,
      title,
      message,
      createdAt: Date.now(),
      dismissed: false,
    })
  }

  /** Turns GitOps back on, saying so (restored) or asking for a hand (failed) */
  async function restoreGitOpsNoticed(clusterId: string, namespace: string, restored: string) {
    try {
      await namespaceAction.restoreGitOps(clusterId, namespace)
      notify('info', 'GitOps Restored', restored)
    } catch (err) {
      console.error('[GitOps] Restore failed:', err)
      notify('error', 'GitOps Restore Failed', `Manual intervention may be required: ${err}`)
    }
  }

  /**
   * Undoes a Suspend that suspended nothing (cancelled before its first
   * workload, or each one failed): the namespace loses its mark and GitOps
   * comes back on, as if Suspend had not run. Jobs and pods it deleted are
   * not restorable, as after any Suspend.
   */
  async function rollBackEmptySuspend(clusterId: string, namespace: string, gitopsDisabled: boolean) {
    try {
      await namespaceAction.clearSuspendedState(clusterId, namespace)
    } catch (err) {
      notify('error', 'Namespace mark not cleared', `${namespace} stays marked suspended: ${err}. Resume it to clear the mark.`)
      return
    }
    if (gitopsDisabled) {
      await restoreGitOpsNoticed(clusterId, namespace, 'Nothing was suspended, GitOps settings restored.')
    }
  }

  /**
   * Suspend namespace — scale all workloads to 0
   */
  async function suspendNamespace(
    resources: ResourceRef[]
  ): Promise<ActionResult> {
    const resource = resources[0] // single namespace only

    // Check protected — show error notification and block
    if (isProtectedNamespace(resource.name)) {
      notifications.addNotification({
        id: crypto.randomUUID(),
        type: 'error',
        title: 'Cannot Suspend Namespace',
        message:
          getProtectionReason(resource.name) ||
          `"${resource.name}" is a protected system namespace.`,
        createdAt: Date.now(),
        dismissed: false,
      })
      return { success: false, cancelled: true }
    }

    // Collect stats, names, workloads, cleanupItems AND gitops
    const { stats, names: workloadNames, workloads, cleanupItems, gitops, gitopsDetectionIssues } =
      await namespaceAction.collectResources(resource.clusterId, resource.name)

    // Check if there's anything to suspend
    if (!hasWorkloads(stats)) {
      notifications.addNotification({
        id: crypto.randomUUID(),
        type: 'warning',
        title: 'Nothing to Suspend',
        message: `No active workloads found in "${resource.name}".`,
        createdAt: Date.now(),
        dismissed: false,
      })
      return { success: false, cancelled: true }
    }

    // ─────────────────────────────────────────────────────────────────────────
    // GitOps handling — FIRST, before suspend confirmation
    // ─────────────────────────────────────────────────────────────────────────
    let gitopsDisabled = false // Track for rollback on suspend failure
    let disabledArgocdApps: string[] = []
    let disabledFluxResources: { kustomizations: string[]; helmReleases: string[] } = {
      kustomizations: [],
      helmReleases: [],
    }

    if (gitops.hasAnyGitOps || gitopsDetectionIssues.length > 0) {
      const gitopsChoice = await dialogStore.showCustomDialog<GitOpsChoice>(
        'action.gitopsWarning',
        { namespace: resource.name, gitops, detectionIssues: gitopsDetectionIssues }
      )

      if (!gitopsChoice || gitopsChoice === 'cancel') {
        return { success: false, cancelled: true }
      }

      // Handle GitOps disable FIRST — collect-and-continue pattern
      console.log('[Suspend] gitopsChoice:', gitopsChoice)
      if (gitopsChoice !== 'proceed') {
        const shouldDisableArgoCD =
          gitopsChoice === 'disable_argocd' || gitopsChoice === 'disable_all'
        const shouldDisableFlux =
          gitopsChoice === 'disable_flux' || gitopsChoice === 'disable_all'

        console.log('[Suspend] shouldDisableArgoCD:', shouldDisableArgoCD)
        console.log('[Suspend] gitops.argocdApps:', JSON.stringify(gitops.argocdApps))

        const gitopsErrors: Array<{ name: string; error: string }> = []

        // Disable ArgoCD (collect-and-continue — doesn't throw)
        if (shouldDisableArgoCD && gitops.argocdApps.length > 0) {
          console.log('[Suspend] Calling disableArgoCD...')
          const argoResult = await namespaceAction.disableArgoCD(
            resource.clusterId,
            resource.name,
            gitops.argocdApps
          )
          disabledArgocdApps = argoResult.disabled
          gitopsErrors.push(...argoResult.errors)
          console.log('[Suspend] disableArgoCD returned:', argoResult)
        }

        // Disable Flux (collect-and-continue — doesn't throw)
        console.log('[Suspend] shouldDisableFlux:', shouldDisableFlux)
        console.log('[Suspend] gitops.fluxKustomizations:', JSON.stringify(gitops.fluxKustomizations))
        console.log('[Suspend] gitops.fluxHelmReleases:', JSON.stringify(gitops.fluxHelmReleases))
        if (shouldDisableFlux) {
          console.log('[Suspend] Calling disableFlux...')
          const fluxResult = await namespaceAction.disableFlux(
            resource.clusterId,
            resource.name,
            gitops.fluxKustomizations,
            gitops.fluxHelmReleases
          )
          disabledFluxResources = fluxResult.disabled
          gitopsErrors.push(...fluxResult.errors)
          console.log('[Suspend] disableFlux returned:', fluxResult)
        }

        // Check if any GitOps was successfully disabled
        const fluxNames = [
          ...disabledFluxResources.kustomizations,
          ...disabledFluxResources.helmReleases,
        ]
        const allDisabled = [...disabledArgocdApps, ...fluxNames]
        if (allDisabled.length > 0) {
          gitopsDisabled = true
        }

        // Handle partial failures — show dialog if some failed
        if (gitopsErrors.length > 0) {
          const errorList = gitopsErrors.map((e) => `• ${e.name}: ${e.error}`).join('\n')
          const continueChoice = await dialogStore.confirm({
            title: 'Some GitOps Failed to Disable',
            message:
              `Failed to disable:\n${errorList}\n\n` +
              `Do you want to continue suspending anyway?\n` +
              `Warning: GitOps may revert your changes.`,
            resourceNames: [resource.name],
            confirmLabel: 'Continue Anyway',
            secondaryLabel: 'Cancel',
            danger: true,
          })

          if (continueChoice !== 'confirm') {
            // User cancelled — rollback successfully disabled GitOps
            if (gitopsDisabled) {
              try {
                await namespaceAction.restoreGitOps(resource.clusterId, resource.name)
                notifications.addNotification({
                  id: crypto.randomUUID(),
                  type: 'info',
                  title: 'GitOps Restored',
                  message: 'GitOps settings restored after cancel.',
                  createdAt: Date.now(),
                  dismissed: false,
                })
              } catch (rollbackErr) {
                console.error('[GitOps] Rollback failed:', rollbackErr)
                notifications.addNotification({
                  id: crypto.randomUUID(),
                  type: 'error',
                  title: 'GitOps Rollback Failed',
                  message: `Manual intervention may be required: ${rollbackErr}`,
                  createdAt: Date.now(),
                  dismissed: false,
                })
              }
            }
            return { success: false, cancelled: true }
          }
          // User chose to continue despite partial failures
        }

        // Show success/partial notification for GitOps disable
        if (allDisabled.length > 0) {
          const hasErrors = gitopsErrors.length > 0
          notifications.addNotification({
            id: crypto.randomUUID(),
            type: hasErrors ? 'warning' : 'info',
            title: hasErrors ? 'GitOps Partially Disabled' : 'GitOps Disabled',
            message: `Disabled: ${allDisabled.join(', ')}` +
              (hasErrors ? ` (${gitopsErrors.length} failed)` : ''),
            createdAt: Date.now(),
            dismissed: false,
          })
        }
      }
    }

    // Show custom dialog with force cleanup checkbox
    const dialogResult = await dialogStore.showCustomDialog<{ forceCleanup: boolean }>(
      'action.suspendNamespace',
      { namespace: resource.name, stats }
    )

    if (!dialogResult) {
      // User cancelled suspend dialog — rollback GitOps if we disabled it
      if (gitopsDisabled) {
        try {
          await namespaceAction.restoreGitOps(resource.clusterId, resource.name)
          notifications.addNotification({
            id: crypto.randomUUID(),
            type: 'info',
            title: 'GitOps Restored',
            message: 'Suspend cancelled, GitOps settings restored.',
            createdAt: Date.now(),
            dismissed: false,
          })
        } catch (rollbackErr) {
          console.error('[GitOps] Rollback on cancel failed:', rollbackErr)
        }
      }
      return { success: false, cancelled: true }
    }

    // Execute with bulk progress (use 'bulk' ID — handled by ActionDialogs.vue)
    const allNames = [...workloadNames]
    if (dialogResult.forceCleanup) {
      allNames.push(FORCE_CLEANUP_ROW)
    }

    // A namespace an earlier Suspend marked (cancelled or partial) keeps its
    // mark whatever this run does: only a mark this run put is undone. Not
    // knowing counts as marked — nothing is undone then. A marked namespace's
    // stats are what this run goes on with (its time stays, its counts add up).
    let alreadyMarked = true
    let continues: SuspendStats | undefined
    try {
      alreadyMarked = await namespaceAction.isNamespaceSuspended(resource.clusterId, resource.name)
      if (alreadyMarked) {
        continues = await namespaceAction.getSuspendedStats(resource.clusterId, resource.name)
          .catch(() => emptyStats())
      }
    } catch {
      // Not known: marked, and a fresh mark
    }

    // Cancel stops it where it is (useNamespaceAction.suspend): what was
    // suspended stays, the namespace stays marked, nothing else is touched.
    const controller = new AbortController()
    const showProgress = allNames.length > 1
    if (showProgress) {
      dialogStore.startBulkProgress(BULK_PROGRESS_ID, 'Suspending Namespace', allNames, () => controller.abort())
    }

    try {
      const result = await namespaceAction.suspend(
        resource.clusterId,
        resource.name,
        workloads,
        cleanupItems,
        (update) => {
          if (showProgress) {
            dialogStore.updateBulkNodeStatus(
              BULK_PROGRESS_ID,
              update.resourceName,
              suspendRowStatus(update.status),
              update.error ?? update.note
            )
          }
        },
        { forceCleanup: dialogResult.forceCleanup, signal: controller.signal, continues }
      )
      if (showProgress) {
        dialogStore.finishBulkProgress(BULK_PROGRESS_ID, { kind: result.cancelled ? 'cancelled' : 'completed' })
      }

      // Not marked: the run stopped before its first object, nothing to keep
      // GitOps off for.
      if (!result.marked) {
        notify('error', 'Suspend failed', errorList(result.errors))
        if (gitopsDisabled) {
          await restoreGitOpsNoticed(resource.clusterId, resource.name, 'Suspend failed, GitOps settings restored.')
        }
        return { success: false }
      }

      const errors = result.errors.length > 0 ? `\n${errorList(result.errors)}` : ''
      const changedNothing = (result.cancelled || !result.success) && suspendedNothing(result)

      // Changed nothing, on a namespace an earlier Suspend marked: its mark and
      // GitOps stay as that run left them.
      if (changedNothing && alreadyMarked) {
        notify(errors ? 'error' : 'warning', result.cancelled ? 'Suspend cancelled' : 'Suspend failed',
          `${resource.name}: nothing more was suspended; the namespace stays suspended.${errors}`)
        return result.cancelled ? { success: false, cancelled: true } : { success: false }
      }

      // Cancelled or failed before any workload was suspended: undone in full.
      if (changedNothing) {
        await rollBackEmptySuspend(resource.clusterId, resource.name, gitopsDisabled)
        if (result.cancelled) {
          notify(errors ? 'error' : 'info', 'Suspend cancelled',
            `${resource.name}: nothing was suspended, the namespace is left as it was.${errors}`)
          return { success: false, cancelled: true }
        }
        notify('error', 'Suspend failed', `${resource.name}: nothing was suspended.${errors}`)
        return { success: false }
      }

      // Cancelled with workloads suspended: they stay so, and GitOps stays
      // off with them.
      if (result.cancelled) {
        notify(errors ? 'error' : 'warning', 'Suspend cancelled',
          `${resource.name}: ${formatStats(result.stats)} suspended. ` +
            `The namespace stays suspended: suspend it again to go on, or resume it.${errors}`)
        return { success: false, cancelled: true }
      }

      if (result.stats.failed > 0) {
        // Partial: what was suspended stays so, GitOps stays off with it.
        notify('warning', 'Partial suspend',
          `${resource.name}: ${formatStats(result.stats)} suspended, ${result.stats.failed} failed.${errors}`)
      } else {
        notify('success', 'Namespace suspended', `${resource.name}: ${formatStats(result.stats)}`)
      }

      return { success: result.success }
    } catch (err) {
      if (showProgress) {
        dialogStore.finishBulkProgress(BULK_PROGRESS_ID, {
          kind: 'failed',
          message: err instanceof Error ? err.message : String(err),
        })
      }
      // Suspend failed — rollback GitOps if we disabled it
      if (gitopsDisabled) {
        await restoreGitOpsNoticed(resource.clusterId, resource.name, 'Suspend failed, GitOps settings restored.')
      }
      notify('error', 'Suspend failed', err instanceof Error ? err.message : 'Unknown error')
      return { success: false, message: String(err) }
    }
  }

  /**
   * Resume namespace — restore original replica counts
   */
  async function resumeNamespace(
    resources: ResourceRef[]
  ): Promise<ActionResult> {
    const resource = resources[0]

    // Get suspended workloads with live count (avoids stale annotation stats)
    // collectResources with onlySuspended=true returns actual suspended workloads
    const { stats, names: workloadNames, workloads } = await namespaceAction.collectResources(
      resource.clusterId,
      resource.name,
      true // onlySuspended = true
    )

    if (!hasWorkloads(stats)) {
      // Check if namespace has stale vortilis.com/suspended annotation
      const isSuspended = await namespaceAction.isNamespaceSuspended(
        resource.clusterId,
        resource.name
      )

      if (isSuspended) {
        // Namespace marked as suspended but workloads don't have annotations
        // (e.g., workloads were recreated or annotations removed manually)
        // Clean up namespace annotations
        await namespaceAction.clearSuspendedState(resource.clusterId, resource.name)
        notify('info', 'Namespace Cleared',
          `Stale suspend state cleared from "${resource.name}" (no suspended workloads found).`)
        // GitOps a Suspend turned off comes back with the cleared mark.
        if (await namespaceAction.isGitOpsSuspended(resource.clusterId, resource.name)) {
          await restoreGitOpsNoticed(resource.clusterId, resource.name, 'GitOps sync settings restored.')
        }
        return { success: true }
      }

      notifications.addNotification({
        id: crypto.randomUUID(),
        type: 'warning',
        title: 'Nothing to Resume',
        message: `No suspended workloads found in "${resource.name}".`,
        createdAt: Date.now(),
        dismissed: false,
      })
      return { success: false, cancelled: true }
    }

    // Check if GitOps was suspended (for confirmation message AND restore decision)
    const gitopsSuspended = await namespaceAction.isGitOpsSuspended(
      resource.clusterId,
      resource.name
    )

    // Confirmation (includes GitOps restore info if applicable)
    const confirmResult = await dialogStore.confirm({
      title: 'Resume Namespace?',
      message:
        `Restore workloads in "${resource.name}" to original state?\n\n` +
        resumeLines(stats) +
        (gitopsSuspended ? `\n🔄 GitOps will be restored automatically.` : '') +
        `\nWorkloads started meanwhile are left as they are.`,
      resourceNames: [resource.name],
      confirmLabel: 'Resume',
      warning: true,
    })

    if (confirmResult !== 'confirm') {
      return { success: false, cancelled: true }
    }

    // Execute with bulk progress (use 'bulk' ID — handled by ActionDialogs.vue)

    // Cancel stops it where it is (useNamespaceAction.resume): what was
    // resumed stays so, the rest stays suspended for the next Resume.
    const controller = new AbortController()
    const showProgress = workloadNames.length > 1
    if (showProgress) {
      dialogStore.startBulkProgress(BULK_PROGRESS_ID, 'Resuming Namespace', workloadNames, () => controller.abort())
    }

    try {
      const result = await namespaceAction.resume(
        resource.clusterId,
        resource.name,
        workloads,
        (update) => {
          if (showProgress) {
            dialogStore.updateBulkNodeStatus(
              BULK_PROGRESS_ID,
              update.resourceName,
              suspendRowStatus(update.status),
              update.error ?? update.note
            )
          }
        },
        { signal: controller.signal }
      )
      if (showProgress) {
        dialogStore.finishBulkProgress(BULK_PROGRESS_ID, { kind: result.cancelled ? 'cancelled' : 'completed' })
      }

      const errors = result.errors.length > 0 ? `\n${errorList(result.errors)}` : ''
      // GitOps stays off while the namespace keeps its mark (a cancel or an
      // error leaves it): turned on, it would sync back what is still suspended.
      const gitopsNote = gitopsSuspended ? ' GitOps stays off until it is resumed in full.' : ''

      if (result.cancelled) {
        notify(errors ? 'error' : 'warning', 'Resume cancelled',
          `${resource.name}: ${formatStats(result.stats)} resumed. ` +
            `The rest stays suspended: resume the namespace again to go on.${gitopsNote}${errors}`)
        return { success: false, cancelled: true }
      }

      if (result.stats.failed > 0) {
        notify('warning', 'Partial resume',
          `${resource.name}: ${formatStats(result.stats)} resumed, ${result.stats.failed} failed.${gitopsNote}${errors}`)
        return { success: false }
      }

      // Everything came back but the mark stayed: GitOps stays off with it
      if (!result.success) {
        notify('warning', 'Namespace resumed',
          `${resource.name}: ${formatStats(result.stats)} resumed, but the namespace's mark could not be cleared.` +
            `${gitopsNote}${errors}`)
        return { success: false }
      }

      notify('success', 'Namespace resumed', `${resource.name}: ${formatStats(result.stats)}`)
      // The mark is cleared: GitOps a Suspend turned off comes back on.
      if (gitopsSuspended) {
        await restoreGitOpsNoticed(resource.clusterId, resource.name, 'GitOps sync settings restored.')
      }
      return { success: true }
    } catch (err) {
      if (showProgress) {
        dialogStore.finishBulkProgress(BULK_PROGRESS_ID, {
          kind: 'failed',
          message: err instanceof Error ? err.message : String(err),
        })
      }
      notifications.addNotification({
        id: crypto.randomUUID(),
        type: 'error',
        title: 'Resume failed',
        message: err instanceof Error ? err.message : 'Unknown error',
        createdAt: Date.now(),
        dismissed: false,
      })
      return { success: false, message: String(err) }
    }
  }

  return {
    suspendNamespace: heldForReload(suspendNamespace),
    resumeNamespace: heldForReload(resumeNamespace),
  }
}

/**
 * The action holds the reload guard (lib/reloadGuard.ts) from its first step
 * to its last, not only while its streams run: Suspend turns GitOps off before
 * it asks, and a reload between that and the end would leave it off.
 */
function heldForReload(action: (resources: ResourceRef[]) => Promise<ActionResult>) {
  return async (resources: ResourceRef[]): Promise<ActionResult> => {
    const release = holdReload()
    try {
      return await action(resources)
    } finally {
      release()
    }
  }
}
