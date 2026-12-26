/**
 * clusterDashboardTabs.ts — the tabs of Cluster Dashboard, each a child route
 * of /c/:cluster/reports/cluster-dashboard so a link can point straight at a
 * tab. The router builds its child routes from this list and the page draws
 * its tab bar from it: a new tab is one entry here.
 *
 * The first tab is the report's default (the parent path itself) and carries
 * the route name 'cluster-dashboard' every link and check uses.
 */
import type { RouteComponent, RouteLocationNormalizedLoaded } from 'vue-router'

export type ClusterDashboardTabId = 'overview' | 'upgrade' | 'node-groups'

export interface ClusterDashboardTab {
  id: ClusterDashboardTabId
  title: string
  /** Path under reports/cluster-dashboard ('' for the default tab). */
  path: string
  routeName: string
  component: () => Promise<RouteComponent>
}

export const CLUSTER_DASHBOARD_TABS: readonly ClusterDashboardTab[] = [
  {
    id: 'overview', title: 'Overview', path: '', routeName: 'cluster-dashboard',
    component: () => import('./ClusterDashboardOverview.vue'),
  },
  {
    id: 'upgrade', title: 'Upgrade', path: 'upgrade', routeName: 'cluster-dashboard-upgrade',
    component: () => import('./upgrade/UpgradeReadinessTab.vue'),
  },
  {
    id: 'node-groups', title: 'Node groups', path: 'node-groups', routeName: 'cluster-dashboard-node-groups',
    component: () => import('./nodeGroups/NodeGroupsTab.vue'),
  },
]

/** Route names of every Cluster Dashboard tab. */
export const CLUSTER_DASHBOARD_ROUTE_NAMES: readonly string[] = CLUSTER_DASHBOARD_TABS.map((tab) => tab.routeName)

/** The tab a route shows; undefined off Cluster Dashboard. */
export function clusterDashboardTabOf(route: Pick<RouteLocationNormalizedLoaded, 'name'>): ClusterDashboardTab | undefined {
  return CLUSTER_DASHBOARD_TABS.find((tab) => tab.routeName === route.name)
}
