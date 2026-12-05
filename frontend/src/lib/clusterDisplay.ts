/**
 * clusterDisplay.ts — how a cluster is named and treated in the UI.
 *
 * The cluster key is `context`: routes (`/c/<context>`), pinned and recent
 * views, and every Scout RPC carry it. For a direct (kubeconfig) cluster the
 * context is also what the user has always seen, so it stays the label. A
 * remote cluster's context is an extension's opaque key; the only readable
 * handle is its display name in `name`. Everything here maps
 * "context → what to show" and "what the user typed → context" through the
 * live list, so no surface ever stores or routes by the display name — the
 * name is not unique and not stable (the extension may change it on a
 * collision with a direct context).
 *
 * Remote clusters exist only where an extension serves them (gRPC-Web
 * transport). Their status is the health of their connection the server checks:
 * HEALTHY, DEGRADED (a recoverable failure — the status itself stops no
 * subscription), UNHEALTHY (lasting or terminal — useClusterSubscriptionGate
 * pauses live data), or UNKNOWN (not checked yet, stale, or not ACTIVE).
 * UNKNOWN and DEGRADED are not "unavailable" (they survive "Hide unavailable");
 * a remote cluster is always opened without a probe — the health check is the
 * server's, not a sign-in. The remote predicates below are views of
 * lib/remoteClusterStatus, the one projection every surface shares.
 *
 * Pure functions take the list explicitly; `useClusterDisplayName` binds
 * them to the clusters store for templates. Lookups are linear on purpose: the
 * list is tens to low hundreds of entries and the callers render at most a
 * few dozen labels, so an index would cost more memory than it saves time.
 */
import { useClustersStore } from '@/stores/clustersStore'
import type { ClusterInfo } from '@/services/adapters/types'
import type { ClusterOption } from '@/services/commandParser'
import { remoteClusterState } from './remoteClusterStatus'

type ClusterIdentity = Pick<ClusterInfo, 'name' | 'context' | 'provider'>

/**
 * True for a remote cluster (CLUSTER_PROVIDER_REMOTE). An absent provider (an older
 * scout, placeholder records) reads as DIRECT, matching the adapter contract.
 */
export function isRemoteCluster(c: Pick<ClusterInfo, 'provider'>): boolean {
  return c.provider === 'CLUSTER_PROVIDER_REMOTE'
}

/**
 * Label for a list record: the display name for a remote cluster (context
 * if the name is empty), the context for a direct one — the label direct
 * clusters always had, whatever their kubeconfig cluster name is.
 */
export function clusterLabel(c: ClusterIdentity): string {
  return isRemoteCluster(c) && c.name ? c.name : c.context
}

/**
 * Label for a stored context. A context missing from the list (a removed
 * cluster, a pin from another deployment, a list not loaded yet) is shown
 * as is — the context is the only thing known about it.
 */
export function clusterDisplayName(context: string, catalog: readonly ClusterIdentity[]): string {
  const cluster = catalog.find(c => c.context === context)
  return cluster ? clusterLabel(cluster) : context
}

/** A cluster Scout last found healthy. */
export function isHealthyStatus(status: string): boolean {
  return status === 'CLUSTER_STATUS_HEALTHY'
}

/**
 * Typed sign-in-expired (was live, now frozen). Strict equality on the typed
 * reason, never a match on the error message. Shown like UNVERIFIED (gray,
 * lock); only the words differ.
 */
export function isNeedsAuth(c: Pick<ClusterInfo, 'reason'>): boolean {
  return c.reason === 'CLUSTER_STATUS_REASON_NEEDS_AUTH'
}

type RemoteStatusInput = Pick<ClusterInfo, 'provider' | 'phase' | 'status' | 'reason'>

/**
 * Remote cluster in a neutral state — not checked yet, a stale check, or a
 * registration that is not ACTIVE (its phase then names it). Shown with a
 * neutral chip rather than the red one, and not counted as unavailable.
 * Every remote predicate here reads lib/remoteClusterStatus, the single projection.
 */
export function isRemoteStatusUnknown(c: RemoteStatusInput): boolean {
  if (!isRemoteCluster(c)) return false
  const { health } = remoteClusterState(c)
  return health === 'unknown' || health === 'inactive'
}

/** Remote cluster in a recoverable failure: amber, still available. */
export function isRemoteDegraded(c: RemoteStatusInput): boolean {
  return isRemoteCluster(c) && remoteClusterState(c).health === 'degraded'
}

/** Remote cluster whose health check fails — DEGRADED or UNHEALTHY. */
export function isRemoteHealthProblem(c: RemoteStatusInput): boolean {
  if (!isRemoteCluster(c)) return false
  const { health } = remoteClusterState(c)
  return health === 'degraded' || health === 'unhealthy'
}

/**
 * Whether a click on the cluster navigates straight away. HEALTHY clusters
 * always did. Remote clusters do too: their health is the server's check,
 * not a sign-in, so routing them through probeAndSwitch would only add a
 * spinner in front of the same navigation.
 */
export function switchesWithoutProbe(c: Pick<ClusterInfo, 'provider' | 'status'>): boolean {
  return isHealthyStatus(c.status) || isRemoteCluster(c)
}

/**
 * Clusters offered by `ctx` autocomplete: HEALTHY (direct switch), UNVERIFIED
 * (click-to-connect) and remote clusters (direct switch). The
 * option's label is what the user sees and searches, its context is what the
 * command executes.
 */
export function switchableContextOptions(catalog: readonly ClusterInfo[]): ClusterOption[] {
  return catalog
    .filter(c =>
      c.status === 'CLUSTER_STATUS_HEALTHY'
      || c.status === 'CLUSTER_STATUS_UNVERIFIED'
      || isRemoteCluster(c))
    .map(c => ({ context: c.context, label: clusterLabel(c) }))
}

/**
 * Resolve an argument typed into `ctx <arg>` to a list record.
 *
 * An exact context wins, so direct clusters resolve exactly as before. Failing
 * that, the argument is matched case-insensitively against remote display
 * names — case-insensitively because the command parser lowercases its input.
 * An ambiguous name (two remote clusters differing only in case) resolves to
 * nothing rather than to an arbitrary one; the caller then treats the argument
 * as a context.
 */
export function findTypedCluster(typed: string, catalog: readonly ClusterInfo[]): ClusterInfo | undefined {
  const exact = catalog.find(c => c.context === typed)
  if (exact) return exact
  const wanted = typed.toLowerCase()
  const byName = catalog.filter(c => isRemoteCluster(c) && clusterLabel(c).toLowerCase() === wanted)
  return byName.length === 1 ? byName[0] : undefined
}

/**
 * Store-bound `clusterDisplayName` for templates. The returned function reads
 * `clusters` on every call, so a template using it re-renders when the list
 * changes (a remote cluster renamed, a cluster added after a pin was made).
 */
export function useClusterDisplayName(): (context: string) => string {
  const clustersStore = useClustersStore()
  return (context: string) => clusterDisplayName(context, clustersStore.clusters)
}
