/**
 * useWorkloadAction - Composable for Workload operations (Scale, Restart,
 * SetImage, SetEnv, Suspend, Resume)
 *
 * Provides:
 * - executeScale() - scale workload replicas
 * - executeRestart() - trigger rollout restart
 * - executeSetImage() - update container image
 * - executeSetEnv() - update environment variables
 * - executeSuspend() / executeResume() - stop workloads recording how to
 *   bring them back, and bring them back
 * - All methods support bulk operations across multiple namespaces and kinds
 * - Reactive isExecuting and error state
 *
 * Uses Scout API streaming for real-time progress updates. Groups workloads
 * by namespace and kind (one Scout request each), runs a few groups at a time
 * (bulkGroups.ts) and stops on an AbortSignal: Scout then starts no further
 * workload. A run holds the reload guard (lib/reloadGuard.ts) until it ends:
 * on Server a reload stops it half-way.
 */
import { ref } from 'vue'
import { holdReload } from '@/lib/reloadGuard'
import { useScoutClient } from '@/services/scoutClient'
import type { ResourceRef } from '@/composables/keyboard/types'
import type {
  WorkloadType,
  WorkloadActionType,
  WorkloadActionUpdate,
  JobSummary,
  ScaleParams,
  SetImageParams,
  SetEnvParams,
  SuspendParams,
  ResumeParams,
} from '@/services/adapters/types'
import { rejectOnAbort, runBulkGroups } from '@/composables/bulkGroups'

/** The parameters of one workload action (at most one of them) */
interface WorkloadParams {
  scaleParams?: ScaleParams
  setImageParams?: SetImageParams
  setEnvParams?: SetEnvParams
  suspendParams?: SuspendParams
  resumeParams?: ResumeParams
}

/**
 * Where a workload update belongs: its namespace and resource type. The
 * stream names the workload only, so a caller needs these to tell two
 * same-named workloads of a selection apart.
 */
export interface WorkloadUpdateTarget {
  namespace: string
  resourceType: string
}

/** Per-workload progress callback of useWorkloadAction */
export type WorkloadUpdateHandler = (update: WorkloadActionUpdate, target: WorkloadUpdateTarget) => void

/**
 * Map resource type string to WorkloadType enum.
 */
function toWorkloadType(resourceType: string): WorkloadType {
  // Extract resource name from "group.resource" format (e.g., "apps.statefulsets" -> "statefulsets")
  const resource = resourceType.includes('.') ? resourceType.split('.').pop()! : resourceType
  const mapping: Record<string, WorkloadType> = {
    deployments: 'DEPLOYMENT',
    statefulsets: 'STATEFULSET',
    daemonsets: 'DAEMONSET',
    replicasets: 'REPLICASET',
  }
  return mapping[resource.toLowerCase()] || 'DEPLOYMENT'
}

