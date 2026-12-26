/**
 * grpcWeb-stats.ts — StatsService operations for GrpcWebAdapter.
 * Standalone functions delegated from the main GrpcWebAdapter class.
 * Includes: GetNodeStats (unary, kubelet proxy via API Server),
 * GetClusterUsage (unary, the cluster's metrics store),
 * GetUsageHistory (unary, one object's usage over time), ListNodeGroupLabels
 * and GetNodeGroupUsage (unary, the nodes over time by node labels).
 */
import type { Client } from '@connectrpc/connect'
import type { StatsService } from '@/gen/scout/v1/stats_pb.js'
import {
  NodePriceGap as PbNodePriceGap,
  UsageFamily as PbUsageFamily,
  UsageMetric as PbUsageMetric,
  UsageRequestsSource as PbUsageRequestsSource,
  UsageSource as PbUsageSource,
  UsageTargetKind as PbUsageTargetKind,
  UsageWindow as PbUsageWindow,
} from '@/gen/scout/v1/stats_pb.js'
import type {
  GetClusterUsageResponse, GetNodeGroupUsageResponse, GetNodeStatsResponse, GetUsageHistoryResponse,
  NodeCost as PbNodeCost, PodStats, UsageSeries as PbUsageSeries,
} from '@/gen/scout/v1/stats_pb.js'
import type {
  ClusterUsageResponse, NodeCost, NodeGroupLabelsResponse, NodeGroupUsageRequest, NodeGroupUsageResponse, NodePriceGap,
  NodeStatsResponse, PodStatsInfo,
  UsageFamily, UsageHistoryRequest, UsageHistoryResponse, UsageMetric, UsageSeries, UsageSource, UsageTargetKind, UsageWindow,
} from './types-stats'

export async function getClusterUsage(
  client: Client<typeof StatsService>,
  clusterId: string
): Promise<ClusterUsageResponse> {
  return mapClusterUsageResponse(await client.getClusterUsage({ clusterId }))
}

/** Maps the proto answer; optional pairs stay undefined when the store does not cover them. */
export function mapClusterUsageResponse(resp: GetClusterUsageResponse): ClusterUsageResponse {
  const optional = (value: bigint | undefined) => (value === undefined ? undefined : Number(value))
  return {
    source: usageSourceOf(resp.source),
    reason: resp.reason,
    store: resp.store ? { kind: resp.store.kind, namespace: resp.store.namespace, service: resp.store.service } : undefined,
    nodesHidden: resp.nodesHidden,
    cpuMemoryFamily: usageFamilyOf(resp.cpuMemoryFamily),
    nodes: resp.nodes.map(node => ({
      name: node.name,
      cpuNanoCores: optional(node.cpuUsageNanoCores),
      memoryBytes: optional(node.memoryUsageBytes),
      fsUsedBytes: optional(node.fsUsedBytes),
      fsCapacityBytes: optional(node.fsCapacityBytes),
    })),
    pvcFamilyPresent: resp.pvcFamilyPresent,
    pvcsHidden: resp.pvcsHidden,
    pvcs: resp.pvcs.map(pvc => ({
      namespace: pvc.namespace,
      name: pvc.name,
      usedBytes: Number(pvc.usedBytes),
      capacityBytes: Number(pvc.capacityBytes),
    })),
  }
}

function usageSourceOf(source: PbUsageSource): UsageSource {
  switch (source) {
    case PbUsageSource.STORE: return 'store'
    case PbUsageSource.DETECTING: return 'detecting'
    default: return 'none'
  }
}

function usageFamilyOf(family: PbUsageFamily): UsageFamily {
  switch (family) {
    case PbUsageFamily.CADVISOR: return 'cadvisor'
    case PbUsageFamily.NODE_EXPORTER: return 'node_exporter'
    default: return ''
  }
}

const TARGET_KINDS: Record<UsageTargetKind, PbUsageTargetKind> = {
  Pod: PbUsageTargetKind.POD,
  Deployment: PbUsageTargetKind.DEPLOYMENT,
  ReplicaSet: PbUsageTargetKind.REPLICA_SET,
  StatefulSet: PbUsageTargetKind.STATEFUL_SET,
  DaemonSet: PbUsageTargetKind.DAEMON_SET,
  Job: PbUsageTargetKind.JOB,
  CronJob: PbUsageTargetKind.CRON_JOB,
  Node: PbUsageTargetKind.NODE,
  PersistentVolumeClaim: PbUsageTargetKind.PERSISTENT_VOLUME_CLAIM,
  Namespace: PbUsageTargetKind.NAMESPACE,
  Cluster: PbUsageTargetKind.CLUSTER,
}

