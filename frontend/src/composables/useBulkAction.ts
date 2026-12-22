/**
 * useBulkAction - Composable for bulk operations (Delete, Label)
 *
 * Provides:
 * - executeDelete() - delete resources with optional force mode
 * - executeLabel() - add/remove labels on resources
 * - Both methods support mixed resource types across namespaces
 * - Reactive isExecuting and error state
 *
 * Groups resources by namespace+resourceType before API calls,
 * since Scout API accepts single namespace and resourceType per request.
 * Runs a few groups at a time (bulkGroups.ts) and stops on an AbortSignal:
 * each group's stream is cancelled and Scout starts no further resource.
 * A run holds the reload guard (lib/reloadGuard.ts) until it ends: on Server a
 * reload stops it half-way.
 */
import { ref } from 'vue'
import { holdReload } from '@/lib/reloadGuard'
import { useScoutClient } from '@/services/scoutClient'
import type { ResourceRef } from '@/composables/keyboard/types'
import type {
  BulkActionUpdate,
  BulkActionCallback,
  JobSummary,
  DeleteParams,
  LabelParams,
} from '@/services/adapters/types'
import { rejectOnAbort, runBulkGroups } from '@/composables/bulkGroups'

export function useBulkAction() {
  const client = useScoutClient()
  const isExecuting = ref(false)
  const error = ref<string | null>(null)

  /**
   * Group resources by namespace+resourceType for per-group API calls.
   * Key format: "namespace:resourceType"
   */
  function groupByNamespaceAndType(resources: ResourceRef[]): Map<string, ResourceRef[]> {
    const groups = new Map<string, ResourceRef[]>()
    for (const r of resources) {
      const key = `${r.namespace || ''}:${r.resourceType}`
      if (!groups.has(key)) {
        groups.set(key, [])
      }
      groups.get(key)!.push(r)
    }
    return groups
  }

  /**
   * Execute action for a single namespace+resourceType group.
   * Includes proper error handling, timeout cleanup, and dynamic timeouts;
   * on signal the group's stream is cancelled and the group rejects.
   */
  function executeForGroup(
    clusterId: string,
    namespace: string,
    resourceType: string,
    names: string[],
    actionType: 'DELETE' | 'LABEL',
    params: { deleteParams?: DeleteParams; labelParams?: LabelParams },
    onUpdate?: BulkActionCallback,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return new Promise((resolve, reject) => {
      let completed = false
      let failedCount = 0
      const failedTargets: string[] = []
      const startedAt = new Date()
      let timeoutHandle: ReturnType<typeof setTimeout> | null = null
      let cancelStream: (() => void) | null = null

      // Finalize helper to prevent double resolution and cleanup timeout
      const finalize = (summary: JobSummary | null, error: Error | null) => {
        if (completed) return
        completed = true
        if (timeoutHandle) clearTimeout(timeoutHandle)
        stopListening()
        error ? reject(error) : resolve(summary!)
      }
      const stopListening = rejectOnAbort(signal, (err) => {
        cancelStream?.()
        finalize(null, err)
      })

      try {
        cancelStream = client.executeBulkAction!(
          {
            clusterId,
            actionType,
            resources: names.map((name) => ({ namespace, resourceType, name })),
            ...params,
          },
          (update: BulkActionUpdate) => {
            try {
              // A stream that ended with an error sends no summary.
              if (update.error) {
                finalize(null, new Error(update.error))
                return
              }

              // The group's type, so a caller can tell same-named resources of two kinds apart.
              onUpdate?.({ ...update, resourceType })

              // Only count as failed if there's an error message (terminal FAILED status)
              // Skip PENDING/IN_PROGRESS updates where success=false but no error
              if (!update.success && update.resourceName && update.message) {
                failedCount++
                failedTargets.push(`${namespace}/${update.resourceName}`)
              }

              if (update.completed) {
                const summary: JobSummary = {
                  totalTargets: update.totalCount,
                  successful: update.totalCount - failedCount,
                  failed: failedCount,
                  failedTargets,
                  startedAt,
                  completedAt: new Date(),
                }
                finalize(summary, null)
              }
            } catch (err) {
              finalize(null, err instanceof Error ? err : new Error(String(err)))
            }
          }
        )
      } catch (err) {
        finalize(null, err instanceof Error ? err : new Error(String(err)))
        return
      }
      // An adapter that answered at once (an error update) needs no timeout.
      if (completed) return

      // Dynamic timeout: 10s base + 20s per resource, max 20 minutes
      const timeoutMs = Math.min(10_000 + names.length * 20_000, 20 * 60_000)
      timeoutHandle = setTimeout(() => {
        // The group's rows end as failed, so Scout must stop too.
        cancelStream?.()
        finalize(null, new Error(`Bulk action timeout after ${timeoutMs / 1000}s`))
      }, timeoutMs)
    })
  }

  /**
   * Run one action over every namespace+resourceType group (bulkGroups.ts).
   */
  async function executeGrouped(
    resources: ResourceRef[],
    actionType: 'DELETE' | 'LABEL',
    params: { deleteParams?: DeleteParams; labelParams?: LabelParams },
    onUpdate?: BulkActionCallback,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    if (!resources.length) {
      throw new Error('No resources selected')
    }
    if (!client.executeBulkAction) {
      throw new Error('Bulk actions not supported by current adapter')
    }

    isExecuting.value = true
    error.value = null
    const release = holdReload()

    try {
      const clusterId = resources[0].clusterId
      return await runBulkGroups(
        [...groupByNamespaceAndType(resources).entries()],
        ([key, items]) => {
          const [namespace, resourceType] = key.split(':')
          return executeForGroup(
            clusterId,
            namespace,
            resourceType,
            items.map((r) => r.name),
            actionType,
            params,
            onUpdate,
            signal
          )
        },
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
   * Execute delete operation.
   * Groups by namespace+resourceType, a few groups at a time, merges results.
   */
  async function executeDelete(
    resources: ResourceRef[],
    options?: { force?: boolean; gracePeriodSeconds?: number },
    onUpdate?: BulkActionCallback,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return executeGrouped(resources, 'DELETE', { deleteParams: options }, onUpdate, signal)
  }

  /**
   * Execute label operation.
   * Groups by namespace+resourceType, a few groups at a time, merges results.
   */
  async function executeLabel(
    resources: ResourceRef[],
    labelParams: LabelParams,
    onUpdate?: BulkActionCallback,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return executeGrouped(resources, 'LABEL', { labelParams }, onUpdate, signal)
  }

  return { executeDelete, executeLabel, isExecuting, error }
}