export function useWorkloadAction() {
  const client = useScoutClient()
  const isExecuting = ref(false)
  const error = ref<string | null>(null)

  /**
   * Group workloads by namespace and kind: a Scout request covers one of each,
   * so a selection of several kinds (namespace Suspend's) runs as several.
   */
  function groupByNamespaceAndKind(workloads: ResourceRef[]): ResourceRef[][] {
    const groups = new Map<string, ResourceRef[]>()
    for (const w of workloads) {
      const key = `${w.namespace || ''}\u0000${w.resourceType}`
      if (!groups.has(key)) {
        groups.set(key, [])
      }
      groups.get(key)!.push(w)
    }
    return [...groups.values()]
  }

  /**
   * Execute action for a single group (one namespace, one kind). Settles on
   * signal too: an aborted stream reports nothing more.
   */
  function executeForNamespace(
    clusterId: string,
    namespace: string,
    resourceType: string,
    names: string[],
    action: WorkloadActionType,
    params?: WorkloadParams,
    onUpdate?: WorkloadUpdateHandler,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return new Promise((resolve, reject) => {
      let summary: JobSummary | null = null
      const target: WorkloadUpdateTarget = { namespace, resourceType }
      const stopListening = rejectOnAbort(signal, reject)

      client.executeWorkloadAction!(
        {
          clusterId,
          namespace,
          workloadType: toWorkloadType(resourceType),
          action,
          names,
          ...params,
        },
        (update: WorkloadActionUpdate) => {
          if (update.case === 'summary') {
            summary = update.value
          } else if (update.case === 'workloadStatus' && onUpdate) {
            onUpdate(update, target)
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
   * Execute workload action.
   * Groups by namespace and kind, runs a few groups at a time (bulkGroups.ts)
   * and returns the merged JobSummary when all complete. Rejects with the
   * first group's failure once all ended, or on signal (isBulkAbort).
   */
  async function executeAction(
    workloads: ResourceRef[],
    action: WorkloadActionType,
    params?: WorkloadParams,
    onUpdate?: WorkloadUpdateHandler,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    if (!workloads.length) {
      throw new Error('No workloads selected')
    }
    if (!client.executeWorkloadAction) {
      throw new Error('Workload actions not supported by current adapter')
    }

    isExecuting.value = true
    error.value = null
    const release = holdReload()

    try {
      const clusterId = workloads[0].clusterId
      return await runBulkGroups(
        groupByNamespaceAndKind(workloads),
        (items) =>
          executeForNamespace(
            clusterId,
            items[0].namespace || '',
            items[0].resourceType,
            items.map((w) => w.name),
            action,
            params,
            onUpdate,
            signal
          ),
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
   * Scale workloads to specified replica count.
   */
  async function executeScale(
    workloads: ResourceRef[],
    replicas: number,
    onUpdate?: WorkloadUpdateHandler,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return executeAction(workloads, 'SCALE', { scaleParams: { replicas } }, onUpdate, signal)
  }

  /**
   * Restart workloads (rollout restart).
   */
  async function executeRestart(
    workloads: ResourceRef[],
    onUpdate?: WorkloadUpdateHandler,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return executeAction(workloads, 'RESTART', undefined, onUpdate, signal)
  }

  /**
   * Set container image for workloads.
   */
  async function executeSetImage(
    workloads: ResourceRef[],
    containerName: string,
    image: string,
    onUpdate?: WorkloadUpdateHandler,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return executeAction(
      workloads,
      'SET_IMAGE',
      { setImageParams: { containerName, image } },
      onUpdate,
      signal
    )
  }

  /**
   * Set environment variables for workloads.
   */
  async function executeSetEnv(
    workloads: ResourceRef[],
    containerName: string,
    envVars: Array<{ name: string; value: string }>,
    removeVars: string[],
    onUpdate?: WorkloadUpdateHandler,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return executeAction(
      workloads,
      'SET_ENV',
      { setEnvParams: { containerName, envVars, removeVars } },
      onUpdate,
      signal
    )
  }

  /**
   * Suspend workloads: each to 0 with its count recorded (a DaemonSet off
   * every node with its selector recorded). requireRecord fails one whose
   * count cannot be recorded instead of scaling it to 0 unrecorded.
   */
  async function executeSuspend(
    workloads: ResourceRef[],
    onUpdate?: WorkloadUpdateHandler,
    signal?: AbortSignal,
    requireRecord = false
  ): Promise<JobSummary> {
    return executeAction(workloads, 'SUSPEND', { suspendParams: { requireRecord } }, onUpdate, signal)
  }

  /**
   * Resume workloads to what Suspend recorded; one at 0 with nothing recorded
   * gets defaultReplicas (undefined: it is left as it is).
   */
  async function executeResume(
    workloads: ResourceRef[],
    defaultReplicas: number | undefined,
    onUpdate?: WorkloadUpdateHandler,
    signal?: AbortSignal
  ): Promise<JobSummary> {
    return executeAction(workloads, 'RESUME', { resumeParams: { defaultReplicas } }, onUpdate, signal)
  }

  return {
    executeScale,
    executeRestart,
    executeSetImage,
    executeSetEnv,
    executeSuspend,
    executeResume,
    isExecuting,
    error,
  }
}
