/**
 * wails-stats.ts — StatsService operations for WailsAdapter.
 * Standalone functions delegated from the main WailsAdapter class.
 * Includes: GetNodeStats, GetClusterUsage, GetUsageHistory and the node
 * groups (ListNodeGroupLabels, GetNodeGroupUsage), unary via embedded Scout.
 *
 * Normalizes Go JSON responses: Go omits empty slices as null,
 * so arrays need a fallback to [] for safe iteration; optional pairs of
 * GetClusterUsage are omitted (omitempty) and stay undefined.
 */
import {
  GetClusterUsage, GetNodeGroupUsage, GetNodeStats, GetUsageHistory, ListNodeGroupLabels,
} from '../../../wailsjs/go/backend/ScoutBackend'
import type {
  ClusterUsageResponse, NodeGroupLabelsResponse, NodeGroupUsageRequest, NodeGroupUsageResponse, NodeStatsResponse,
  UsageHistoryRequest, UsageHistoryResponse,
} from './types-stats'

export async function getNodeStats(
  clusterId: string,
  nodeName: string
): Promise<NodeStatsResponse> {
  const resp = await GetNodeStats({ clusterId, nodeName })
  // Normalize: Go omits empty slices (null instead of [])
  return {
    ...resp,
    pods: (resp.pods ?? []).map(pod => ({
      ...pod,
      volumes: pod.volumes ?? [],
    })),
  } as NodeStatsResponse
}

export async function getClusterUsage(clusterId: string): Promise<ClusterUsageResponse> {
  const resp = await GetClusterUsage(clusterId)
  return {
    ...resp,
    nodes: resp.nodes ?? [],
    pvcs: resp.pvcs ?? [],
  } as ClusterUsageResponse
}

/** GetUsageHistory: the binding already sends gaps as null and times in ms. */
export async function getUsageHistory(req: UsageHistoryRequest): Promise<UsageHistoryResponse> {
  const resp = await GetUsageHistory(req)
  return {
    ...resp,
    series: (resp.series ?? []).map(series => ({ ...series, values: series.values ?? [] })),
    restarts: resp.restarts ?? [],
  } as UsageHistoryResponse
}

export async function listNodeGroupLabels(clusterId: string): Promise<NodeGroupLabelsResponse> {
  const resp = await ListNodeGroupLabels(clusterId)
  return { ...resp, labels: resp.labels ?? [] } as NodeGroupLabelsResponse
}

export async function getNodeGroupUsage(req: NodeGroupUsageRequest): Promise<NodeGroupUsageResponse> {
  const resp = await GetNodeGroupUsage(req)
  return {
    ...resp,
    missingLabels: resp.missingLabels ?? [],
    groups: (resp.groups ?? []).map(group => ({
      ...group, values: group.values ?? [], series: group.series ?? [], costIncompletePoints: group.costIncompletePoints ?? [],
    })),
  } as NodeGroupUsageResponse
}
