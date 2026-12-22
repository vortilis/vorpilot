/**
 * useCronJobAction - Composable for CronJob operations (Trigger, Suspend, Resume)
 *
 * Provides:
 * - trigger() - create Job from CronJob
 * - suspend() - pause CronJob scheduling
 * - resume() - resume CronJob scheduling
 * - All methods support bulk operations across multiple namespaces
 * - Reactive isExecuting and error state
 *
 * Uses Scout API streaming for real-time progress updates. Groups CronJobs
 * by namespace (one Scout request each), runs a few namespaces at a time
 * (bulkGroups.ts) and stops on an AbortSignal: Scout then starts no further
 * CronJob. A run holds the reload guard (lib/reloadGuard.ts) until it ends: on
 * Server a reload stops it half-way.
 */
import { ref } from 'vue'
import { holdReload } from '@/lib/reloadGuard'
import { useScoutClient } from '@/services/scoutClient'
import type { ResourceRef } from '@/composables/keyboard/types'
import type {
  CronJobActionType,
  CronJobActionUpdate,
  JobSummary,
} from '@/services/adapters/types'
import { rejectOnAbort, runBulkGroups } from '@/composables/bulkGroups'

/**
 * Callback receives raw streaming updates, with the namespace of the group
 * they came from: an update names the CronJob only, and two namespaces of one
 * selection may hold the same name.
 */
export type CronJobUpdateCallback = (update: CronJobActionUpdate, namespace: string) => void

export function useCronJobAction() {
  const client = useScoutClient()
  const isExecuting = ref(false)
  const error = ref<string | null>(null)

  /**
   * Group CronJobs by namespace for per-namespace API calls.
   */
  function groupByNamespace(cronjobs: ResourceRef[]): Map<string, ResourceRef[]> {
    const groups = new Map<string, ResourceRef[]>()
    for (const cj of cronjobs) {
      const ns = cj.namespace || ''
      if (!groups.has(ns)) {
        groups.set(ns, [])
      }
      groups.get(ns)!.push(cj)
    }
    return groups
  }

  /**
   * Execute action for a single namespace group. Settles on signal too: an
   * aborted stream reports nothing more.
   */
  function executeForNamespace(
    clusterId: string,
    namespace: string,
    names: string[],
    action: CronJobActionType,
    onUpdate?: CronJobUpdateCallback,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return new Promise((resolve, reject) => {
      let summary: JobSummary | null = null
      const stopListening = rejectOnAbort(signal, reject)

      client.executeCronJobAction!(
        {
          clusterId,
          namespace,
          action,
          names,
        },
        (update: CronJobActionUpdate) => {
          if (update.case === 'summary') {
            summary = update.value
          } else if (update.case === 'cronjobStatus' && onUpdate) {
            onUpdate(update, namespace)
          }
        },
        signal,
        () => {
          // onComplete
          stopListening()
          if (summary) {
            resolve(summary)
          } else {
            reject(new Error('No summary received'))
          }
        },
        (err: Error) => {
          stopListening()
          reject(err)
        }
      )
    })
  }

  /**
   * Execute CronJob action (TRIGGER, SUSPEND, RESUME).
   * Groups by namespace, runs a few namespaces at a time (bulkGroups.ts) and
   * returns the merged JobSummary when all complete. Rejects with the first
   * namespace's failure once all ended, or on signal (isBulkAbort).
   */
  async function executeAction(
    cronjobs: ResourceRef[],
    action: CronJobActionType,
    onUpdate?: CronJobUpdateCallback,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    if (!cronjobs.length) {
      throw new Error('No CronJobs selected')
    }
    if (!client.executeCronJobAction) {
      throw new Error('CronJob actions not supported by current adapter')
    }

    isExecuting.value = true
    error.value = null
    const release = holdReload()

    try {
      const clusterId = cronjobs[0].clusterId
      return await runBulkGroups(
        [...groupByNamespace(cronjobs).entries()],
        ([namespace, items]) =>
          executeForNamespace(clusterId, namespace, items.map((c) => c.name), action, onUpdate, signal),
        signal
      )
    } catch (err) {
      error.value = err instanceof Error ? err.message : 'Unknown error'
      throw err
    } finally {
      isExecuting.value = false
      release()
    }
  }

  /**
   * Trigger CronJobs - creates Jobs from CronJob templates.
   */
  async function trigger(
    cronjobs: ResourceRef[],
    onUpdate?: CronJobUpdateCallback,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return executeAction(cronjobs, 'TRIGGER', onUpdate, signal)
  }

  /**
   * Suspend CronJobs - pause scheduling (spec.suspend = true).
   */
  async function suspend(
    cronjobs: ResourceRef[],
    onUpdate?: CronJobUpdateCallback,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return executeAction(cronjobs, 'SUSPEND', onUpdate, signal)
  }

  /**
   * Resume CronJobs - resume scheduling (spec.suspend = false).
   */
  async function resume(
    cronjobs: ResourceRef[],
    onUpdate?: CronJobUpdateCallback,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return executeAction(cronjobs, 'RESUME', onUpdate, signal)
  }

  return { trigger, suspend, resume, isExecuting, error }
}
