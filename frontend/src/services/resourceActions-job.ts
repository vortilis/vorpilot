/**
 * resourceActions-job.ts — Job resource actions.
 *
 * Actions: retriggerJob
 * Uses streaming API via useJobAction composable.
 * Collects created job names for "View Job" navigation.
 */
import type { Router } from 'vue-router'
import type { ActionContext, ActionResult, ResourceRef } from './resourceActions-types'
import type { useJobAction } from '@/composables/useJobAction'
import type { JobActionUpdate } from '@/services/adapters/types'
import { progressKeyOf } from '@/stores/actionDialogsStore'
import { BULK_PROGRESS_ID, progressStatusOf, runWithBulkProgressIfMany } from '@/composables/bulkProgressRun'
import { buildResourcePath } from '@/stores/contextStore'

// =============================================================================
// Context
// =============================================================================

interface JobActionContext extends ActionContext {
  jobAction: ReturnType<typeof useJobAction>
  router: Router
}

// =============================================================================
// Factory
// =============================================================================

/**
 * Create Job actions bound to the given context.
 */
export function createJobActions(ctx: JobActionContext) {
  const { dialogStore, notifications, jobAction, router, toKeyboardRef } = ctx

  // ───────────────────────────────────────────────────────────────────────────
  // Public: retriggerJob
  // ───────────────────────────────────────────────────────────────────────────

  /**
   * Retrigger Jobs - create new Jobs from completed/failed Job specs.
   * Shows confirmation dialog, collects created job names for navigation.
   */
  async function retriggerJob(resources: ResourceRef[]): Promise<ActionResult> {
    const confirmResult = await dialogStore.confirm({
      title: resources.length > 1 ? 'Retrigger Jobs?' : 'Retrigger Job?',
      message: `Re-run ${resources.length} Job(s)?`,
      resourceNames: resources.map((r) => r.name),
      confirmLabel: 'Retrigger',
    })

    if (confirmResult !== 'confirm') {
      return { success: false, cancelled: true }
    }

    const createdJobs: Array<{ name: string; namespace: string; sourceJobName: string }> = []
    const refs = resources.map(toKeyboardRef)
    // 2+ Jobs run under the bulk progress dialog, with its Cancel.
    const showBulkProgress = refs.length > 1
    const onUpdate = (update: JobActionUpdate, namespace: string) => {
      if (update.case !== 'jobStatus') return
      const status = update.value
      if (status.createdJobName) {
        createdJobs.push({
          name: status.createdJobName,
          namespace,
          sourceJobName: status.sourceJobName,
        })
      }
      if (showBulkProgress) {
        dialogStore.updateBulkNodeStatus(
          BULK_PROGRESS_ID,
          progressKeyOf({ resourceType: refs[0].resourceType, namespace, name: status.sourceJobName }),
          progressStatusOf(status.status),
          status.errorMessage
        )
      }
    }

    try {
      const run = await runWithBulkProgressIfMany(dialogStore, 'Retriggering Jobs', refs, (signal) =>
        jobAction.retrigger(refs, onUpdate, signal))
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
          title: `${summary.failed} retrigger(s) failed`,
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
        title: 'Retrigger failed',
        message: err instanceof Error ? err.message : 'Unknown error',
        createdAt: Date.now(),
        dismissed: false,
      })
      return { success: false, message: err instanceof Error ? err.message : 'Unknown error' }
    }
  }

  return {
    retriggerJob,
  }
}
