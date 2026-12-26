/**
 * types-stats.ts — TypeScript interfaces for StatsService responses.
 * Matches Go struct JSON tags from backend/stats.go.
 * Used by both GrpcWebAdapter (mapped from proto) and WailsAdapter (direct JSON cast).
 */

export interface NodeStatsResponse {
  nodeName: string
  cpu: NodeCPUStats
  memory: NodeMemStats
  fs: NodeFsStats
  pods: PodStatsInfo[]
}

export interface NodeCPUStats {
  usageNanoCores: number
}

export interface NodeMemStats {
  workingSetBytes: number
  availableBytes: number
}

export interface NodeFsStats {
  usedBytes: number
  capacityBytes: number
  availableBytes: number
}

export interface PodStatsInfo {
  name: string
  namespace: string
  uid: string
  cpu: NodeCPUStats
  memory: NodeMemStats
  volumes: VolumeStatsInfo[]
}

export interface VolumeStatsInfo {
  name: string
  pvcName?: string
  pvcNamespace?: string
  fs: NodeFsStats
}

// ============================================================
// GetClusterUsage — the cluster's usage from its metrics store
// ============================================================

/** Where GetClusterUsage's data came from. */
export type UsageSource = 'none' | 'store' | 'detecting'

/** Metric family of node CPU/memory: cadvisor = kubelet's numbers; node_exporter = MemTotal − MemAvailable. */
export type UsageFamily = 'cadvisor' | 'node_exporter' | ''

export interface MetricsStoreRef {
  kind: string
  namespace: string
  service: string
}

/** One node; each pair (cpu+memory, fs used+capacity) is present together or not at all. */
export interface ClusterNodeUsage {
  name: string
  cpuNanoCores?: number
  memoryBytes?: number
  fsUsedBytes?: number
  fsCapacityBytes?: number
}

export interface ClusterPvcUsage {
  namespace: string
  name: string
  usedBytes: number
  capacityBytes: number
}

export interface ClusterUsageResponse {
  source: UsageSource
  /** For source 'none': disabled | not_found | forbidden | unavailable | error. */
  reason: string
  store?: MetricsStoreRef
  /** The caller may not list nodes: no node data, and no kubelet polling either. */
  nodesHidden: boolean
  cpuMemoryFamily: UsageFamily
  nodes: ClusterNodeUsage[]
  pvcFamilyPresent: boolean
  /** Readable namespaces unknown right now: no PVCs (fail closed). */
  pvcsHidden: boolean
  pvcs: ClusterPvcUsage[]
}

// ============================================================
// GetUsageHistory — one object's usage over time, for its detail page
// ============================================================

/** Kubernetes kinds that have a usage history. */
export type UsageTargetKind =
  | 'Pod' | 'Deployment' | 'ReplicaSet' | 'StatefulSet' | 'DaemonSet' | 'Job' | 'CronJob'
  | 'Node' | 'PersistentVolumeClaim'
  /** Every pod of a namespace: name is the namespace, namespace is empty. */
  | 'Namespace'
  /** The whole cluster's nodes (Cluster Dashboard): no name, no namespace. */
  | 'Cluster'

export type UsageWindow = '1h' | '6h' | '24h' | '7d'

/** cpu in cores; memory, fs and pvc in bytes. */
export type UsageMetric =
  | 'cpu' | 'memory'
  | 'cpu_requests' | 'cpu_limits' | 'memory_requests' | 'memory_limits'
  | 'fs_used' | 'fs_capacity' | 'pvc_used' | 'pvc_capacity'
  | 'cpu_allocatable' | 'memory_allocatable'
  /** USD per hour, estimated (node groups). */
  | 'cost'

export interface UsageHistoryRequest {
  clusterId: string
  kind: UsageTargetKind
  /** Empty for a Node. */
  namespace: string
  name: string
  window: UsageWindow
}

/** One metric on the history's points: values[i] is at startMs + i * stepSeconds; null = no value. */
export interface UsageSeries {
  metric: UsageMetric
  values: (number | null)[]
}

export interface UsageRestart {
  atMs: number
  pod: string
  container: string
  /** The termination before this restart was an OOM kill. */
  oom: boolean
}

