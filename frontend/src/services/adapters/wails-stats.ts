/**
 * wails-stats.ts — StatsService operations for WailsAdapter.
 * Standalone functions delegated from the main WailsAdapter class.
 * Includes: GetNodeStats, GetClusterUsage and GetUsageHistory,
 * unary via embedded Scout.
 *
 * Normalizes Go JSON responses: Go omits empty slices as null,
 * so arrays need a fallback to [] for safe iteration; optional pairs of
 * GetClusterUsage are omitted (omitempty) and stay undefined.
 */
import { GetClusterUsage, GetNodeStats, GetUsageHistory } from '../../../wailsjs/go/backend/ScoutBackend'
import type { ClusterUsageResponse, NodeStatsResponse, UsageHistoryRequest, UsageHistoryResponse } from './types-stats'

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
