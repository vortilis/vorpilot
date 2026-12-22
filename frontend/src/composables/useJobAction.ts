/**
 * useJobAction - Composable for Job operations (Retrigger)
 *
 * Provides:
 * - retrigger() - create new Job from existing completed/failed Job
 * - Supports bulk operations across multiple namespaces
 * - Reactive isExecuting and error state
 *
 * Uses Scout API streaming for real-time progress updates. Groups Jobs by
 * namespace (one Scout request each), runs a few namespaces at a time
 * (bulkGroups.ts) and stops on an AbortSignal: Scout then starts no further
 * Job. A run holds the reload guard (lib/reloadGuard.ts) until it ends: on
 * Server a reload stops it half-way.
 */
import { ref } from 'vue'
import { holdReload } from '@/lib/reloadGuard'
import { useScoutClient } from '@/services/scoutClient'
import type { ResourceRef } from '@/composables/keyboard/types'
import type {
  JobActionType,
  JobActionUpdate,
  JobSummary,
} from '@/services/adapters/types'
import { rejectOnAbort, runBulkGroups } from '@/composables/bulkGroups'

/**
 * Callback receives raw streaming updates, with the namespace of the group
 * they came from: an update names the Job only, and two namespaces of one
 * selection may hold the same name.
 */
export type JobUpdateCallback = (update: JobActionUpdate, namespace: string) => void

export function useJobAction() {
  const client = useScoutClient()
  const isExecuting = ref(false)
  const error = ref<string | null>(null)

  /**
   * Group Jobs by namespace for per-namespace API calls.
   */
  function groupByNamespace(jobs: ResourceRef[]): Map<string, ResourceRef[]> {
    const groups = new Map<string, ResourceRef[]>()
    for (const job of jobs) {
      const ns = job.namespace || ''
      if (!groups.has(ns)) {
        groups.set(ns, [])
      }
      groups.get(ns)!.push(job)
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
    action: JobActionType,
    onUpdate?: JobUpdateCallback,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return new Promise((resolve, reject) => {
      let summary: JobSummary | null = null
      const stopListening = rejectOnAbort(signal, reject)

      client.executeJobAction!(
        {
          clusterId,
          namespace,
          action,
          names,
        },
        (update: JobActionUpdate) => {
          if (update.case === 'summary') {
            summary = update.value
          } else if (update.case === 'jobStatus' && onUpdate) {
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
   * Execute Job action (RETRIGGER).
   * Groups by namespace, runs a few namespaces at a time (bulkGroups.ts) and
   * returns the merged JobSummary when all complete. Rejects with the first
   * namespace's failure once all ended, or on signal (isBulkAbort).
   */
  async function executeAction(
    jobs: ResourceRef[],
    action: JobActionType,
    onUpdate?: JobUpdateCallback,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    if (!jobs.length) {
      throw new Error('No Jobs selected')
    }
    if (!client.executeJobAction) {
      throw new Error('Job actions not supported by current adapter')
    }

    isExecuting.value = true
    error.value = null
    const release = holdReload()

    try {
      const clusterId = jobs[0].clusterId
      return await runBulkGroups(
        [...groupByNamespace(jobs).entries()],
        ([namespace, items]) =>
          executeForNamespace(clusterId, namespace, items.map((j) => j.name), action, onUpdate, signal),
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
   * Retrigger Jobs - create new Jobs from completed/failed Job specs.
   */
  async function retrigger(
    jobs: ResourceRef[],
    onUpdate?: JobUpdateCallback,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return executeAction(jobs, 'RETRIGGER', onUpdate, signal)
  }

  return { retrigger, isExecuting, error }
}