/** The current pods' summed requests and limits; a limit is absent when some container has none. */
export interface UsageResources {
  pods: number
  cpuRequests: number
  memoryRequests: number
  cpuLimits?: number
  memoryLimits?: number
}

export interface UsageHistoryResponse {
  /** none: no history to show; detecting: ask again shortly. */
  source: UsageSource
  reason: string
  startMs: number
  stepSeconds: number
  points: number
  series: UsageSeries[]
  /** kube-state-metrics has these pods; without it there are no restart marks. */
  restartsAvailable: boolean
  restarts: UsageRestart[]
  /** history: *_requests / *_limits series over time; current: `current` only. */
  requestsSource: 'history' | 'current' | ''
  current?: UsageResources
  /** Before it, older pods of the object are not named (ReplicaSets beyond the kept ones). */
  podsKnownSinceMs?: number
  /** A claim's time until full at its current rate. */
  fullInSeconds?: number
  /** A secondary query failed; the series present are right. */
  partial: boolean
  /** The store refused this window for this object; a shorter one may work. */
  tooLarge: boolean
  /** The object's pods cannot be named: nobody may list the Deployment's ReplicaSets. */
  podsUnknown: boolean
}

// ============================================================
// Node groups — the cluster's nodes over time, by node labels
// ============================================================

/** One label of the cluster's nodes. */
export interface NodeGroupLabel {
  key: string
  /** Its values, the nodes without it counted as one more. */
  groups: number
  /** The metrics store has it: nodes can be grouped by it over time. */
  inMetrics: boolean
}

export interface NodeGroupLabelsResponse {
  source: UsageSource
  reason: string
  /** The store has kube-state-metrics' node metrics; without them no label can be there. */
  nodeStateMetrics: boolean
  labels: NodeGroupLabel[]
  /** The store holds more node labels than Scout reads in one answer: no labels, no groups. */
  tooLarge: boolean
}

export interface NodeGroupUsageRequest {
  clusterId: string
  /** 1 to 3 label keys; several make one group per combination of their values. */
  labelKeys: string[]
  window: UsageWindow
}

/** The nodes that share the values of the labels. */
export interface NodeGroupUsage {
  /** In the order of labelKeys; '' for nodes without the label. */
  values: string[]
  /** Its nodes now; 0 for a group that is gone. */
  nodes: number
  /** Of them, the ones the store has no usage of: in allocatable only. */
  nodesWithoutUsage: number
  /** With `cost` when a node of the group had a price. */
  series: UsageSeries[]
  /** What its nodes cost now; absent when none of them is a cloud's. */
  cost?: NodeCost
  /** The points whose cost lacks a node without a price: it is higher. */
  costIncompletePoints: number[]
  /** Nodes that are gone, of a pool that cannot be told, are priced like the group's nodes of their size. */
  costGuessed: boolean
  /** The nodes gone since that have no price. */
  pastNodesWithoutPrice: number
}

/** Why a node has no price. */
export type NodePriceGap = 'unknown_type' | 'windows' | 'billed_by_pod' | 'local_zone' | 'spot' | 'gpu'

/** What nodes are estimated to cost now, from public prices. */
export interface NodeCost {
  /** USD; absent when no node has a price. */
  perHour?: number
  spotNodes: number
  unpriced: { reason: NodePriceGap; nodes: number }[]
}

export interface NodeGroupUsageResponse {
  source: UsageSource
  reason: string
  /** The asked labels the store does not have; then there are no groups. */
  missingLabels: string[]
  nodeStateMetrics: boolean
  startMs: number
  stepSeconds: number
  points: number
  /** The ones with the most nodes first; at most 50 of groupsTotal. */
  groups: NodeGroupUsage[]
  groupsTotal: number
  /** Before it the store does not have the labels: no data. */
  labelsSinceMs?: number
  /** The store has just got the labels: no groups yet, the first point comes one step after the window. */
  labelsPending: boolean
  requestsSource: 'history' | ''
  partial: boolean
  tooLarge: boolean
  /** What all the cluster's nodes cost now; absent when none of them is a cloud's. */
  clusterCost?: NodeCost
  /** The day of the prices, "2026-12-17"; '' for none. */
  pricesAsOf: string
}
