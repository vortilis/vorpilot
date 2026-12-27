/**
 * useCatalogMembership.ts — the one rule that keeps the UI inside the user's
 * cluster catalog: whatever is bound to
 * a cluster exists only while the live catalog holds that cluster.
 *
 * A cluster leaves the catalog through a REMOVED event (visibility policy
 * change, a remote cluster's registration removed, a kubeconfig context deleted) or by
 * missing from the list a reopened catalog returns (groups changed — the
 * stream is replaced, there is no REMOVED). Neither is acted on at once:
 * - REMOVED waits CATALOG_REMOVED_GRACE_MS, which absorbs a REMOVED → ADDED
 *   pair from a non-atomic kubeconfig rewrite on Desktop;
 * - a snapshot difference of a REMOTE cluster waits CATALOG_SNAPSHOT_GRACE_MS:
 *   after a server restart or failover Scout serves the direct part once its
 *   readiness deadline (5 s by default) passes and remote clusters follow as
 *   ADDED. A direct
 *   cluster is always in that part, so its difference waits only the short grace.
 * ADDED of the same cluster cancels the wait. While it waits the cluster is
 * already out of every list (it is not in clustersStore) and the subscription
 * gate is closed, but nothing is torn down.
 *
 * A confirmed departure, in this order: cancel the open action dialogs of the
 * cluster's view and leave its route (await router.replace — ResourceView saves
 * table state in onBeforeRouteLeave, which must not run after the cleanup);
 * stop if the cluster came back meanwhile; drop the cluster's queued notices
 * (actionDialogsStore, whatever the route); clear the active context (stops
 * namespaces and discovery), close the bottom-panel tabs (ending exec / shell
 * sessions), drop recent views, table state, the namespace hints, the labels
 * its nodes were grouped by, the upgrade-readiness report, a failed cloud sign-in's sentence and the cluster
 * cache, then one notification per burst. Discovery and pinned views get the catalog check
 * injected (they cannot import clustersStore without creating its listeners).
 * The route is left only when the URL names the cluster (the `/c/:cluster`
 * param, the cluster page's `context` — which leaves for the Clusters report —
 * or either side of the compare page): an admin removing a
 * remote cluster on an extension's admin page stays there. Port-forward sessions are not touched
 * by design: this rule never closes them, they live on in Scout and the local helper.
 *
 * The URL naming a cluster the live catalog lacks (deep link, restored route,
 * Back into history) gets the same treatment, and a cluster that already left
 * in this page lifetime is not announced twice.
 *
 * A changed identity (groups) clears what was read under the old groups:
 * the cache of every other cluster and every upgrade report go, the routed cluster's slots are
 * emptied (except namespaces, which contextStore reopens itself), and once the
 * catalog is live again with every routed cluster still in it, `dataViewEpoch`
 * remounts the routed data view so it reopens its streams (the compare page
 * reads both manifests again). Clusters the new groups no
 * longer see leave through the rule above (a reopened list).
 *
 * Mounted once, from App.vue; timers end with it.
 */
import { onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useClustersStore } from '@/stores/clustersStore'
import { useContextStore } from '@/stores/contextStore'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import { useRecentViewsStore } from '@/stores/recentViewsStore'
import { useTableStateStore } from '@/stores/tableStateStore'
import { useClusterCacheStore } from '@/stores/clusterCache'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { usePinnedViewsStore } from '@/stores/pinnedViewsStore'
import { useNamespaceScopeStore } from '@/stores/namespaceScopeStore'
import { useNotifications } from '@/composables/useNotifications'
import { dataViewEpoch, onIdentityChange } from '@/composables/useIdentityChange'
import { NAMESPACES_SLOT_KEY } from '@/stores/contextStore'
import { clusterLabel, isRemoteCluster } from '@/lib/clusterDisplay'
import { remoteClusterMayJoinLate } from '@/lib/remoteClusterStatus'
import type { ClusterInfo } from '@/services/adapters/types'
import { parseCompareQuery } from '@/lib/resourceCompare'
import { forgetAllUpgradeReadiness, forgetUpgradeReadiness } from '@/features/reports/upgrade/useUpgradeReadiness'
import { useNodeGroupChoice } from '@/features/reports/nodeGroups/useNodeGroupChoice'
import { forgetCloudSignIn } from '@/features/clusters/useCloudContextSignIn'

