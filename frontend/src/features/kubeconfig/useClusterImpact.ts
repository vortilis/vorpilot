/**
 * useClusterImpact — what a context's cluster has open in the app (pinned
 * views, the open cluster, panel tabs, live port-forwards), for the warnings
 * of an edit that renames or deletes it: the kubeconfig page's dialogs and a
 * cloud sync's deletion of gone entries.
 */
import { usePinnedViewsStore } from '@/stores/pinnedViewsStore'
import { useContextStore } from '@/stores/contextStore'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import { usePortForwardStore } from '@/stores/portForwardStore'
import type { ClusterImpact } from './kubeconfigEdit'

/** A port-forward that is not over yet. */
const LIVE_FORWARD = new Set(['active', 'unhealthy', 'pending-helper', 'attached', 'closing'])

export function useClusterImpact(): (name: string) => ClusterImpact {
  const pinnedViews = usePinnedViewsStore()
  const contextStore = useContextStore()
  const bottomPanel = useBottomPanelStore()
  const portForwards = usePortForwardStore()

  /** What the cluster of context name has open in the app. */
  return function clusterImpact(name: string): ClusterImpact {
    let forwards = 0
    for (const session of portForwards.sessions.values()) {
      if (session.clusterId === name && LIVE_FORWARD.has(session.status)) forwards++
    }
    return {
      pinnedViews: pinnedViews.pinnedViews.filter(pin => pin.cluster === name).length,
      open: contextStore.cluster === name,
      panelTabs: bottomPanel.tabs.filter(tab => tab.resourceRef?.clusterId === name || tab.shellClusterId === name).length,
      portForwards: forwards,
    }
  }
}
