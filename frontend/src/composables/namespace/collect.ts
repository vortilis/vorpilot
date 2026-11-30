/**
 * Namespace suspend/resume — Resource collection
 *
 * Collects what a namespace Suspend or Resume acts on, with its stats and
 * progress rows, from one listing per kind:
 * - Suspend: running Deployments, StatefulSets and orphan ReplicaSets, CronJobs
 *   not suspended, DaemonSets on their nodes; running Jobs and orphan pods to
 *   delete.
 * - Resume: what Suspend leaves behind — Deployments, StatefulSets and orphan
 *   ReplicaSets with a recorded count (vortilis.com/original-replicas, whoever
 *   suspended them), DaemonSets with the never-match node selector key,
 *   CronJobs with the vortilis.com/suspended mark.
 * A ReplicaSet a Deployment controls is never collected: Suspend and Resume go
 * through its Deployment.
 */
import { useScoutClient } from '@/services/scoutClient'
import type {
  SuspendStats,
  CollectResult,
  WorkloadItem,
  CleanupItem,
  GitOpsInfo,
  GitOpsDetectionResult,
} from './types'
import { emptyStats, emptyGitOpsInfo, progressRowName } from './types'
import { detectGitOpsFromLabels, fetchGitOpsDetails } from './gitops-detection'
import { ANN_SUSPENDED, ANN_ORIGINAL_REPLICAS, ANN_SUSPEND_STATS, NEVER_MATCH_VALUE } from '@/constants/annotations'

type Item = Record<string, unknown>

const annotationsOf = (w: Item) =>
  (w.metadata as { annotations?: Record<string, string> } | undefined)?.annotations ?? {}

const replicasOf = (w: Item) => (w.spec as { replicas?: number } | undefined)?.replicas ?? 0

/** No owner: an orphan ReplicaSet or pod */
const isOrphan = (w: Item) => {
  const owners = (w.metadata as { ownerReferences?: unknown[] } | undefined)?.ownerReferences
  return !owners || owners.length === 0
}

/** A DaemonSet Suspend took off every node: the never-match key in its pod node selector */
export const isDaemonSetSuspended = (w: Item) =>
  (w.spec as { template?: { spec?: { nodeSelector?: Record<string, string> } } } | undefined)
    ?.template?.spec?.nodeSelector?.[ANN_SUSPENDED] === NEVER_MATCH_VALUE

/** A workload Suspend recorded a count for */
const hasRecordedCount = (w: Item) => ANN_ORIGINAL_REPLICAS in annotationsOf(w)

/** A Job still running: active pods, or not finished yet */
const isRunningJob = (w: Item) => {
  const status = w.status as { active?: number; succeeded?: number; failed?: number } | undefined
  return (status?.active ?? 0) > 0 || ((status?.succeeded ?? 0) === 0 && (status?.failed ?? 0) === 0)
}

/**
 * Collect workload stats, progress rows and objects in one listing per kind.
 *
 * @param onlySuspended - true: what Resume brings back; false: what Suspend stops
 *
 * Filtering by annotations is client-side: the API has no field selector for
 * them.
 */