const WINDOWS: Record<UsageWindow, PbUsageWindow> = {
  '1h': PbUsageWindow.HOUR,
  '6h': PbUsageWindow.SIX_HOURS,
  '24h': PbUsageWindow.DAY,
  '7d': PbUsageWindow.WEEK,
}

const METRICS: Partial<Record<PbUsageMetric, UsageMetric>> = {
  [PbUsageMetric.CPU]: 'cpu',
  [PbUsageMetric.MEMORY]: 'memory',
  [PbUsageMetric.CPU_REQUESTS]: 'cpu_requests',
  [PbUsageMetric.CPU_LIMITS]: 'cpu_limits',
  [PbUsageMetric.MEMORY_REQUESTS]: 'memory_requests',
  [PbUsageMetric.MEMORY_LIMITS]: 'memory_limits',
  [PbUsageMetric.FS_USED]: 'fs_used',
  [PbUsageMetric.FS_CAPACITY]: 'fs_capacity',
  [PbUsageMetric.PVC_USED]: 'pvc_used',
  [PbUsageMetric.PVC_CAPACITY]: 'pvc_capacity',
  [PbUsageMetric.CPU_ALLOCATABLE]: 'cpu_allocatable',
  [PbUsageMetric.MEMORY_ALLOCATABLE]: 'memory_allocatable',
  [PbUsageMetric.COST]: 'cost',
}

export async function getUsageHistory(
  client: Client<typeof StatsService>,
  req: UsageHistoryRequest,
  signal?: AbortSignal
): Promise<UsageHistoryResponse> {
  const resp = await client.getUsageHistory({
    clusterId: req.clusterId,
    kind: TARGET_KINDS[req.kind],
    namespace: req.namespace,
    name: req.name,
    window: WINDOWS[req.window],
  }, { signal })
  return mapUsageHistoryResponse(resp)
}

export async function listNodeGroupLabels(
  client: Client<typeof StatsService>,
  clusterId: string,
  signal?: AbortSignal
): Promise<NodeGroupLabelsResponse> {
  const resp = await client.listNodeGroupLabels({ clusterId }, { signal })
  return {
    source: usageSourceOf(resp.source),
    reason: resp.reason,
    nodeStateMetrics: resp.nodeStateMetrics,
    labels: resp.labels.map(({ key, groups, inMetrics }) => ({ key, groups, inMetrics })),
    tooLarge: resp.tooLarge,
  }
}

export async function getNodeGroupUsage(
  client: Client<typeof StatsService>,
  req: NodeGroupUsageRequest,
  signal?: AbortSignal
): Promise<NodeGroupUsageResponse> {
  const resp = await client.getNodeGroupUsage({
    clusterId: req.clusterId, labelKeys: req.labelKeys, window: WINDOWS[req.window],
  }, { signal })
  return mapNodeGroupUsageResponse(resp)
}

export function mapNodeGroupUsageResponse(resp: GetNodeGroupUsageResponse): NodeGroupUsageResponse {
  return {
    source: usageSourceOf(resp.source),
    reason: resp.reason,
    missingLabels: [...resp.missingLabels],
    nodeStateMetrics: resp.nodeStateMetrics,
    startMs: ms(resp.start) ?? 0,
    stepSeconds: Number(resp.stepSeconds),
    points: resp.points,
    groups: resp.groups.map(group => ({
      values: [...group.values], nodes: group.nodes, nodesWithoutUsage: group.nodesWithoutUsage, series: mapSeries(group.series),
      cost: mapNodeCost(group.cost), costIncompletePoints: [...group.costIncompletePoints], costGuessed: group.costGuessed,
      pastNodesWithoutPrice: group.pastNodesWithoutPrice,
    })),
    groupsTotal: resp.groupsTotal,
    labelsSinceMs: ms(resp.labelsSince),
    labelsPending: resp.labelsPending,
    requestsSource: resp.requestsSource === PbUsageRequestsSource.HISTORY ? 'history' : '',
    partial: resp.partial,
    tooLarge: resp.tooLarge,
    clusterCost: mapNodeCost(resp.clusterCost),
    pricesAsOf: resp.pricesAsOf,
  }
}

const PRICE_GAPS: Partial<Record<PbNodePriceGap, NodePriceGap>> = {
  [PbNodePriceGap.UNKNOWN_TYPE]: 'unknown_type',
  [PbNodePriceGap.WINDOWS]: 'windows',
  [PbNodePriceGap.BILLED_BY_POD]: 'billed_by_pod',
  [PbNodePriceGap.LOCAL_ZONE]: 'local_zone',
  [PbNodePriceGap.SPOT]: 'spot',
  [PbNodePriceGap.GPU]: 'gpu',
}

