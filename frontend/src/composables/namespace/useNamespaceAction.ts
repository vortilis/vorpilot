/**
 * useNamespaceAction — namespace Suspend and Resume on Scout's bulk actions.
 *
 * Suspend marks the namespace, then runs Scout's workload SUSPEND per kind
 * (Deployments, StatefulSets, orphan ReplicaSets, DaemonSets: a few groups at
 * a time on the bulk limits, SCOUT_BULK_ACTION_*), CronJob SUSPEND, and bulk
 * DELETE of running Jobs and orphan pods; Resume runs workload and CronJob
 * RESUME and, when all went back, removes the mark. The annotations are those
 * of the workload actions: a workload either suspended comes back with either
 * Resume. HPAs are left alone: an HPA does not scale a target at 0, and works
 * again once Resume brings it up.
 *
 * Cancel (options.signal) stops where the run is and loses nothing: Scout
 * starts no further object, what was done stays done and the namespace stays
 * marked, so Suspend or Resume can go on. Nothing throws once the namespace is
 * marked: a group's failure lands on its rows and in the result's errors.
 */
import { useScoutClient } from '@/services/scoutClient'
import { useWorkloadAction, type WorkloadUpdateHandler } from '@/composables/useWorkloadAction'
import { useCronJobAction, type CronJobUpdateCallback } from '@/composables/useCronJobAction'
import { useBulkAction } from '@/composables/useBulkAction'
import { isBulkAbort } from '@/composables/bulkGroups'
import type { ResourceRef } from '@/composables/keyboard/types'
import type { BulkActionUpdate } from '@/services/adapters/types'
import type {
  SuspendStats,
  SuspendResult,
  SuspendUpdate,
  WorkloadItem,
  CleanupItem,
  SuspendOptions,
} from './types'
import { continuedStats, emptyStats, progressRowName } from './types'
import { addAnnotations, removeAnnotations } from './annotations'
import { collectResources, getSuspendedStats } from './collect'
import { disableArgoCD, disableFlux, restoreGitOps, isGitOpsSuspended } from './gitops-operations'
import { ANN_SUSPENDED, ANN_SUSPENDED_AT, ANN_SUSPEND_STATS } from '@/constants/annotations'

/** The progress row of force cleanup */
export const FORCE_CLEANUP_ROW = '(force cleanup)'

/** Grace period of the Jobs and orphan pods Suspend deletes */
const CLEANUP_GRACE_SECONDS = 30

/** Which stat an object of each type counts in */
const STAT_OF: Record<WorkloadItem['_type'] | CleanupItem['_type'], keyof SuspendStats> = {
  deployments: 'deployments',
  statefulsets: 'statefulsets',
  replicasets: 'replicasets',
  daemonsets: 'daemonsets',
  cronjobs: 'cronjobs',
  jobs: 'jobs',
  pods: 'orphanPods',
}

/**
 * One run's bookkeeping: its rows' progress (reported through onProgress),
 * stats and errors, and the rows a cancel caught in progress.
 */
function createRun(onProgress: (update: SuspendUpdate) => void) {
  const stats = emptyStats()
  const errors: SuspendResult['errors'] = []
  const inFlight = new Set<string>()
  const finished = new Set<string>()
  // Rows a failed group left in progress: failed, but their write may have
  // gone through before the stream broke
  let uncertain = 0
  return {
    stats,
    errors,
    finished,
    begin(row: string) {
      if (finished.has(row) || inFlight.has(row)) return
      inFlight.add(row)
      onProgress({ resourceName: row, status: 'in_progress' })
    },
    /** A success; counted in stat when it changed something */
    succeed(row: string, stat: keyof SuspendStats | null, note?: string) {
      inFlight.delete(row)
      finished.add(row)
      if (stat) stats[stat]++
      onProgress({ resourceName: row, status: 'success', note })
    },
    fail(row: string, error: string) {
      inFlight.delete(row)
      finished.add(row)
      errors.push({ resource: row, error })
      stats.failed++
      onProgress({ resourceName: row, status: 'error', error })
    },
    /** A failed group: its rows without a result fail with its error */
    failUnfinished(rows: string[], error: string) {
      for (const row of rows) {
        if (finished.has(row)) continue
        if (inFlight.has(row)) uncertain++
        this.fail(row, error)
      }
    },
    /** Rows whose change may have gone through: caught by a cancel or a broken stream */
    unsettled: () => inFlight.size + uncertain,
  }
}

