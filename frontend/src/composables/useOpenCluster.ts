/**
 * useOpenCluster — opens a cluster the way the cluster switcher always has,
 * for every surface that offers to open one (the switcher, the kubeconfig page).
 *
 * A cluster Scout found healthy, or a remote one (its health is the server's
 * check, not a sign-in), opens at once. Any other is probed first through
 * clustersStore.probeAndSwitch — the click-to-connect contract of exec
 * sign-in: an interactive plugin starts only on the user's click — and opens
 * when the probe call did not fail, the click is still the latest intent, the
 * route has not moved to another cluster meanwhile and the cluster is still
 * in the catalog.
 *
 * "Did not fail" differs by transport. On gRPC-Web the probe answers with its
 * verdict, so a failed probe does not open. On Wails (Desktop) the probe
 * answers at once and the verdict follows on the cluster stream: the cluster
 * opens right away and its view shows "Connecting…", then what is wrong and
 * how to fix it, in place of the table (features/clusters/ClusterUnavailableBody).
 */
import { useRoute } from 'vue-router'
import { useClustersStore } from '@/stores/clustersStore'
import { switchesWithoutProbe } from '@/lib/clusterDisplay'
import type { ClusterInfo } from '@/services/adapters/types'

export function useOpenCluster() {
  const route = useRoute()
  const clustersStore = useClustersStore()

  /**
   * Opens cluster through navigate (the caller's route for it); resolves
   * once navigated or given up.
   */
  async function openCluster(cluster: ClusterInfo, navigate: (context: string) => void): Promise<void> {
    if (switchesWithoutProbe(cluster)) {
      navigate(cluster.context)
      return
    }
    const initialCluster = route.params.cluster as string | undefined
    const shouldSwitch = await clustersStore.probeAndSwitch(cluster.context)
    if (!shouldSwitch) return
    // Manual navigation to another cluster mid-probe wins.
    if (route.params.cluster !== initialCluster) return
    // The cluster may have left the catalog mid-probe.
    if (!clustersStore.clusters.some(c => c.context === cluster.context)) return
    navigate(cluster.context)
  }

  return { openCluster }
}
