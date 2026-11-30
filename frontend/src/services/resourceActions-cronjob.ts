/**
 * resourceActions-cronjob.ts — CronJob resource actions.
 *
 * Actions: triggerCronJob, suspendCronJob, resumeCronJob
 * All use streaming API via useCronJobAction composable.
 *
 * suspend/resume share 85% of code and are deduplicated via
 * internal executeSuspendResume() helper.
 */
import type { Router } from 'vue-router'
import type { ActionContext, ActionResult, ResourceRef } from './resourceActions-types'
import type { useCronJobAction } from '@/composables/useCronJobAction'
import type { CronJobActionUpdate } from '@/services/adapters/types'
import { progressKeyOf } from '@/stores/actionDialogsStore'
import { BULK_PROGRESS_ID, progressStatusOf, runWithBulkProgressIfMany } from '@/composables/bulkProgressRun'
import { buildResourcePath } from '@/stores/contextStore'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform, cronJobSuspendCommands, triggerCronJobCommands } from '@/lib/kubectlEquivalent'

// =============================================================================
// Context
// =============================================================================

interface CronJobContext extends ActionContext {
  cronJobAction: ReturnType<typeof useCronJobAction>
  router: Router
}

// =============================================================================
// Factory
// =============================================================================

/**
 * Create CronJob actions bound to the given context.
 */