function mapNodeCost(cost: PbNodeCost | undefined): NodeCost | undefined {
  return cost && {
    perHour: cost.perHour,
    spotNodes: cost.spotNodes,
    // A reason of a newer Scout still is a node without a price.
    unpriced: cost.unpriced.map(({ reason, nodes }) => ({ reason: PRICE_GAPS[reason] ?? 'unknown_type', nodes })),
  }
}

function ms(t: { seconds: bigint; nanos: number } | undefined): number | undefined {
  return t === undefined ? undefined : Number(t.seconds) * 1000 + Math.floor(t.nanos / 1e6)
}

function mapSeries(all: PbUsageSeries[]): UsageSeries[] {
  const series: UsageSeries[] = []
  for (const s of all) {
    const metric = METRICS[s.metric]
    if (!metric) continue // a metric of a newer Scout: not drawn
    const values: (number | null)[] = [...s.values]
    for (const gap of s.gaps) if (gap < values.length) values[gap] = null
    series.push({ metric, values })
  }
  return series
}

/** Maps the proto answer to the Wails shape: gaps as null, times in ms, enums as strings. */
export function mapUsageHistoryResponse(resp: GetUsageHistoryResponse): UsageHistoryResponse {
  return {
    source: usageSourceOf(resp.source),
    reason: resp.reason,
    startMs: ms(resp.start) ?? 0,
    stepSeconds: Number(resp.stepSeconds),
    points: resp.points,
    series: mapSeries(resp.series),
    restartsAvailable: resp.restartsAvailable,
    restarts: resp.restarts.map(r => ({ atMs: ms(r.at) ?? 0, pod: r.pod, container: r.container, oom: r.oom })),
    requestsSource: resp.requestsSource === PbUsageRequestsSource.HISTORY ? 'history'
      : resp.requestsSource === PbUsageRequestsSource.CURRENT ? 'current' : '',
    current: resp.current ? {
      pods: resp.current.pods,
      cpuRequests: resp.current.cpuRequests,
      memoryRequests: resp.current.memoryRequests,
      cpuLimits: resp.current.cpuLimits,
      memoryLimits: resp.current.memoryLimits,
    } : undefined,
    podsKnownSinceMs: ms(resp.podsKnownSince),
    fullInSeconds: resp.fullInSeconds === undefined ? undefined : Number(resp.fullInSeconds),
    partial: resp.partial,
    tooLarge: resp.tooLarge,
    podsUnknown: resp.podsUnknown,
  }
}

export async function getNodeStats(
  client: Client<typeof StatsService>,
  clusterId: string,
  nodeName: string
): Promise<NodeStatsResponse> {
  const resp = await client.getNodeStats({ clusterId, nodeName })
  return mapNodeStatsResponse(resp)
}

function mapNodeStatsResponse(resp: GetNodeStatsResponse): NodeStatsResponse {
  return {
    nodeName: resp.node?.name ?? '',
    cpu: {
      usageNanoCores: Number(resp.node?.cpu?.usageNanoCores ?? 0),
    },
    memory: {
      workingSetBytes: Number(resp.node?.memory?.workingSetBytes ?? 0),
      availableBytes: Number(resp.node?.memory?.availableBytes ?? 0),
    },
    fs: {
      usedBytes: Number(resp.node?.fs?.usedBytes ?? 0),
      capacityBytes: Number(resp.node?.fs?.capacityBytes ?? 0),
      availableBytes: Number(resp.node?.fs?.availableBytes ?? 0),
    },
    pods: resp.pods.map(mapPodStats),
  }
}

function mapPodStats(pod: PodStats): PodStatsInfo {
  return {
    name: pod.podRef?.name ?? '',
    namespace: pod.podRef?.namespace ?? '',
    uid: pod.podRef?.uid ?? '',
    cpu: {
      usageNanoCores: Number(pod.cpu?.usageNanoCores ?? 0),
    },
    memory: {
      workingSetBytes: Number(pod.memory?.workingSetBytes ?? 0),
      availableBytes: Number(pod.memory?.availableBytes ?? 0),
    },
    volumes: (pod.volume ?? []).map(vol => ({
      name: vol.name ?? '',
      pvcName: vol.pvcRef?.name || undefined,
      pvcNamespace: vol.pvcRef?.namespace || undefined,
      fs: {
        usedBytes: Number(vol.fs?.usedBytes ?? 0),
        capacityBytes: Number(vol.fs?.capacityBytes ?? 0),
        availableBytes: Number(vol.fs?.availableBytes ?? 0),
      },
    })),
  }
}
