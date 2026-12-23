/**
 * clusterPageReports.ts — the report buttons of the cluster page (Desktop):
 * the cluster reports in the order the sidebar lists them (CLUSTER_REPORTS),
 * with the page's own sentence-case labels. Port Forwards only where
 * port-forward is offered. The page is Desktop's, where the user is the
 * cluster's admin, so no report is held back for a non-admin here.
 */
import type { Component } from 'vue'
import { APP_SCREENS, CLUSTER_REPORTS, type ClusterReportId } from '@/lib/appScreens'

export interface ClusterPageReport {
  id: ClusterReportId
  label: string
  icon: Component
  /** The report's segment under /c/:cluster/reports/. */
  report: string
}

const LABELS: Readonly<Record<ClusterReportId, string>> = {
  'cluster-dashboard': 'Cluster dashboard',
  'permissions': 'Permissions',
  'port-forwards': 'Port forwards',
  'helm-releases': 'Helm releases',
}

export function clusterPageReports(portForwardAvailable: boolean): ClusterPageReport[] {
  return CLUSTER_REPORTS
    .filter(id => id !== 'port-forwards' || portForwardAvailable)
    .map(id => ({ id, label: LABELS[id], icon: APP_SCREENS[id].icon, report: APP_SCREENS[id].report! }))
}
