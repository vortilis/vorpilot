/**
 * healthTypes.ts — Shared TypeScript types and constants for Cluster Health Dashboard.
 *
 * All interfaces represent aggregated/derived data (not raw proto types).
 * Raw proto types stay in services/adapters/types*.ts.
 */

// ============================================================
// Constants
// ============================================================

export const MAX_CONCURRENT_STATS = 6        // max parallel GetNodeStats calls (semaphore)
export const MIN_POLL_INTERVAL_MS = 60_000   // minimum polling interval (dynamic: see calculatePollInterval)
export const STORAGE_WARN_THRESHOLD = 70     // % threshold for yellow
export const STORAGE_CRITICAL_THRESHOLD = 90 // % threshold for red
export const MAX_EVENT_BUFFER = 500          // ring buffer max events

// Retry queue constants (exponential backoff for failed node stats)
export const RETRY_INITIAL_DELAY_MS = 3_000   // 3s first retry
export const RETRY_MULTIPLIER = 2             // exponential base: 3s → 6s → 12s → 24s → 30s(cap)
export const RETRY_MAX_DELAY_MS = 60_000      // cap at normal poll interval
export const RETRY_MAX_CONCURRENT = 5         // max parallel retry calls (same as MAX_CONCURRENT_STATS)

// Event reason classification
export const CRITICAL_REASONS = new Set([
  'BackOff', 'CrashLoopBackOff', 'Failed', 'Unhealthy', 'OOMKilling', 'Evicted',
  'NodeNotReady', 'NodeHasDiskPressure', 'NodeHasMemoryPressure', 'NodeHasPIDPressure',
  'NetworkNotReady',
])

export const WARNING_REASONS = new Set([
  'FailedScheduling', 'FailedAttachVolume', 'FailedMount',
  'ErrImagePull', 'ImagePullBackOff', 'InvalidImageName',
  'FailedCreatePodSandBox',
])

// Category classification sets (used by classifyReason in healthAggregation.ts)
export const SCHEDULING_REASONS = new Set(['FailedScheduling'])
export const IMAGE_REASONS = new Set(['ErrImagePull', 'ImagePullBackOff', 'InvalidImageName'])
export const NODE_REASONS = new Set([
  'NodeNotReady', 'NodeHasDiskPressure', 'NodeHasMemoryPressure', 'NodeHasPIDPressure',
  'NetworkNotReady', 'Evicted', // Evicted is triggered by node pressure conditions
])
export const STORAGE_REASONS = new Set(['FailedAttachVolume', 'FailedMount'])

// Kinds to accept from event stream (client-side filter)
export const HEALTH_EVENT_KINDS = new Set(['Pod', 'Node'])

export type EventSeverity = 'critical' | 'warning'
export type EventCategory = 'scheduling' | 'runtime' | 'image' | 'node' | 'storage'

// ============================================================
// Node / Pod
// ============================================================

export interface NodeSummary {
  ready: number
  total: number
}

export interface PodSummary {
  running: number        // includes crash-looping pods (phase=Running). Healthy = running - crashLooping.length
  pending: number        // includes unknown phase pods
  failed: number
  crashLooping: PodInfo[]  // subset of running — pods with CrashLoopBackOff containers
  pendingPods: PodInfo[]   // subset of pending — includes reason if available
  // Cluster pod ceiling = Σ Node.Status.Capacity["pods"] across nodes (Scout emits pods_capacity
  // per node). Node-derived (not from the pods slot), so it's attached by useHealthNodes rather
  // than countPodsByPhase. 0/undefined → capacity unknown (nodes not reported / enricher not ready);
  // the hero pods gauge falls back to the current pod count as its denominator.
  podsCapacity?: number
}

export interface PodInfo {
  name: string
  namespace: string
  restartCount: number
  reason?: string // e.g., "CrashLoopBackOff"
}

// ============================================================
// Resource Usage
// ============================================================

export interface ResourceUsage {
  usage: number      // CPU: nanoCores, RAM: bytes (generic — not always bytes)
  capacity: number   // CPU: nanoCores, RAM: bytes
  requests: number   // CPU: nanoCores, RAM: bytes — sum of scheduled requests across nodes
  usagePercent: number
}

// ============================================================
// Storage
// ============================================================

export type StorageSeverity = 'ok' | 'warning' | 'critical'

export interface PvcUsage {
  name: string
  namespace: string
  usedBytes: number
  capacityBytes: number
  freeBytes: number
  usagePercent: number
  severity: StorageSeverity
  isStale?: boolean
  // Note: no timestamp — dedup uses usedBytes as tiebreaker (higher wins)
}

