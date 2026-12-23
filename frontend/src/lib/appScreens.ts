/**
 * appScreens.ts — the app's screens that other places point at: their name,
 * their icon and where they are. The Reports menu draws its items with these
 * icons and titles and What's new links to these screens, so a feature looks
 * the same in the announcement and where the user then finds it.
 *
 * App screens have a fixed path; cluster reports live under the selected
 * cluster (contextStore.buildReportPath), so without a cluster they have no
 * path and a link to one goes to the Clusters report instead.
 */
import type { Component } from 'vue'
import { Activity, Cable, FileCog, LayoutGrid, Package, Settings, Shield } from 'lucide-vue-next'

export type AppScreenId =
  | 'clusters'
  | 'kubeconfig'
  | 'settings'
  | 'permissions'
  | 'port-forwards'
  | 'cluster-dashboard'
  | 'helm-releases'

export interface AppScreen {
  title: string
  icon: Component
  /** An app screen's path. */
  path?: string
  /** A cluster report's segment under the selected cluster. */
  report?: string
}

export const APP_SCREENS: Readonly<Record<AppScreenId, AppScreen>> = {
  'clusters': { title: 'Clusters', icon: LayoutGrid, path: '/clusters' },
  'kubeconfig': { title: 'Kubeconfig', icon: FileCog, path: '/kubeconfig' },
  'settings': { title: 'Settings', icon: Settings, path: '/settings' },
  'permissions': { title: 'Permissions', icon: Shield, report: 'permissions' },
  'port-forwards': { title: 'Port Forwards', icon: Cable, report: 'port-forwards' },
  'cluster-dashboard': { title: 'Cluster Dashboard', icon: Activity, report: 'cluster-dashboard' },
  'helm-releases': { title: 'Helm Releases', icon: Package, report: 'helm-releases' },
}

/**
 * The cluster reports in the order every list of them shows: the dashboard,
 * a cluster's default screen, first. The sidebar's Reports section and the
 * cluster page both draw from it, so the two never disagree.
 */
export const CLUSTER_REPORTS = ['cluster-dashboard', 'permissions', 'port-forwards', 'helm-releases'] as const satisfies readonly AppScreenId[]

export type ClusterReportId = (typeof CLUSTER_REPORTS)[number]

/**
 * Where a screen is now: its path, or for a cluster report the path
 * `reportPath` builds under the selected cluster, else the Clusters report.
 */
export function appScreenPath(id: AppScreenId, reportPath: (report: string) => string | null): string {
  const screen = APP_SCREENS[id]
  if (screen.path) return screen.path
  return (screen.report && reportPath(screen.report)) || APP_SCREENS.clusters.path!
}