export const CATALOG_REMOVED_GRACE_MS = 2_000
export const CATALOG_SNAPSHOT_GRACE_MS = 30_000
/** Departures confirmed within this window share one notification. */
const NOTICE_BATCH_MS = 300

/** How a cluster went missing: a REMOVED on a live stream, or a reopened list. */
export type DepartureKind = 'removed' | 'snapshot'

/**
 * Wait before a departure is acted on. Only a remote cluster missing from a
 * reopened list waits long; without a record (a URL naming an unknown id —
 * reload, new tab, bookmark) the extension says whether the id may join late
 * (RemoteClusters.mayJoinLate); without an extension it waits the short grace.
 */
export function departureGraceMs(kind: DepartureKind, clusterId: string, cluster?: ClusterInfo): number {
  if (kind === 'removed') return CATALOG_REMOVED_GRACE_MS
  const remote = cluster ? isRemoteCluster(cluster) : remoteClusterMayJoinLate(clusterId)
  return remote ? CATALOG_SNAPSHOT_GRACE_MS : CATALOG_REMOVED_GRACE_MS
}

export function useCatalogMembership(): void {
  const clustersStore = useClustersStore()
  const contextStore = useContextStore()
  const bottomPanel = useBottomPanelStore()
  const recentViews = useRecentViewsStore()
  const tableState = useTableStateStore()
  const namespaceScope = useNamespaceScopeStore()
  const nodeGroupChoice = useNodeGroupChoice()
  const cache = useClusterCacheStore()
  const dialogs = useActionDialogsStore()
  const { warning } = useNotifications()
  const router = useRouter()

  /** A live list arrived at least once: before it, the catalog says nothing. */
  const everLive = ref(false)
  const holds = (clusterId: string) => !!clustersStore.getCluster(clusterId)

  // Discovery parks instead of reconnecting to a cluster the live catalog lacks
  // (it would only get NotFound), and resumes only once the catalog holds it.
  useDiscoveryStore().setCatalogCheck({ isLive: () => clustersStore.isLive, holds })
  // Pinned views show only clusters the catalog holds: nothing before the
  // first list, a pin comes back with its cluster; until the first list the cap
  // counts every stored pin and none is pruned.
  usePinnedViewsStore().setCatalogHolds(holds, () => everLive.value)

  /** Clusters of the last live list, by context; null before the first one. */
  let snapshot: Map<string, ClusterInfo> | null = null
  /** The catalog left `live` since the last live list: the next one is a reopen. */
  let reopened = false
  /** deepLink: the URL named a cluster that was never in the catalog seen here. */
  const pending = new Map<string, { timer: ReturnType<typeof setTimeout>; label: string; deepLink: boolean }>()
  /** Announced in this page lifetime and not back yet. */
  const announced = new Set<string>()
  let noticeQueue: { label: string; deepLink: boolean }[] = []
  let noticeTimer: ReturnType<typeof setTimeout> | null = null
  /** An identity change waits for the reopened catalog before views remount. */
  let identityPending = false

  onIdentityChange(() => {
    cache.resetForIdentity(contextStore.cluster, [NAMESPACES_SLOT_KEY])
    forgetAllUpgradeReadiness()
    identityPending = true
  })

  /**
   * The clusters the current URL names: the `/c/:cluster` param, the cluster
   * page's `context` (Desktop), or both sides of the compare page (its query)
   * — a page showing either is left when that cluster goes.
   */
  function routeClusters(): string[] {
    const route = router.currentRoute.value
    const value = route.params.cluster
    if (typeof value === 'string' && value !== '') return [value]
    if (route.name === 'cluster-page' && typeof route.params.context === 'string' && route.params.context !== '') {
      return [route.params.context]
    }
    if (route.name === 'compare') {
      const sides = parseCompareQuery(route.query)
      if (sides) return [...new Set([sides.left.clusterId, sides.right.clusterId])]
    }
    return []
  }

  function cancel(clusterId: string): void {
    const entry = pending.get(clusterId)
    if (!entry) return
    clearTimeout(entry.timer)
    pending.delete(clusterId)
  }

  function schedule(clusterId: string, label: string, delay: number, deepLink = false): void {
    if (pending.has(clusterId)) return
    pending.set(clusterId, { label, deepLink, timer: setTimeout(() => void confirm(clusterId), delay) })
  }

  async function confirm(clusterId: string): Promise<void> {
    const entry = pending.get(clusterId)
    pending.delete(clusterId)
    if (!entry || clustersStore.getCluster(clusterId)) return
    if (!clustersStore.isLive) {
      // The catalog is reconnecting: decide on the list it comes back with.
      schedule(clusterId, entry.label, CATALOG_SNAPSHOT_GRACE_MS, entry.deepLink)
      return
    }
    await depart(clusterId, entry.label, entry.deepLink)
  }

  async function depart(clusterId: string, label: string, deepLink: boolean): Promise<void> {
    if (routeClusters().includes(clusterId)) {
      dialogs.dismissActionDialogs()
      // The cluster page goes back to the report it came from.
      await router.replace(router.currentRoute.value.name === 'cluster-page' ? '/clusters' : '/')
      // Back (ADDED) while the navigation ran: nothing else to tear down.
      if (clustersStore.getCluster(clusterId)) return
    }
    // Queued notices name this cluster whatever the route; the user can no
    // longer act on what they say.
    dialogs.dismissNotices(clusterId)
    if (contextStore.cluster === clusterId) contextStore.setCluster(null)
    bottomPanel.removeTabsForCluster(clusterId)
    recentViews.removeViewsForCluster(clusterId)
    tableState.clearCluster(clusterId)
    namespaceScope.forgetCluster(clusterId)
    nodeGroupChoice.forgetCluster(clusterId)
    forgetUpgradeReadiness(clusterId)
    forgetCloudSignIn(clusterId)
    cache.removeCluster(clusterId)
    if (!announced.has(clusterId)) {
      announced.add(clusterId)
      noticeQueue.push({ label, deepLink })
      if (!noticeTimer) noticeTimer = setTimeout(flushNotice, NOTICE_BATCH_MS)
    }
  }

  function flushNotice(): void {
    noticeTimer = null
    const queued = noticeQueue
    noticeQueue = []
    const gone = queued.filter(n => !n.deepLink).map(n => n.label)
    if (gone.length === 1) {
      warning(`Cluster ${gone[0]} is no longer available`, 'It was removed or hidden from you; its views and tabs were closed.')
    } else if (gone.length > 1) {
      warning(`${gone.length} clusters are no longer available`, `${gone.join(', ')} were removed or hidden from you; their views and tabs were closed.`)
    }
    for (const { label } of queued.filter(n => n.deepLink)) {
      warning(`Cluster ${label} is not available`, 'It does not exist or is hidden from you.')
    }
  }

  /**
   * The URL names a cluster the live catalog lacks (deep link, Back, restore).
   * No record to read the provider from, so the extension's answer picks the grace.
   */
  function checkRoute(): void {
    if (!clustersStore.isLive) return
    for (const clusterId of routeClusters()) {
      if (clustersStore.getCluster(clusterId)) continue
      // In the last list: this is a departure the membership watch has not
      // evaluated yet (same tick) — it schedules it with its label and kind.
      if (snapshot?.has(clusterId)) continue
      schedule(clusterId, clusterId, departureGraceMs('snapshot', clusterId), true)
    }
  }

  function evaluate(): void {
    if (!clustersStore.isLive) {
      if (snapshot) reopened = true
      return
    }
    everLive.value = true
    const current = new Map(clustersStore.clusters.map(c => [c.context, c] as const))
    if (snapshot) {
      const kind: DepartureKind = reopened ? 'snapshot' : 'removed'
      for (const [context, before] of snapshot) {
        if (!current.has(context)) schedule(context, clusterLabel(before), departureGraceMs(kind, context, before))
      }
    }
    for (const context of current.keys()) {
      if (!snapshot?.has(context)) {
        cancel(context)
        announced.delete(context)
      }
    }
    const wasReopen = reopened
    snapshot = current
    reopened = false
    if (identityPending && wasReopen) {
      identityPending = false
      const routed = routeClusters()
      if (routed.length > 0 && routed.every(id => current.has(id))) dataViewEpoch.value++
    }
    checkRoute()
  }

  // A string key: a MODIFIED (new array, same members) must not re-run this.
  watch(
    () => `${clustersStore.isLive ? 'live' : 'down'}\n${clustersStore.clusters.map(c => c.context).join('\n')}`,
    evaluate,
    { immediate: true },
  )
  watch(() => routeClusters().join('\n'), checkRoute)

  onUnmounted(() => {
    for (const { timer } of pending.values()) clearTimeout(timer)
    pending.clear()
    if (noticeTimer) clearTimeout(noticeTimer)
  })
}
