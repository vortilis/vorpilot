/**
 * clusterHealthTabs.ts — the tabs of Cluster Health, each a child route of
 * /c/:cluster/reports/cluster-health so a link can point straight at a tab.
 * The router builds its child routes from this list and the page draws its
 * tab bar from it: a new tab is one entry here.
 *
 * The first tab is the report's default (the parent path itself) and keeps
 * the route name 'cluster-health' every older link and check uses.
 */
import type { RouteComponent, RouteLocationNormalizedLoaded } from 'vue-router'

export type ClusterHealthTabId = 'overview' | 'upgrade'

export interface ClusterHealthTab {
  id: ClusterHealthTabId
  title: string
  /** Path under reports/cluster-health ('' for the default tab). */
  path: string
  routeName: string
  component: () => Promise<RouteComponent>
}

export const CLUSTER_HEALTH_TABS: readonly ClusterHealthTab[] = [
  {
    id: 'overview', title: 'Overview', path: '', routeName: 'cluster-health',
    component: () => import('./ClusterHealthOverview.vue'),
  },
  {
    id: 'upgrade', title: 'Upgrade', path: 'upgrade', routeName: 'cluster-health-upgrade',
    component: () => import('./upgrade/UpgradeReadinessTab.vue'),
  },
]

/** Route names of every Cluster Health tab. */
export const CLUSTER_HEALTH_ROUTE_NAMES: readonly string[] = CLUSTER_HEALTH_TABS.map((tab) => tab.routeName)

/** The tab a route shows; undefined off Cluster Health. */
export function clusterHealthTabOf(route: Pick<RouteLocationNormalizedLoaded, 'name'>): ClusterHealthTab | undefined {
  return CLUSTER_HEALTH_TABS.find((tab) => tab.routeName === route.name)
}
