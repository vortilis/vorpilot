/**
 * useApplyWarningsNotice.ts — the notice after a write that tells the API
 * server's warnings the user has not seen yet (lib/applyWarnings.ts): what the
 * write drew beyond the dry-run its confirmation showed. Nothing new, no
 * notice. A notice (actionDialogsStore), not a toast: it waits for the open
 * dialogs, survives the navigation a create makes, and stays out of the
 * notification history kept in localStorage — the texts are the server's.
 *
 * A cluster the live catalog no longer holds gets no notice: a write that
 * ends after its cluster left (during the departure grace, or later) would
 * otherwise queue one after useCatalogMembership dropped that cluster's
 * notices. Before the first live list the catalog says nothing, and the
 * notice goes (the rule of useClusterSubscriptionGate).
 */
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useClustersStore } from '@/stores/clustersStore'
import { useClusterDisplayName } from '@/lib/clusterDisplay'
import {
  groupWarnings,
  hasWarnings,
  unseenWarnings,
  type ApplyWarnings,
} from '@/lib/applyWarnings'

export function useApplyWarningsNotice() {
  const dialogs = useActionDialogsStore()
  const clusters = useClustersStore()
  const clusterName = useClusterDisplayName()

  /**
   * Queue a notice with what after adds to before (all of after when there
   * was no dry-run); nothing new, or a cluster gone from the live catalog,
   * queues nothing.
   */
  function noticeUnseen(opts: {
    clusterId: string
    title: string
    before?: ApplyWarnings
    after: ApplyWarnings
  }): void {
    const unseen = unseenWarnings(opts.before, opts.after)
    if (!hasWarnings(unseen)) return
    if (clusters.isLive && !clusters.getCluster(opts.clusterId)) return
    dialogs.notice({
      clusterId: opts.clusterId,
      title: opts.title,
      message: `Cluster ${clusterName(opts.clusterId)} sent these warnings.`,
      clusterWarnings: groupWarnings(unseen),
    })
  }

  return { noticeUnseen }
}
