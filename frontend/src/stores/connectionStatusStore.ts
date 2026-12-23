/**
 * connectionStatusStore.ts — Global "active view connection health" channel.
 *
 * Bridges a per-page connection-loss signal (heterogeneous across views — resource
 * tables, Cluster Dashboard, later logs/exec/detail) to the global StatusBar, which
 * recolors when the CURRENTLY-VISIBLE page's data stream is degraded. Same
 * write-on-view / read-in-global-chrome shape as focusedResourceStore.
 *
 * Owner-keyed: each publishing view sets/clears under its own stable `owner` id, so a
 * late clear() from a view that already handed off (KeepAlive deactivate ordering) can
 * only wipe ITS OWN entry, never the incoming view's. Keyed by clusterId too, so a
 * stale value never bleeds across a cluster switch (StatusBar guards on route cluster).
 * Only one content view is active at a time, so a single slot is sufficient.
 *
 * Not persisted — this is live, view-scoped UI state.
 */
import { defineStore } from 'pinia'
import { ref } from 'vue'

export interface ConnectionStatus {
  /** Stable id of the publishing view (e.g. 'resource-list', 'cluster-dashboard'). */
  owner: string
  /** Cluster the status belongs to — StatusBar shows it only for the active cluster. */
  clusterId: string
  /** Human-readable connection-loss message (e.g. "Connection lost — reconnecting…"). */
  message: string
}

export const useConnectionStatusStore = defineStore('connectionStatus', () => {
  const current = ref<ConnectionStatus | null>(null)

  /** Publish (or overwrite) the active view's connection-loss status. */
  function setStatus(owner: string, clusterId: string, message: string): void {
    current.value = { owner, clusterId, message }
  }

  /**
   * Clear the status IFF it is still owned by `owner`. The owner guard makes clear()
   * safe under KeepAlive deactivate/activate races: a departing view can't erase the
   * arriving view's freshly-published status.
   */
  function clearStatus(owner: string): void {
    if (current.value?.owner === owner) current.value = null
  }

  return { current, setStatus, clearStatus }
})