export async function collectResources(
  clusterId: string,
  namespace: string,
  onlySuspended = false
): Promise<CollectResult> {
  const client = useScoutClient()
  const list = (resourceType: string) => client.listResources!({ clusterId, namespace, resourceType })
  const [deploymentsRes, statefulsetsRes, cronjobsRes, daemonsetsRes, replicasetsRes, jobsRes, podsRes] =
    await Promise.all([
      list('deployments'),
      list('statefulsets'),
      list('cronjobs'),
      list('daemonsets'),
      list('replicasets'),
      list('jobs'),
      list('pods'),
    ])

  const replicaBased = onlySuspended ? hasRecordedCount : (w: Item) => replicasOf(w) > 0
  const deployments = deploymentsRes.items.filter(replicaBased)
  const statefulsets = statefulsetsRes.items.filter(replicaBased)
  const replicasets = replicasetsRes.items.filter((w) => isOrphan(w) && replicaBased(w))
  const cronjobs = cronjobsRes.items.filter(onlySuspended
    ? (w) => annotationsOf(w)[ANN_SUSPENDED] === 'true'
    : (w) => (w.spec as { suspend?: boolean } | undefined)?.suspend !== true)
  const daemonsets = daemonsetsRes.items.filter(onlySuspended ? isDaemonSetSuspended : (w) => !isDaemonSetSuspended(w))
  // Jobs and orphan pods are deleted by Suspend, never brought back
  const jobs = onlySuspended ? [] : jobsRes.items.filter(isRunningJob)
  const orphanPods = onlySuspended ? [] : podsRes.items.filter(isOrphan)

  const stats: SuspendStats = {
    ...emptyStats(),
    deployments: deployments.length,
    statefulsets: statefulsets.length,
    cronjobs: cronjobs.length,
    daemonsets: daemonsets.length,
    replicasets: replicasets.length,
    jobs: jobs.length,
    orphanPods: orphanPods.length,
  }

  const tagged = (items: Item[], _type: WorkloadItem['_type']) =>
    items.map((w) => ({ ...(w as WorkloadItem), _type }))
  const workloads: WorkloadItem[] = [
    ...tagged(deployments, 'deployments'),
    ...tagged(statefulsets, 'statefulsets'),
    ...tagged(cronjobs, 'cronjobs'),
    ...tagged(daemonsets, 'daemonsets'),
    ...tagged(replicasets, 'replicasets'),
  ]

  // GitOps from workload labels (no extra request); details only when found,
  // and only for Suspend (Resume restores from the namespace's records)
  let gitops: GitOpsInfo = emptyGitOpsInfo()
  let gitopsDetectionIssues: GitOpsDetectionResult['detectionIssues'] = []
  const detectedGitOps = detectGitOpsFromLabels(workloads)
  if (detectedGitOps.size > 0 && !onlySuspended) {
    const result = await fetchGitOpsDetails(clusterId, namespace, detectedGitOps)
    gitops = result.info
    gitopsDetectionIssues = result.detectionIssues
  }

  const cleanup = (items: Item[], _type: CleanupItem['_type']): CleanupItem[] =>
    items.map((w) => ({
      _type,
      metadata: {
        name: (w.metadata as { name: string }).name,
        namespace: (w.metadata as { namespace: string }).namespace,
      },
    }))
  const cleanupItems: CleanupItem[] = [...cleanup(jobs, 'jobs'), ...cleanup(orphanPods, 'pods')]

  const names = [
    ...workloads.filter((w) => w.metadata?.name).map(progressRowName),
    ...cleanupItems.filter((c) => c.metadata.name).map(progressRowName),
  ]

  return { stats, names, workloads, cleanupItems, gitops, gitopsDetectionIssues }
}

/**
 * Get suspended stats from namespace annotation.
 *
 * NOTE: Reads the vortilis.com/suspend-stats annotation — may be stale
 * if workloads were resumed manually via kubectl.
 * For a confirmation dialog use collectResources(onlySuspended=true),
 * which does a live count.
 *
 * Used for: badges and status indicators where accuracy is not critical.
 */
export async function getSuspendedStats(
  clusterId: string,
  namespace: string
): Promise<SuspendStats> {
  const client = useScoutClient()

  // Read namespace annotation (may be stale)
  const nsRes = await client.getManifest!({
    clusterId,
    namespace: '', // cluster-scoped
    name: namespace,
    resourceType: 'namespaces',
    format: 'json',
  })

  const ns = JSON.parse(nsRes.manifest || '{}')
  const statsJson = (ns.metadata as { annotations?: Record<string, string> })
    ?.annotations?.[ANN_SUSPEND_STATS]

  if (!statsJson) {
    return emptyStats()
  }

  try {
    // Only the known counts: an older annotation may hold more (hpas)
    const saved = JSON.parse(statsJson) as Partial<SuspendStats>
    const stats = emptyStats()
    for (const key of Object.keys(stats) as Array<keyof SuspendStats>) {
      if (typeof saved[key] === 'number') stats[key] = saved[key]
    }
    return stats
  } catch {
    return emptyStats()
  }
}