export function createCronJobActions(ctx: CronJobContext) {
  const { dialogStore, notifications, cronJobAction, router, toKeyboardRef } = ctx

  // ───────────────────────────────────────────────────────────────────────────
  // Internal: shared pattern for suspend/resume
  // ───────────────────────────────────────────────────────────────────────────

  async function executeSuspendResume(
    resources: ResourceRef[],
    config: {
      /** Suspend (true) or resume (false): the kubectl equivalent's patch. */
      suspend: boolean
      confirmTitle: string
      confirmTitlePlural: string
      confirmMessage: string
      confirmLabel: string
      bulkProgressTitle: string
      executeMethod: typeof cronJobAction.suspend
      successSingular: string
      successPlural: string
      failTitle: string
      errorTitle: string
    }
  ): Promise<ActionResult> {
    const confirmResult = await dialogStore.confirm({
      title: resources.length > 1 ? config.confirmTitlePlural : config.confirmTitle,
      message: config.confirmMessage,
      resourceNames: resources.map((r) => r.name),
      confirmLabel: config.confirmLabel,
      kubectlCommands: cronJobSuspendCommands(resources, config.suspend, contextOfPlatform(isDesktopMode())),
    })

    if (confirmResult !== 'confirm') {
      return { success: false, cancelled: true }
    }

    const refs = resources.map(toKeyboardRef)
    // 2+ CronJobs run under the bulk progress dialog, with its Cancel.
    const showBulkProgress = refs.length > 1
    // The CronJobs the stream reported done: the success notice names only
    // them (a name alone may also be one that failed in another namespace)
    const succeeded: string[] = []
    const onUpdate = (update: CronJobActionUpdate, namespace: string) => {
      if (update.case !== 'cronjobStatus') return
      const status = update.value
      if (status.status === 'SUCCESS') succeeded.push(status.cronjobName)
      if (!showBulkProgress) return
      dialogStore.updateBulkNodeStatus(
        BULK_PROGRESS_ID,
        progressKeyOf({ resourceType: refs[0].resourceType, namespace, name: status.cronjobName }),
        progressStatusOf(status.status),
        status.errorMessage
      )
    }

    try {
      const run = await runWithBulkProgressIfMany(dialogStore, config.bulkProgressTitle, refs, (signal) =>
        config.executeMethod(refs, onUpdate, signal))
      // A cancelled run is told by the dialog, which stays with its result.
      if (run.kind === 'cancelled') return { success: false, cancelled: true }
      if (run.kind === 'failed') throw run.error
      const summary = run.value

      if (summary.successful > 0) {
        notifications.addNotification({
          id: crypto.randomUUID(),
          type: 'success',
          title:
            summary.successful === 1
              ? config.successSingular
              : `${summary.successful} ${config.successPlural}`,
          message: succeeded.join(', '),
          createdAt: Date.now(),
          dismissed: false,
        })
      }

      if (summary.failed > 0) {
        const failedMessage =
          summary.failedTargets.length > 0
            ? summary.failedTargets.join(', ')
            : `${summary.failed} operation(s) failed`
        notifications.addNotification({
          id: crypto.randomUUID(),
          type: 'error',
          title: `${summary.failed} ${config.failTitle}`,
          message: failedMessage,
          createdAt: Date.now(),
          dismissed: false,
        })
      }

      return { success: summary.failed === 0 }
    } catch (err) {
      notifications.addNotification({
        id: crypto.randomUUID(),
        type: 'error',
        title: config.errorTitle,
        message: err instanceof Error ? err.message : 'Unknown error',
        createdAt: Date.now(),
        dismissed: false,
      })
      return { success: false, message: err instanceof Error ? err.message : 'Unknown error' }
    }
  }

  // ───────────────────────────────────────────────────────────────────────────
  // Public: triggerCronJob (unique logic — collects created job names)
  // ───────────────────────────────────────────────────────────────────────────

  /**
   * Trigger CronJobs - create Jobs from CronJob templates.
   * Shows confirmation dialog, collects created job names for navigation.
   */
  async function triggerCronJob(resources: ResourceRef[]): Promise<ActionResult> {
    const confirmResult = await dialogStore.confirm({
      title: resources.length > 1 ? 'Trigger CronJobs?' : 'Trigger CronJob?',
      message: `Create Jobs from ${resources.length} CronJob(s)?`,
      resourceNames: resources.map((r) => r.name),
      confirmLabel: 'Trigger',
      kubectlCommands: triggerCronJobCommands(resources, contextOfPlatform(isDesktopMode())),
    })

    if (confirmResult !== 'confirm') {
      return { success: false, cancelled: true }
    }

    const createdJobs: Array<{ name: string; namespace: string; cronJobName: string }> = []
    const refs = resources.map(toKeyboardRef)
    // 2+ CronJobs run under the bulk progress dialog, with its Cancel.
    const showBulkProgress = refs.length > 1
    const onUpdate = (update: CronJobActionUpdate, namespace: string) => {
      if (update.case !== 'cronjobStatus') return
      const status = update.value
      if (status.createdJobName) {
        createdJobs.push({
          name: status.createdJobName,
          namespace,
          cronJobName: status.cronjobName,
        })
      }
      if (showBulkProgress) {
        dialogStore.updateBulkNodeStatus(
          BULK_PROGRESS_ID,
          progressKeyOf({ resourceType: refs[0].resourceType, namespace, name: status.cronjobName }),
          progressStatusOf(status.status),
          status.errorMessage
        )
      }
    }

    try {
      const run = await runWithBulkProgressIfMany(dialogStore, 'Triggering CronJobs', refs, (signal) =>
        cronJobAction.trigger(refs, onUpdate, signal))
      // A cancelled run is told by the dialog, which stays with its result.
      if (run.kind === 'cancelled') return { success: false, cancelled: true }
      if (run.kind === 'failed') throw run.error
      const summary = run.value

      // Notify success
      if (summary.successful === 1 && createdJobs[0]) {
        const job = createdJobs[0]
        notifications.addNotification({
          id: crypto.randomUUID(),
          type: 'success',
          title: 'Job created',
          message: job.name,
          action: {
            label: 'View Job',
            handler: () =>
              router.push(buildResourcePath({
                clusterId: resources[0].clusterId,
                resourceType: 'jobs',
                name: job.name,
                namespace: job.namespace,
              })),
          },
          createdAt: Date.now(),
          dismissed: false,
        })
      } else if (summary.successful > 0) {
        notifications.addNotification({
          id: crypto.randomUUID(),
          type: 'success',
          title: `${summary.successful} Job(s) created`,
          message: createdJobs.map((j) => j.name).join(', '),
          createdAt: Date.now(),
          dismissed: false,
        })
      }

      // Notify failures
      if (summary.failed > 0) {
        const failedMessage =
          summary.failedTargets.length > 0
            ? summary.failedTargets.join(', ')
            : `${summary.failed} operation(s) failed`
        notifications.addNotification({
          id: crypto.randomUUID(),
          type: 'error',
          title: `${summary.failed} trigger(s) failed`,
          message: failedMessage,
          createdAt: Date.now(),
          dismissed: false,
        })
      }

      return { success: summary.failed === 0 }
    } catch (err) {
      notifications.addNotification({
        id: crypto.randomUUID(),
        type: 'error',
        title: 'Trigger failed',
        message: err instanceof Error ? err.message : 'Unknown error',
        createdAt: Date.now(),
        dismissed: false,
      })
      return { success: false, message: err instanceof Error ? err.message : 'Unknown error' }
    }
  }

  // ───────────────────────────────────────────────────────────────────────────
  // Public: suspendCronJob / resumeCronJob (via shared helper)
  // ───────────────────────────────────────────────────────────────────────────

  /**
   * Suspend CronJobs - pause scheduling.
   */
  function suspendCronJob(resources: ResourceRef[]): Promise<ActionResult> {
    return executeSuspendResume(resources, {
      suspend: true,
      confirmTitle: 'Suspend CronJob?',
      confirmTitlePlural: 'Suspend CronJobs?',
      confirmMessage: `Suspend ${resources.length} CronJob(s)? New jobs won't be scheduled.`,
      confirmLabel: 'Suspend',
      bulkProgressTitle: 'Suspending CronJobs',
      executeMethod: cronJobAction.suspend,
      successSingular: 'CronJob suspended',
      successPlural: 'CronJob(s) suspended',
      failTitle: 'suspend(s) failed',
      errorTitle: 'Suspend failed',
    })
  }

  /**
   * Resume CronJobs - resume scheduling.
   */
  function resumeCronJob(resources: ResourceRef[]): Promise<ActionResult> {
    return executeSuspendResume(resources, {
      suspend: false,
      confirmTitle: 'Resume CronJob?',
      confirmTitlePlural: 'Resume CronJobs?',
      confirmMessage: `Resume ${resources.length} CronJob(s)? Scheduling will restart.`,
      confirmLabel: 'Resume',
      bulkProgressTitle: 'Resuming CronJobs',
      executeMethod: cronJobAction.resume,
      successSingular: 'CronJob resumed',
      successPlural: 'CronJob(s) resumed',
      failTitle: 'resume(s) failed',
      errorTitle: 'Resume failed',
    })
  }

  return {
    triggerCronJob,
    suspendCronJob,
    resumeCronJob,
  }
}
