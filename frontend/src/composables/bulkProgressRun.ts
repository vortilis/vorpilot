/**
 * bulkProgressRun - running a bulk operation under the shared bulk progress
 * dialog: one row per resource keyed by kind, namespace and name
 * (progressKeyOf), Cancel wired to the operation's AbortSignal, and the rows
 * it left without a result closed by how it ended. ActionDialogs (scale,
 * image, env, label, delete), Restart, Job retrigger and the CronJob actions
 * use it, so their rows and their updates always agree on the key.
 */
import {
  progressEntryOf,
  progressKeyOf,
  type ProgressItemStatus,
  type useActionDialogsStore,
} from '@/stores/actionDialogsStore'
import { isBulkAbort } from '@/composables/bulkGroups'
import type { WorkloadUpdateHandler } from '@/composables/useWorkloadAction'
import type { BulkActionCallback } from '@/services/adapters/types'

type DialogStore = ReturnType<typeof useActionDialogsStore>

/** The progress dialog the bulk actions share (ActionDialogs renders it) */
export const BULK_PROGRESS_ID = 'bulk'

/** How a run ended, for a caller that notifies */
export type BulkRunResult<T> =
  | { kind: 'completed'; value: T }
  | { kind: 'cancelled' }
  | { kind: 'failed'; error: unknown }

/**
 * Run an operation under the bulk progress dialog. The dialog's Cancel aborts
 * the signal run receives; whatever happens, the rows without a result are
 * closed (finishBulkProgress) and the outcome is returned, never thrown.
 */
export async function runWithBulkProgress<T>(
  store: DialogStore,
  title: string,
  resources: ReadonlyArray<{ resourceType: string; namespace?: string; name: string }>,
  run: (signal: AbortSignal) => Promise<T>
): Promise<BulkRunResult<T>> {
  const controller = new AbortController()
  store.startBulkProgress(BULK_PROGRESS_ID, title, resources.map(progressEntryOf), () => controller.abort())
  try {
    const value = await run(controller.signal)
    store.finishBulkProgress(BULK_PROGRESS_ID, { kind: 'completed' })
    return { kind: 'completed', value }
  } catch (error) {
    if (controller.signal.aborted || isBulkAbort(error)) {
      store.finishBulkProgress(BULK_PROGRESS_ID, { kind: 'cancelled' })
      return { kind: 'cancelled' }
    }
    store.finishBulkProgress(BULK_PROGRESS_ID, {
      kind: 'failed',
      message: error instanceof Error ? error.message : String(error),
    })
    return { kind: 'failed', error }
  }
}

/**
 * runWithBulkProgress for a selection of several resources; a single one runs
 * without the dialog (and so without its Cancel), its outcome returned alike.
 */
export async function runWithBulkProgressIfMany<T>(
  store: DialogStore,
  title: string,
  resources: ReadonlyArray<{ resourceType: string; namespace?: string; name: string }>,
  run: (signal?: AbortSignal) => Promise<T>
): Promise<BulkRunResult<T>> {
  if (resources.length > 1) return runWithBulkProgress(store, title, resources, run)
  try {
    return { kind: 'completed', value: await run(undefined) }
  } catch (error) {
    return { kind: 'failed', error }
  }
}

/** A stream's per-resource status as its progress row's */
export function progressStatusOf(status: 'PENDING' | 'IN_PROGRESS' | 'SUCCESS' | 'FAILED'): ProgressItemStatus {
  return status === 'SUCCESS' ? 'done' : status === 'FAILED' ? 'error' : 'in_progress'
}

/**
 * Puts a workload update on its row: its namespace and type come from its
 * group; a success's note ("already at 0"…) is the row's message.
 */
export function workloadProgressUpdater(store: DialogStore): WorkloadUpdateHandler {
  return (update, target) => {
    if (update.case !== 'workloadStatus') return
    const status = update.value
    store.updateBulkNodeStatus(
      BULK_PROGRESS_ID,
      progressKeyOf({ ...target, name: status.workloadName }),
      progressStatusOf(status.status),
      status.errorMessage ?? status.note
    )
  }
}

/**
 * Puts a delete or label update on its row. Only a success or a message is a
 * result: PENDING and IN_PROGRESS arrive as success=false without one.
 */
export function bulkProgressUpdater(store: DialogStore): BulkActionCallback {
  return (update) => {
    if (!update.resourceName) return
    store.updateBulkNodeStatus(
      BULK_PROGRESS_ID,
      progressKeyOf({
        resourceType: update.resourceType ?? '',
        namespace: update.resourceNamespace,
        name: update.resourceName,
      }),
      update.success ? 'done' : update.message ? 'error' : 'in_progress',
      update.message || undefined
    )
  }
}