type Run = ReturnType<typeof createRun>

/** A workload's ref for Scout's workload and CronJob actions */
function refOf(clusterId: string, namespace: string, item: { _type: string; metadata: { name: string } }): ResourceRef {
  return { uid: '', clusterId, namespace, name: item.metadata.name, resourceType: item._type }
}

export function useNamespaceAction() {
  const client = useScoutClient()
  const workloadAction = useWorkloadAction()
  const cronJobAction = useCronJobAction()
  const bulkAction = useBulkAction()

  /**
   * Run one step (one action over its groups). Returns false when a cancel
   * ended it; a failure lands on the step's rows without a result.
   */
  async function step(run: Run, rows: string[], execute: () => Promise<unknown>, signal?: AbortSignal): Promise<boolean> {
    try {
      await execute()
      return true
    } catch (err) {
      if (signal?.aborted || isBulkAbort(err)) return false
      run.failUnfinished(rows, err instanceof Error ? err.message : String(err))
      return true
    }
  }

  /** Workload updates onto their rows; only an applied change counts */
  function workloadUpdates(run: Run): WorkloadUpdateHandler {
    return (update, target) => {
      if (update.case !== 'workloadStatus') return
      const status = update.value
      const type = target.resourceType as WorkloadItem['_type']
      const row = progressRowName({ _type: type, metadata: { name: status.workloadName } })
      if (status.status === 'SUCCESS') {
        run.succeed(row, status.change === 'APPLIED' || status.change === undefined ? STAT_OF[type] : null, status.note)
      } else if (status.status === 'FAILED') {
        run.fail(row, status.errorMessage ?? 'failed')
      } else {
        run.begin(row)
      }
    }
  }

  /** CronJob updates onto their rows */
  function cronJobUpdates(run: Run): CronJobUpdateCallback {
    return (update) => {
      if (update.case !== 'cronjobStatus') return
      const status = update.value
      const row = progressRowName({ _type: 'cronjobs', metadata: { name: status.cronjobName } })
      if (status.status === 'SUCCESS') run.succeed(row, 'cronjobs')
      else if (status.status === 'FAILED') run.fail(row, status.errorMessage ?? 'failed')
      else run.begin(row)
    }
  }

  /** Bulk DELETE updates onto their rows (a result is a success or a message) */
  function deleteUpdates(run: Run): (update: BulkActionUpdate) => void {
    return (update) => {
      if (!update.resourceName || !update.resourceType) return
      const type = update.resourceType as CleanupItem['_type']
      const row = progressRowName({ _type: type, metadata: { name: update.resourceName } })
      if (update.success) run.succeed(row, STAT_OF[type])
      else if (update.message) run.fail(row, update.message)
      else run.begin(row)
    }
  }

  /**
   * Suspend namespace: mark it, stop its workloads (each recording what brings
   * it back), suspend its CronJobs, delete its running Jobs and orphan pods.
   *
   * @param workloads - from collectResources(): what to stop
   * @param cleanupItems - Jobs and orphan pods to delete (not restored on Resume)
   * @param options - forceCleanup: delete every pod left, at once; signal: Cancel
   */
  async function suspend(
    clusterId: string,
    namespace: string,
    workloads: WorkloadItem[],
    cleanupItems: CleanupItem[],
    onProgress: (update: SuspendUpdate) => void,
    options?: SuspendOptions
  ): Promise<SuspendResult> {
    const signal = options?.signal

    // The mark first: without it Resume would not know the namespace. Keeps
    // the namespace's other annotations (merge patch). A run that continues
    // an earlier Suspend keeps that one's time and stats.
    const earlier = options?.continues
    try {
      await addAnnotations(clusterId, '', 'namespaces', namespace, earlier
        ? { [ANN_SUSPENDED]: 'true' }
        : {
            [ANN_SUSPENDED]: 'true',
            [ANN_SUSPENDED_AT]: new Date().toISOString(),
            [ANN_SUSPEND_STATS]: JSON.stringify(emptyStats()),
          })
    } catch (err) {
      return {
        success: false,
        stats: emptyStats(),
        errors: [{ resource: namespace, error: `Failed to mark namespace: ${err}` }],
        marked: false,
      }
    }
    if (workloads.length === 0 && cleanupItems.length === 0 && !options?.forceCleanup) {
      return { success: true, stats: emptyStats(), errors: [], marked: true }
    }

    const run = createRun(onProgress)
    const replicaBased = workloads.filter((w) => w._type !== 'cronjobs')
    const cronjobs = workloads.filter((w) => w._type === 'cronjobs')
    const rowsOf = (items: Array<WorkloadItem | CleanupItem>) => items.map(progressRowName)
    const totalRows = workloads.length + cleanupItems.length + (options?.forceCleanup ? 1 : 0)
    let aborted = false

    // Workloads: a count Scout cannot record fails the workload instead of
    // stopping it unrecorded — Resume would never bring it back
    if (replicaBased.length > 0 && !signal?.aborted) {
      aborted = !(await step(run, rowsOf(replicaBased), () => workloadAction.executeSuspend(
        replicaBased.map((w) => refOf(clusterId, namespace, w)), workloadUpdates(run), signal, true), signal))
    }
    if (cronjobs.length > 0 && !aborted && !signal?.aborted) {
      aborted = !(await step(run, rowsOf(cronjobs), () => cronJobAction.suspend(
        cronjobs.map((w) => refOf(clusterId, namespace, w)), cronJobUpdates(run), signal), signal))
    }
    if (cleanupItems.length > 0 && !aborted && !signal?.aborted) {
      aborted = !(await step(run, rowsOf(cleanupItems), () => bulkAction.executeDelete(
        cleanupItems.map((c) => refOf(clusterId, namespace, c)),
        { gracePeriodSeconds: CLEANUP_GRACE_SECONDS }, deleteUpdates(run), signal), signal))
    }
    if (options?.forceCleanup && !aborted && !signal?.aborted) {
      aborted = !(await forceCleanup(run, clusterId, namespace, signal))
    }
    aborted = aborted || signal?.aborted === true

    // The stats of what was done, once — with an earlier run's added up (a
    // failure here leaves the earlier stats; the workloads carry their own
    // records)
    const recorded = earlier ? continuedStats(earlier, run.stats) : run.stats
    try {
      await addAnnotations(clusterId, '', 'namespaces', namespace, { [ANN_SUSPEND_STATS]: JSON.stringify(recorded) })
    } catch (err) {
      console.warn(`[suspend] Could not record the stats of ${namespace}:`, err)
    }

    // A cancel after the last object left nothing undone: no cancel to report
    const interrupted = aborted && run.finished.size < totalRows
    return {
      success: run.errors.length === 0,
      stats: run.stats,
      errors: run.errors,
      cancelled: interrupted,
      marked: true,
      unsettled: run.unsettled(),
    }
  }

  /**
   * Force cleanup: delete every pod left in the namespace at once (grace 0).
   * Failures do not fail the run — a pod may already be terminating — but the
   * row says what was left. Returns false when a cancel ended it.
   */
  async function forceCleanup(run: Run, clusterId: string, namespace: string, signal?: AbortSignal): Promise<boolean> {
    run.begin(FORCE_CLEANUP_ROW)
    let note: string | undefined
    try {
      const pods = await client.listResources!({ clusterId, namespace, resourceType: 'pods' })
      const refs = pods.items.map((p) => refOf(clusterId, namespace,
        { _type: 'pods', metadata: { name: (p.metadata as { name: string }).name } }))
      if (refs.length > 0) {
        const summary = await bulkAction.executeDelete(refs, { force: true, gracePeriodSeconds: 0 }, undefined, signal)
        if (summary.failed > 0) note = `incomplete: ${summary.failed} pod(s) not deleted`
      }
    } catch (err) {
      if (signal?.aborted || isBulkAbort(err)) return false
      note = `incomplete: ${err instanceof Error ? err.message : String(err)}`
    }
    if (signal?.aborted) return false
    run.succeed(FORCE_CLEANUP_ROW, null, note)
    return true
  }

  /**
   * Resume namespace: bring back what Suspend stopped (workloads to what they
   * recorded, CronJobs it marked) and, when all came back, remove the mark.
   *
   * @param workloads - from collectResources(onlySuspended=true)
   */
  async function resume(
    clusterId: string,
    namespace: string,
    workloads: WorkloadItem[],
    onProgress: (update: SuspendUpdate) => void,
    options?: { signal?: AbortSignal }
  ): Promise<SuspendResult> {
    const signal = options?.signal
    const run = createRun(onProgress)
    const replicaBased = workloads.filter((w) => w._type !== 'cronjobs')
    const cronjobs = workloads.filter((w) => w._type === 'cronjobs')
    let aborted = false

    // No default count: a workload whose record vanished meanwhile is left as it is
    if (replicaBased.length > 0 && !signal?.aborted) {
      aborted = !(await step(run, replicaBased.map(progressRowName), () => workloadAction.executeResume(
        replicaBased.map((w) => refOf(clusterId, namespace, w)), undefined, workloadUpdates(run), signal), signal))
    }
    if (cronjobs.length > 0 && !aborted && !signal?.aborted) {
      aborted = !(await step(run, cronjobs.map(progressRowName), () => cronJobAction.resume(
        cronjobs.map((w) => refOf(clusterId, namespace, w)), cronJobUpdates(run), signal), signal))
    }
    aborted = aborted || signal?.aborted === true
    const interrupted = aborted && run.finished.size < workloads.length

    if (run.errors.length === 0 && !interrupted) {
      try {
        await removeAnnotations(clusterId, '', 'namespaces', namespace, [ANN_SUSPENDED, ANN_SUSPENDED_AT, ANN_SUSPEND_STATS])
      } catch (err) {
        run.errors.push({ resource: namespace, error: `Failed to clear the namespace's mark: ${err}` })
      }
    }

    return {
      success: run.errors.length === 0,
      stats: run.stats,
      errors: run.errors,
      cancelled: interrupted,
      unsettled: run.unsettled(),
    }
  }

  /**
   * Check if namespace has vortilis.com/suspended annotation.
   * More reliable than getSuspendedStats for detecting stale state.
   */
  async function isNamespaceSuspended(clusterId: string, namespace: string): Promise<boolean> {
    const nsRes = await client.getManifest!({
      clusterId,
      namespace: '', // cluster-scoped
      name: namespace,
      resourceType: 'namespaces',
      format: 'json',
    })
    const ns = JSON.parse(nsRes.manifest || '{}')
    return (ns.metadata as { annotations?: Record<string, string> })?.annotations?.[ANN_SUSPENDED] === 'true'
  }

  /**
   * Clear suspended state from namespace (annotations only).
   * Used when namespace has vortilis.com/suspended but nothing suspended in it.
   */
  async function clearSuspendedState(clusterId: string, namespace: string): Promise<void> {
    await removeAnnotations(clusterId, '', 'namespaces', namespace, [ANN_SUSPENDED, ANN_SUSPENDED_AT, ANN_SUSPEND_STATS])
  }

  return {
    collectResources,
    getSuspendedStats,
    isNamespaceSuspended,
    suspend,
    resume,
    clearSuspendedState,
    // GitOps
    disableArgoCD,
    disableFlux,
    restoreGitOps,
    isGitOpsSuspended,
  }
}
