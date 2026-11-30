/**
 * Namespace suspend/resume — Type definitions
 *
 * Contains all interfaces, types, and constants used across namespace modules.
 * This is a leaf module with no internal dependencies.
 */

// ─────────────────────────────────────────────────────────────────────────────
// Stats & Results
// ─────────────────────────────────────────────────────────────────────────────

export interface SuspendStats {
  deployments: number
  statefulsets: number
  cronjobs: number
  daemonsets: number
  replicasets: number // orphan only
  jobs: number // running jobs (deleted, not restored)
  orphanPods: number // pods without ownerReferences (deleted, not restored)
  failed: number // count of ALL failures (workloads + cleanup)
}

/** Empty stats — used for fallbacks and initial values */
export const emptyStats = (): SuspendStats => ({
  deployments: 0,
  statefulsets: 0,
  cronjobs: 0,
  daemonsets: 0,
  replicasets: 0,
  jobs: 0,
  orphanPods: 0,
  failed: 0,
})

/**
 * What a Suspend of a namespace an earlier Suspend marked has done in all:
 * the counts of both runs; the failures only of the later one, which
 * collected again whatever the earlier one failed to stop.
 */
export const continuedStats = (earlier: SuspendStats, later: SuspendStats): SuspendStats => {
  const stats = { ...later }
  for (const key of Object.keys(stats) as Array<keyof SuspendStats>) {
    if (key !== 'failed') stats[key] += earlier[key]
  }
  return stats
}

export interface SuspendResult {
  success: boolean
  stats: SuspendStats
  errors: Array<{ resource: string; error: string }>
  /**
   * The caller cancelled: what was done stays done (the namespace stays
   * marked suspended, so Suspend or Resume can go on from here), what was
   * not started was left as it was.
   */
  cancelled?: boolean
  /**
   * Suspend only: the namespace got its suspended mark. Without it nothing
   * was touched — the run stopped before its first object.
   */
  marked?: boolean
  /**
   * Objects a cancel caught in progress: their change may have gone through,
   * so a Suspend with any of them is not one that "suspended nothing".
   */
  unsettled?: number
}

export interface SuspendUpdate {
  resourceName: string
  /** 'in_progress' = processing started, 'success' = done, 'error' = failed */
  status: 'in_progress' | 'success' | 'error'
  error?: string
  /** A success's remark ("already at 0"…) */
  note?: string
}

// ─────────────────────────────────────────────────────────────────────────────
// GitOps Types
// ─────────────────────────────────────────────────────────────────────────────

/** Detected GitOps management info */
export interface GitOpsInfo {
  /** ArgoCD Applications targeting this namespace */
  argocdApps: Array<{
    name: string
    namespace: string // usually 'argocd'
    autoSyncEnabled: boolean
    syncPolicy?: unknown // preserved for restore
  }>
  /** Flux Kustomizations targeting this namespace */
  fluxKustomizations: Array<{
    name: string
    namespace: string // usually 'flux-system'
    interval: string // e.g., '10m'
    suspended: boolean // current state
  }>
  /** Flux HelmReleases in this namespace */
  fluxHelmReleases: Array<{
    name: string
    namespace: string
    suspended: boolean
  }>
  /** True if any GitOps tool with auto-sync is detected */
  hasActiveGitOps: boolean
  /** True if any GitOps resource exists (even without auto-sync) */
  hasAnyGitOps: boolean
}

/** Empty GitOps info — used for fallbacks and initial values */
export const emptyGitOpsInfo = (): GitOpsInfo => ({
  argocdApps: [],
  fluxKustomizations: [],
  fluxHelmReleases: [],
  hasActiveGitOps: false,
  hasAnyGitOps: false,
})

/** Result of GitOps detection with potential RBAC issues */
export interface GitOpsDetectionResult {
  info: GitOpsInfo
  /** RBAC or other issues encountered during detection */
  detectionIssues: Array<{
    tool: 'argocd' | 'flux-kustomize' | 'flux-helm'
    error: string
    /** Apps detected from labels but couldn't verify via API */
    unverifiedApps: string[]
  }>
}

/** User choice for GitOps handling during suspend */
export type GitOpsChoice =
  | 'proceed' // Suspend anyway (changes may revert)
  | 'cancel' // User cancelled
  | 'disable_argocd' // Disable ArgoCD auto-sync first (5B)
  | 'disable_flux' // Suspend Flux first (5B)
  | 'disable_all' // Disable all GitOps first (5B)

// ─────────────────────────────────────────────────────────────────────────────
// Resource Items
// ─────────────────────────────────────────────────────────────────────────────

/** Cleanup item — for DELETE-only resources (jobs, orphan pods) */
export interface CleanupItem {
  _type: 'jobs' | 'pods'
  metadata: {
    name: string
    namespace: string
  }
}

/** Options for suspend operation */
export interface SuspendOptions {
  /** Force cleanup: delete remaining pods with grace-period=0 after scaling */
  forceCleanup?: boolean
  /** Cancel: no further object is touched (SuspendResult.cancelled) */
  signal?: AbortSignal
  /**
   * The stats an earlier Suspend recorded on the namespace, when it is marked
   * already: this run goes on with it — its time stays, its stats add up
   */
  continues?: SuspendStats
}

/** Workload item with type tag for processing */
export interface WorkloadItem {
  _type: 'deployments' | 'statefulsets' | 'cronjobs' | 'daemonsets' | 'replicasets'
  metadata: {
    name: string
    annotations?: Record<string, string>
    ownerReferences?: Array<{ kind: string; name: string }> // for orphan RS detection
  }
  spec: {
    replicas?: number
    suspend?: boolean // CronJob
    template?: {
      spec?: {
        nodeSelector?: Record<string, string> // DaemonSet
      }
    }
  }
  [key: string]: unknown
}

/** The kind each item type is shown as in a progress row */
const ROW_KIND: Record<WorkloadItem['_type'] | CleanupItem['_type'], string> = {
  deployments: 'deployment',
  statefulsets: 'statefulset',
  cronjobs: 'cronjob',
  daemonsets: 'daemonset',
  replicasets: 'replicaset',
  jobs: 'job',
  pods: 'pod',
}

/**
 * The name of an item's row in the suspend/resume progress list and of its
 * progress updates: kind/name. A name alone would make a Deployment and a
 * StatefulSet named alike, or a CronJob and a Job, one row: both updates land
 * on the first and the second stays pending.
 */
export function progressRowName(item: {
  _type: WorkloadItem['_type'] | CleanupItem['_type']
  metadata: { name: string }
}): string {
  return `${ROW_KIND[item._type]}/${item.metadata.name}`
}

/** Combined result from collectResources — stats, names, AND full workload objects */
export interface CollectResult {
  stats: SuspendStats
  names: string[]
  /** Full workload objects for passing to suspend/resume (avoids duplicate API calls) */
  workloads: WorkloadItem[]
  /** DELETE-only targets (jobs, orphan pods) — not restored on resume */
  cleanupItems: CleanupItem[]
  /** GitOps tools managing this namespace */
  gitops: GitOpsInfo
  /** RBAC/detection issues encountered */
  gitopsDetectionIssues: GitOpsDetectionResult['detectionIssues']
}