export interface NodeDiskUsage {
  nodeName: string
  usedBytes: number
  capacityBytes: number
  freeBytes: number
  usagePercent: number
  severity: StorageSeverity
  isStale?: boolean
}

/**
 * DiskSummary — aggregate node-disk figures for the Storage panel-header ring.
 * peakPercent is computed PRE-filter (over ALL nodes with metrics), unlike the
 * ≥70%-filtered extractNodeDiskUsage list. No-disks → { total: 0, peakPercent: 0 }
 * (the degraded signal).
 */
export interface DiskSummary {
  total: number         // count of nodes with capacityBytes > 0 (disks reporting metrics)
  peakPercent: number   // highest usagePercent across ALL reporting nodes; 0 when none
}

// ============================================================
// Events
// ============================================================

export interface EventGroup {
  reason: string
  severity: EventSeverity
  category: EventCategory
  count: number
  lastTimestamp: Date
  affectedResources: ResourceRef[]
}

export interface ResourceRef {
  name: string
  namespace: string
  kind: string
  count: number
}

// ============================================================
// Polling Progress
// ============================================================

export interface PollingProgress {
  state: 'idle' | 'polling' | 'done' | 'error' | 'retrying'
  completed: number       // nodes polled in current cycle
  total: number           // total nodes to poll
  failedNodes: string[]   // node names that failed in last cycle
  lastUpdated: Date | null
  retryingNodes?: string[] // present when state === 'retrying'
}

// ============================================================
// Raw Pod Data (used by healthAggregation.countPodsByPhase)
// ============================================================

/** Container state shape from StructuredData.status.containerStatuses[].state */
export interface ContainerState {
  waiting?: { reason?: string; message?: string }
  running?: { startedAt?: string }
  terminated?: { reason?: string; exitCode?: number }
}

/** Raw pod data from WatchResources — internal to health feature */
export interface RawPodData {
  name: string
  namespace: string
  phase: string
  containerStatuses: { name: string; state?: ContainerState; restartCount: number }[]
}

// ============================================================
// Network
// ============================================================

/**
 * NetworkIssueSeverity — classification of a service endpoint problem.
 *   dead        — has selector + has endpoints, ALL not ready
 *   no-backends — has selector, zero endpoints (selector matches nothing)
 *   degraded    — has selector, some ready, some not (0 < ready < total)
 */
export type NetworkIssueSeverity = 'dead' | 'no-backends' | 'degraded'

export interface ServiceNetworkIssue {
  name: string
  namespace: string
  severity: NetworkIssueSeverity
  readyEndpoints: number
  totalEndpoints: number
  /** 0 for dead/no-backends, 1-99 for degraded */
  readyPercent: number
}

/**
 * ServiceSummary — aggregate service-endpoint figures for the Network panel-header ring.
 * Strict invariant: monitoredTotal − monitoredHealthy === analyzeServiceEndpoints(rows).length.
 */
export interface ServiceSummary {
  monitoredTotal: number    // services WITH a selector (the monitored set)
  monitoredHealthy: number  // monitoredTotal − analyzeServiceEndpoints(rows).length
  allTotal: number          // rows.length — every service incl. selectorless
}

// ============================================================
// Ingress Health
// ============================================================

/**
 * IngressIssueSeverity — classification of an ingress problem.
 *   no-address  — LB not provisioned / pending (addresses absent or empty)
 *   no-backends — no routing rules defined (backends absent or empty)
 *   no-tls      — has named hosts but served over plain HTTP (hasTLS absent + has hosts)
 *
 * Severity priority for worst-pick: no-address > no-backends > no-tls
 */
export type IngressIssueSeverity = 'no-address' | 'no-backends' | 'no-tls'

export interface IngressHealthIssue {
  name: string
  namespace: string
  severity: IngressIssueSeverity
  /** Comma-joined non-empty hosts from backends (empty if only defaultBackend) */
  hosts: string
  /** Comma-joined LB addresses (empty when no-address) */
  addresses: string
  /** Derived boolean: !!sd.hasTLS */
  hasTLS: boolean
}

// ============================================================
// NetworkPolicy Info
// ============================================================

/**
 * NetworkPolicyInfo — informational summary for noteworthy policies.
 * Shown only for policies that are default-deny or namespace-wide (isSelectAll).
 * Zero-noise: policies without these properties are excluded.
 */
export interface NetworkPolicyInfo {
  name: string
  namespace: string
  /** true when policyTypes includes "Ingress" AND hasIngressRules is false */
  isDefaultDenyIngress: boolean
  /** true when policyTypes includes "Egress" AND hasEgressRules is false */
  isDefaultDenyEgress: boolean
  /** true when podSelector is empty/absent — applies to all pods in namespace */
  isSelectAll: boolean
}
