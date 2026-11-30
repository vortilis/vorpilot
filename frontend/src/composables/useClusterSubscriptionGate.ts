/**
 * useClusterSubscriptionGate.ts — reactive "may I open a watch on this cluster now?" gate.
 *
 * Exec-auth clusters sign in asynchronously. Opening a
 * watchResources stream against a still-UNVERIFIED cluster is rejected by scout
 * with FailedPrecondition; for the global-`scout:error` families that rejection is not routed
 * to the per-sub stream, so recovery waits the 70s no-activity timer (~67s late data). This
 * gate lets subscription call sites defer (and tear down) while the cluster is in a known
 * not-ready state, and (re)subscribe on the transition back out of it.
 *
 * Semantics are a BLOCK-LIST, not an allow-list: block only the explicit bad states
 * (UNVERIFIED / UNHEALTHY); allow HEALTHY, UNKNOWN, DEGRADED (a remote cluster's
 * recoverable failure — open sessions survive it) and absent/undefined. The inversion is
 * deliberate — it keeps non-Desktop deployments (where the bug doesn't exist and clusters
 * load async) and deep-link/refresh from regressing into a "blocked until clustersStore
 * loads" state.
 *
 * The gate narrows "absent" to "absent before the catalog is live": once
 * clustersStore holds a live list, a cluster missing from it is hidden by the visibility
 * policy or gone, every watch on it ends in NotFound, and the gate blocks it. A cluster that
 * returns (ADDED) re-opens the gate like any other transition.
 *
 * `canSubscribe` reads `clustersStore.getCluster` inside the computed, so it re-evaluates
 * when the cluster appears in the store or its status flips — that reactivity is what drives
 * the (re)subscribe / teardown at every call site.
 */
import { computed, toValue, type ComputedRef, type MaybeRefOrGetter } from 'vue'
import { useClustersStore } from '@/stores/clustersStore'
import type { ClusterStatusReason } from '@/services/adapters/types-core'
import { isRemoteDegraded } from '@/lib/clusterDisplay'
import { remoteClusterState } from '@/lib/remoteClusterStatus'

export interface ClusterSubscriptionGate {
  /** Current status string of the cluster, or undefined if not (yet) known. */
  status: ComputedRef<string | undefined>
  /** Current typed reason, or undefined if not (yet) known. */
  reason: ComputedRef<ClusterStatusReason | undefined>
  /**
   * True unless the cluster is explicitly UNVERIFIED or UNHEALTHY, or the live
   * catalog does not hold it. Absent before the catalog is live: allowed.
   */
  canSubscribe: ComputedRef<boolean>
  /**
   * True when the cluster's control-plane is UNHEALTHY (connectivity-red) — the authoritative
   * Scout-side reachability signal: the periodic /version health-check for a direct cluster,
   * the server's connection health check for a remote cluster (a failure lasting
   * the unhealthy-after time, 1 min by default; no connection on any serving
   * replica, without DEGRADED first; or a terminal one; DEGRADED does not count). Distinct from
   * needsAuth (a sign-in-expired reason). Connection indicators fold this in as a top-priority
   * "connection lost" state, since a silently-dead watch stream leaves per-slot connectionHealth
   * stuck 'live'.
   */
  unreachable: ComputedRef<boolean>
  /**
   * True ONLY when reason === 'CLUSTER_STATUS_REASON_NEEDS_AUTH' (strict equality).
   * Contract: any non-NEEDS_AUTH value (UNSPECIFIED / undefined / no cluster)
   * ⇒ false ⇒ gray surfaces auto-clear on re-heal. The strict equality is
   * deliberate — do not loosen to a truthy/string check.
   */
  needsAuth: ComputedRef<boolean>
  /**
   * Remote cluster in DEGRADED: a recoverable connection failure.
   * Surfaces turn amber and keep everything open; it
   * changes neither canSubscribe nor unreachable.
   */
  degraded: ComputedRef<boolean>
  /**
   * "Degraded · <reason>" while degraded (with the replicas note when Scout
   * reports a partial loss), else undefined.
   */
  degradedSummary: ComputedRef<string | undefined>
}

export function useClusterSubscriptionGate(
  clusterId: MaybeRefOrGetter<string | null | undefined>
): ClusterSubscriptionGate {
  const clustersStore = useClustersStore()

  const status = computed<string | undefined>(() => {
    const ctx = toValue(clusterId)
    if (!ctx) return undefined
    return clustersStore.getCluster(ctx)?.status
  })

  const reason = computed<ClusterStatusReason | undefined>(() => {
    const ctx = toValue(clusterId)
    if (!ctx) return undefined
    return clustersStore.getCluster(ctx)?.reason
  })

  const canSubscribe = computed<boolean>(() => {
    const s = status.value
    if (s === 'CLUSTER_STATUS_UNVERIFIED' || s === 'CLUSTER_STATUS_UNHEALTHY') return false
    // The one exception to allow-by-default for an absent cluster:
    // once the catalog is live, a cluster it does not hold is hidden or gone
    // (Scout answers NotFound), so watching it would only reconnect forever.
    // Before the first live list (deep link, refresh) absent still allows.
    const ctx = toValue(clusterId)
    return !(ctx && clustersStore.isLive && s === undefined)
  })

  const needsAuth = computed<boolean>(
    () => reason.value === 'CLUSTER_STATUS_REASON_NEEDS_AUTH',
  )

  // Connectivity-red: Scout flipped the cluster to UNHEALTHY (control-plane unreachable).
  // This is the authoritative "connection lost" signal for surfaces that otherwise rely on a
  // per-slot watch-stream state machine (which can't see a silent VPN cut).
  const unreachable = computed<boolean>(
    () => status.value === 'CLUSTER_STATUS_UNHEALTHY',
  )

  // Remote DEGRADED, read through the one projection (lib/remoteClusterStatus)
  // so the amber surfaces say exactly what the cluster switcher says.
  const degradedSummary = computed<string | undefined>(() => {
    const ctx = toValue(clusterId)
    const cluster = ctx ? clustersStore.getCluster(ctx) : undefined
    if (!cluster || !isRemoteDegraded(cluster)) return undefined
    return remoteClusterState(cluster).summary
  })
  const degraded = computed<boolean>(() => degradedSummary.value !== undefined)

  return { status, reason, canSubscribe, needsAuth, unreachable, degraded, degradedSummary }
}
