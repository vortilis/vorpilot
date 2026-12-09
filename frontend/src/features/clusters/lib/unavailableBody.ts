/**
 * unavailableBody.ts — when a cluster-scoped view shows the cluster page's
 * body (what is wrong and how to fix it) instead of its content.
 *
 * Desktop only (the Server keeps its views and banners). Only for a cluster
 * the live catalog holds in a state that blocks its data — UNVERIFIED or
 * UNHEALTHY — and only while the view has nothing to show: a view that
 * synced at least once keeps its frozen data under a banner. Not before the
 * catalog is live (a deep link on start would flash it), not for UNKNOWN (the
 * first check is running and the stream may start any moment), not for a
 * cluster missing from the live catalog (the catalog rule leaves its route).
 */
import type { ClusterInfo } from '@/services/adapters/types'
import { isRemoteCluster } from '@/lib/clusterDisplay'

export interface UnavailableBodyInput {
  desktop: boolean
  catalogLive: boolean
  /** The routed cluster as the live catalog holds it; undefined when it lacks it. */
  cluster: ClusterInfo | undefined
  /** The view synced at least once and holds data to show frozen. */
  synced: boolean
}

export function showsUnavailableBody(input: UnavailableBodyInput): boolean {
  const { desktop, catalogLive, cluster, synced } = input
  if (!desktop || !catalogLive || !cluster || synced || isRemoteCluster(cluster)) return false
  return cluster.status === 'CLUSTER_STATUS_UNVERIFIED' || cluster.status === 'CLUSTER_STATUS_UNHEALTHY'
}
