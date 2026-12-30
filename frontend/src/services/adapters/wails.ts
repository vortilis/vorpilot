/**
 * wails.ts — WailsAdapter: Wails-specific implementation of ScoutClientAdapter.
 * Core watching infrastructure (connection, clusters, resources, discovery) lives here.
 * Resource watching uses per-subscription Wails channels: each watchResources() call
 * generates a unique subscriptionId (crypto.randomUUID()), registers EventsOn for
 * "scout:resources:{subscriptionId}", and passes the ID to the Go backend. This
 * eliminates the dispatch-collision bug (no shared channel, no dispatcher).
 * Stateless operations are delegated to separate modules:
 *   - wails-actions.ts: Node/CronJob/Workload/Bulk actions, manifests
 *   - wails-sessions.ts: Exec, Port Forward, Logs, Topology, Permissions
 *   - wails-files.ts: File browser (list/download/upload/delete/save/reveal)
 */

import { EventsOn, EventsOff } from '../../../wailsjs/runtime/runtime'

import {
  ListClusters,
  ProbeCluster,
  WatchClusters,
  StopWatchClusters,
  WatchResources,
  StopWatchResources,
  GetMemoryStats,
  ForceGC,
  GetInformerStats,
  ForceRevalidateClusters,
  Heartbeat,
  GetSubscriptionStats,
} from '../../../wailsjs/go/backend/ScoutBackend'
import { useSubscriptionLifecycle } from '@/composables/useSubscriptionLifecycle'
import { createDiscoveryWatcher } from './wails-discovery'
// ScoutClientAdapter interface from barrel
import type { ScoutClientAdapter } from './types'
// Core types
import type {
  ConnectionState,
  ClusterInfo,
  ClusterEvent,
  ClusterEventCallback,
  ResourceEvent,
  ResourceEventCallback,
  ApiDiscoveryEventCallback,
  ConnectionChangeCallback,
  WatchResourcesRequest,
  WatchApiDiscoveryRequest,
  BackendMemoryStats,
  InformerStats,
  SubscriptionStats,
} from './types-core'

// Delegated modules — stateless operations
import {
  executeNodeAction as _executeNodeAction,
  executeCronJobAction as _executeCronJobAction,
  executeJobAction as _executeJobAction,
  executeBulkAction as _executeBulkAction,
  executeWorkloadAction as _executeWorkloadAction,
  getManifest as _getManifest,
  applyManifest as _applyManifest,
  patchResource as _patchResource,
  addDebugContainer as _addDebugContainer,
  getResource as _getResource,
  getResourceSchema as _getResourceSchema,
  listResources as _listResources,
} from './wails-actions'
import {
  watchPodLogs as _watchPodLogs,
  watchControllerLogs as _watchControllerLogs,
  createExecSession as _createExecSession,
  sendExecInput as _sendExecInput,
  watchExecOutput as _watchExecOutput,
  closeExecSession as _closeExecSession,
  canPortForward as _canPortForward,
  getExposedPorts as _getExposedPorts,
  resolveServiceEndpoints as _resolveServiceEndpoints,
  checkLocalPortAvailable as _checkLocalPortAvailable,
  createLocalPortForward as _createLocalPortForward,
  createPortForward as _createPortForward,
  listActiveSessions as _listActiveSessions,
  listActiveSessionsWithHealth as _listActiveSessionsWithHealth,
  closePortForwardSession as _closePortForwardSession,
  listAllActiveSessions as _listAllActiveSessions,
  listPortForwardSessions as _listPortForwardSessions,
  listAllActiveSessionsWithHealth as _listAllActiveSessionsWithHealth,
  getTopology as _getTopology,
  getApiGroups as _getApiGroups,
  getAllPermissions as _getAllPermissions,
  getPermissionsSummary as _getPermissionsSummary,
  checkCreateAccess as _checkCreateAccess,
  setNamespaceScope as _setNamespaceScope,
  getNamespaceScope as _getNamespaceScope,
  watchNamespaceEvents as _watchNamespaceEvents,
  watchResourceEvents as _watchResourceEvents,
} from './wails-sessions'
import {
  listFiles as _listFiles,
  downloadFile as _downloadFile,
  uploadFile as _uploadFile,
  uploadFileByPath as _uploadFileByPath,
  selectFilesForUpload as _selectFilesForUpload,
  deleteFiles as _deleteFiles,
  getDownloadsPath as _getDownloadsPath,
  saveTextFile as _saveTextFile,
  revealInFinder as _revealInFinder,
} from './wails-files'
import * as stats from './wails-stats'
import * as helm from './wails-helm'
import type {
  HelmOperationKind, HelmOperationPlan, HelmOperationProgress, HelmOperationRequest, HelmOperationResult,
  HelmReleaseDetail, HelmReleaseFailure, HelmReleaseHistory, HelmReleaseList, HelmRevisionRef, HelmReleaseSummaries, HelmValuesPreview,
  HelmChartRef, HelmChartSourceVersions, HelmChartUpdates, HelmChartUpgradePreview, HelmSources, HelmChartProject,
  HelmChartSearch, HelmChartDetails, HelmInstallPreview, HelmChartOrigin,
} from './types-helm'
import { checkUpgradeReadiness as _checkUpgradeReadiness } from './wails-upgrade'
import type { UpgradeReport } from './types-upgrade'

// Types needed for delegation signatures
import type {
  CanPortForwardResult,
  ExposedPort,
  ResolvedServiceEndpoints,
  PortForwardCreateResult,
  LocalPortForwardResult,
  PortForwardSessionInfo,
  PortForwardSessionHealth,
  CloseSessionResult,
  FileContext,
  FileEntry,
  DownloadProgress,
  UploadProgress,
  DownloadResult,
  ApiGroupsResponse,
} from './types-core'
import type {
  NodeActionRequest,
  NodeActionCallback,
  CronJobActionRequest,
  CronJobActionCallback,
  JobActionRequest,
  JobActionCallback,
  GetManifestRequest,
  GetManifestResponse,
  ApplyManifestRequest,
  ApplyManifestResponse,
  PatchResourceRequest,
  PatchResourceResponse,
  AddDebugContainerRequest,
  AddDebugContainerResponse,
  GetResourceRequest,
  ResourceObject,
  ListResourcesRequest,
  ListResourcesResponse,
  ResourceSchemaRequest,
  ResourceSchemaResponse,
  WorkloadActionRequest,
  WorkloadActionCallback,
  BulkActionRequest,
  BulkActionCallback,
} from './types-actions'
import type {
  PodLogsRequest,
  ControllerLogsRequest,
  LogEntryCallback,
  LogStreamEndCallback,
  GetTopologyRequest,
  GetTopologyResponse,
  AllPermissionsResponse,
  PermissionsSummaryResponse,
  CreateAccessRequest,
  CreateAccessResponse,
  NamespaceScope,
  ExecSessionRequest,
  ExecSessionResponse,
  SendExecInputRequest,
  ExecOutputCallback,
  NamespaceEventsRequest,
  ResourceEventsRequest,
  EventEntryCallback,
  EventStreamEndCallback,
} from './types-sessions'
import type {
  ClusterUsageResponse, NodeGroupLabelsResponse, NodeGroupUsageRequest, NodeGroupUsageResponse, NodeStatsResponse,
  UsageHistoryRequest, UsageHistoryResponse,
} from './types-stats'
export class WailsAdapter implements ScoutClientAdapter {
  private connectionState: ConnectionState = { status: 'disconnected' }
  private connectionListeners = new Set<ConnectionChangeCallback>()
  private clusterCallbacks = new Set<ClusterEventCallback>()

  // Per-subscription cleanup functions — keyed by subscriptionId (UUID).
  // Each cleanup(): EventsOff + clearActivityTimer + StopWatchResources.
  private resourceSubCleanups = new Map<string, () => void>()

  // Event handler references for explicit cleanup (prevents closure leaks)
  private errorHandler: ((error: { source: string; message: string }) => void) | null = null
  private clusterHandler: ((event: ClusterEvent) => void) | null = null

  // Activity timers: detect silent death of backend subscriptions.
  // Resources: keyed by subscriptionId (UUID).
  private resourceActivityTimers = new Map<string, ReturnType<typeof setTimeout>>()

  // Store onStreamEnd callbacks per key so event handlers can reset timers.
  // Resources: keyed by subscriptionId (UUID).
  private resourceStreamEndCallbacks = new Map<string, (reason: 'error' | 'closed') => void>()

  // Discovery watcher: encapsulates all discovery-related state
  private discovery = createDiscoveryWatcher({
    resetActivityTimer: this.resetActivityTimer.bind(this),
    clearActivityTimer: this.clearActivityTimer.bind(this),
  })

  // Timeout after which silence is treated as a dead stream.
  // Must be longer than Scout heartbeat interval (60s) to avoid false positives.
  private static readonly ACTIVITY_TIMEOUT_MS = 70_000

  constructor() {
    // Subscribe to global Scout error events emitted by the Go backend.
    // Side-effect subscription lives in the constructor (mirrors GrpcWebAdapter's
    // interceptor setup) so that backend errors are never silently swallowed,
    // regardless of whether any caller ever invoked an explicit connect().
    this.errorHandler = (error: { source: string; message: string }) => {
      console.error(`Scout error [${error.source}]:`, error.message)
    }
    EventsOn('scout:error', this.errorHandler)

    // Drive the Wails heartbeat schedule. The
    // composable's bindHeartbeat is idempotent — a second WailsAdapter
    // construction (hot module replacement / tests / a hybrid environment)
    // logs a warning and skips re-binding rather than clobbering the timer.
    const lifecycle = useSubscriptionLifecycle()
    lifecycle.bindHeartbeat((clientSessionId, subscriptionIds) => {
      Heartbeat({ clientSessionId, subscriptionIds }).catch((err: Error) =>
        console.warn('[WailsAdapter] Heartbeat IPC failed:', err)
      )
    })
  }

  /**
   * Start (or restart) an activity timer for a stream key.
   * If the timer fires, the stream is assumed dead and onStreamEnd is called.
   */
  private resetActivityTimer(
    timers: Map<string, ReturnType<typeof setTimeout>>,
    key: string,
    onStreamEnd: ((reason: 'error' | 'closed') => void) | undefined
  ): void {
    const existing = timers.get(key)
    if (existing) clearTimeout(existing)
    if (!onStreamEnd) return

    const timer = setTimeout(() => {
      timers.delete(key)
      console.warn(`[WailsAdapter] No activity for ${WailsAdapter.ACTIVITY_TIMEOUT_MS}ms on key=${key}, triggering onStreamEnd('closed')`)
      onStreamEnd('closed')
    }, WailsAdapter.ACTIVITY_TIMEOUT_MS)
    timers.set(key, timer)
  }

  /** Clear activity timer for a key (called on unsubscribe or disconnect). */
  private clearActivityTimer(
    timers: Map<string, ReturnType<typeof setTimeout>>,
    key: string
  ): void {
    const existing = timers.get(key)
    if (existing) {
      clearTimeout(existing)
      timers.delete(key)
    }
  }

  /** Clear all activity timers in a map (called from disconnect). */
  private clearAllActivityTimers(timers: Map<string, ReturnType<typeof setTimeout>>): void {
    timers.forEach(t => clearTimeout(t))
    timers.clear()
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Connection Management
  // ─────────────────────────────────────────────────────────────────────────

  disconnect(): void {
    console.log('[WailsAdapter] disconnect() called - cleaning up all handlers')

    // Remove event listeners with explicit handler nullification
    if (this.errorHandler) {
      EventsOff('scout:error')
      this.errorHandler = null
      console.log('[WailsAdapter] Cleaned up errorHandler')
    }
    // Shared cluster handler retired — each watchClusters call
    // owns its own per-sub Wails channel and unsubscribe closure. The
    // clusterHandler field is kept as null for backward compatibility with
    // any external code reading it.

    // Per-subscription resource cleanup: EventsOff + StopWatchResources for each.
    // cleanup() deletes its own entry from resourceSubCleanups during forEach —
    // safe for JS Map (visits all entries existing at iteration start).
    this.resourceSubCleanups.forEach(cleanup => cleanup())
    this.resourceSubCleanups.clear() // defensive no-op

    // Clear all callbacks to prevent memory leaks
    this.clusterCallbacks.clear()
    this.connectionListeners.clear()

    // Defensive: clear activity timers and stored callbacks (already cleared per-key by cleanup)
    this.clearAllActivityTimers(this.resourceActivityTimers)
    this.resourceStreamEndCallbacks.clear()

    // Cleanup all discovery state (EventsOff, callbacks, timers, handler, flags)
    this.discovery.cleanup()

    this.setConnectionState({ status: 'disconnected' })
    console.log('[WailsAdapter] disconnect() complete')
  }

  getConnectionState(): ConnectionState {
    return this.connectionState
  }

  onConnectionChange(callback: ConnectionChangeCallback): () => void {
    this.connectionListeners.add(callback)
    return () => this.connectionListeners.delete(callback)
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Cluster Operations
  // ─────────────────────────────────────────────────────────────────────────

  async listClusters(): Promise<ClusterInfo[]> {
    // Pass-through on purpose, for this snapshot and the watch events alike: Go's
    // buildClusterInfo already normalizes every enum (id/provider/phase included).
    const clusters = await ListClusters()
    return clusters as ClusterInfo[]
  }

  watchClusters(
    callback: ClusterEventCallback,
    onStreamEnd?: (reason: 'error' | 'closed') => void
  ): () => void {
    // Per-call subId, per-sub Wails channel "scout:cluster:{subId}".
    // The old shared-channel scheme with a global dispatcher and a Set of
    // callbacks is retired — each caller now owns its own subscription so the
    // legacy `stopWatchClusters(): void` (which would be ambiguous with
    // multiple subs) has been removed from IScoutAdapter.
    const lifecycle = useSubscriptionLifecycle()
    const subId = lifecycle.register()
    const channelName = `scout:cluster:${subId}`

    // The WatchClusters binding promise can settle after this
    // subscription was torn down, and its `.catch` would then report a stream end
    // for a subscription the store has already replaced; the store's handler used
    // to drop the handle of the LIVE stream on such a notification. The window is
    // narrow here (unlike discovery): the Go method registers, opens the
    // stream, spawns its read goroutine and returns immediately, so the promise
    // settles in IPC microseconds rather than living as long as the stream. Narrow
    // is not zero, and gRPC-Web has had the equivalent guard all along
    // (`!signal.aborted`).
    let disposed = false

    const handler = (event: ClusterEvent) => callback(event)
    const errorHandler = (error: { source?: string; message?: string }) => {
      console.error('[WailsAdapter] watchClusters stream error:', error.message)
      // Deferred out of the Wails event dispatch on purpose, NOT
      // for ordering. onStreamEnd leads to the store calling this subscription's
      // unsubscribe, whose cancelError() runs listenerOff on the very channel
      // being dispatched — and Wails' notifyListeners (v2.11.0
      // internal/frontend/runtime/desktop/events.js) snapshots the listener array
      // before the loop and assigns the snapshot BACK afterwards, resurrecting
      // the listener that just cancelled itself. The entry then sits in the
      // runtime's module-global map for the life of the process (harmless in
      // itself — the channel name carries a per-call UUID and Go was already told
      // EX — but unbounded). One microtask puts the cancel after the write-back.
      //
      // The write-back itself is not covered by a unit test: the EventsOn mock in
      // wails-unsubscribe.test.ts is a plain filter and does not model it.
      //
      // The `disposed` check lives INSIDE the microtask, not around it: checked
      // there it also covers a teardown that lands in the deferral window, which
      // an outer check could not.
      queueMicrotask(() => {
        if (disposed) return
        onStreamEnd?.('error')
      })
    }

    // Track the callback in the legacy Set so disconnect() can still account
    // for it via size-based logging. The dispatcher is gone — handler routes
    // directly via the per-sub channel.
    this.clusterCallbacks.add(callback)

    const cancelEvent = EventsOn(channelName, handler)
    const cancelError = EventsOn(`${channelName}:error`, errorHandler)

    WatchClusters({
      subscriptionId: subId,
      clientSessionId: lifecycle.clientSessionId,
    }).catch((err) => {
      console.error('WatchClusters error:', err)
      if (disposed) return   // see the `disposed` declaration above
      onStreamEnd?.('error')
    })

    return () => {
      disposed = true
      cancelEvent()
      cancelError()
      this.clusterCallbacks.delete(callback)
      // Explicit Stop is race-free — see watchPodLogs comment.
      StopWatchClusters(subId).catch(() => {})
      lifecycle.unregister(subId)
    }
  }

  // ClusterService - Force Revalidate (Wails desktop only)
  async forceRevalidateClusters(clusterName: string): Promise<{ triggered: boolean; count: number }> {
    const result = await ForceRevalidateClusters(clusterName)
    return { triggered: result.triggered, count: result.count }
  }

  // User-initiated probe for an UNVERIFIED cluster.
  // The Go binding (desktop/backend/clusters.go:ProbeCluster) returns either
  // nil (success) or an error string carrying Scout's error_message
  // (auth denied, exec plugin missing, deadline exceeded, ...).
  async probeCluster(clusterId: string): Promise<void> {
    await ProbeCluster(clusterId)
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Resource Watching (per-subscription channels)
  // ─────────────────────────────────────────────────────────────────────────

  watchResources(
    request: WatchResourcesRequest,
    callback: ResourceEventCallback,
    onStreamEnd?: (reason: 'error' | 'closed') => void
  ): () => void {
    // Mint subId via useSubscriptionLifecycle so the
    // resources family also participates in App-Nap clock-skew detection +
    // backend reaper coverage. clientSessionId is sent on the wire (backend
    // now requires it).
    const lifecycle = useSubscriptionLifecycle()
    const subscriptionId = lifecycle.register()
    const channelName = `scout:resources:${subscriptionId}`
    console.log('[WailsAdapter] watchResources called:', { subscriptionId, request })

    // Set by cleanup(). Wails' notifyListeners snapshots the listener
    // array before a dispatch and writes it back afterwards (v2.11.0
    // internal/frontend/runtime/desktop/events.js), so an EventsOff that runs
    // inside a dispatch of this channel (a consumer unsubscribing from its own
    // event callback) is undone and the listener lives as long as the process.
    // cleanup() therefore defers EventsOff by one microtask, and the handler
    // drops whatever arrives in between. Same write-back as watchClusters.
    let disposed = false

    const handler = (events: ResourceEvent[]) => {
      if (disposed) return
      if (this.resourceStreamEndCallbacks.has(subscriptionId)) {
        this.resetActivityTimer(this.resourceActivityTimers, subscriptionId,
          this.resourceStreamEndCallbacks.get(subscriptionId)!)
      }
      for (const event of events) {
        if (disposed) return // a callback may unsubscribe mid-batch
        callback(event)
      }
    }
    EventsOn(channelName, handler)

    // cleanup() includes StopWatchResources — ensures Go goroutines are stopped
    // both on unsubscribe AND on disconnect() (which iterates resourceSubCleanups).
    const stopReq = {
      clusterId: request.clusterId,
      namespace: request.namespace ?? '',
      resourceType: request.resourceType,
      labelSelector: request.labelSelector ?? '',
      fieldSelector: request.fieldSelector ?? '',
      includeTableCells: request.includeTableCells ?? false,
      includeObject: request.includeObject ?? true,
      bulkSyncIntervalMin: request.bulkSyncIntervalMin ?? 0,
      subscriptionId,
      clientSessionId: lifecycle.clientSessionId,
    }

    const cleanup = () => {
      if (disposed) return
      disposed = true
      queueMicrotask(() => EventsOff(channelName))
      this.clearActivityTimer(this.resourceActivityTimers, subscriptionId)
      this.resourceStreamEndCallbacks.delete(subscriptionId)
      this.resourceSubCleanups.delete(subscriptionId)
      StopWatchResources(stopReq).catch(() => {})
      lifecycle.unregister(subscriptionId)
    }
    this.resourceSubCleanups.set(subscriptionId, cleanup)

    WatchResources({
      ...request,
      labelSelector: request.labelSelector ?? '',
      fieldSelector: request.fieldSelector ?? '',
      includeTableCells: request.includeTableCells ?? false,
      includeObject: request.includeObject ?? true,
      bulkSyncIntervalMin: request.bulkSyncIntervalMin ?? 0,
      subscriptionId,
      clientSessionId: lifecycle.clientSessionId,
    }).then(() => {
      // Unsubscribed before Go answered: arming the activity timer now would
      // later report a stream end for a subscription nobody holds
      if (disposed) return
      if (onStreamEnd) {
        // An activity timeout declares the stream dead: clean it up before the
        // consumer hears of it. Consumers drop the handle and resubscribe, so
        // nobody would call this cleanup — its listener, Go watcher and
        // heartbeat registration (which keeps the reaper away) stayed.
        const endOnTimeout = (reason: 'error' | 'closed') => {
          cleanup()
          onStreamEnd(reason)
        }
        this.resourceStreamEndCallbacks.set(subscriptionId, endOnTimeout)
        this.resetActivityTimer(this.resourceActivityTimers, subscriptionId, endOnTimeout)
      }
    }).catch((err) => {
      console.error('[WailsAdapter] WatchResources error:', err)
      if (disposed) return
      cleanup()
      onStreamEnd?.('error')
    })

    return () => {
      cleanup()
    }
  }

  stopWatchResources(_request: WatchResourcesRequest): void {
    // No-op: cleanup handled by unsubscribe function from watchResources().
    // Matches GrpcWebAdapter.stopWatchResources (its abort controller does it).
  }

  // ─────────────────────────────────────────────────────────────────────────
  // API Discovery Watching (delegated to wails-discovery.ts)
  // ─────────────────────────────────────────────────────────────────────────

  watchKubernetesApiDiscovery(
    request: WatchApiDiscoveryRequest,
    callback: ApiDiscoveryEventCallback,
    onStreamEnd?: (reason: 'error' | 'closed') => void
  ): () => void {
    return this.discovery.watchKubernetesApiDiscovery(request, callback, onStreamEnd)
  }

  // stopWatchKubernetesApiDiscovery(req): void is not part of
  // IScoutAdapter. Per-call unsubscribe closure (returned from
  // watchKubernetesApiDiscovery) now owns its subId and calls
  // StopWatchApiDiscovery(subId) on demand — no global "stop everything by
  // clusterId" hook is needed (and would be ambiguous with multiple subs).

  // ─────────────────────────────────────────────────────────────────────────
  // Debug / Diagnostics
  // ─────────────────────────────────────────────────────────────────────────

  async getMemoryStats(): Promise<BackendMemoryStats> {
    const stats = await GetMemoryStats()
    return stats as BackendMemoryStats
  }

  async forceGC(): Promise<BackendMemoryStats> {
    console.log('[WailsAdapter] Requesting ForceGC from backend')
    const stats = await ForceGC()
    return stats as BackendMemoryStats
  }

  async getInformerStats(): Promise<InformerStats> {
    const result = await GetInformerStats()
    return result as InformerStats
  }

  /** Unified subscription registry snapshot.
   * Returns per-family counts + reaper / supersession / heartbeat counters.
   * gRPC-Web adapter does not expose this binding (HTTP/2 keepalive owns
   * Layer 3 there). */
  async getSubscriptionStats(): Promise<SubscriptionStats> {
    const result = await GetSubscriptionStats()
    return result as SubscriptionStats
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Delegated: Actions (wails-actions.ts)
  // ─────────────────────────────────────────────────────────────────────────

  executeNodeAction(
    request: NodeActionRequest, onUpdate: NodeActionCallback,
    signal?: AbortSignal, onComplete?: () => void, onError?: (error: Error) => void
  ): void {
    _executeNodeAction(request, onUpdate, signal, onComplete, onError)
  }

  executeCronJobAction(
    request: CronJobActionRequest, onUpdate: CronJobActionCallback,
    signal?: AbortSignal, onComplete?: () => void, onError?: (error: Error) => void
  ): void {
    _executeCronJobAction(request, onUpdate, signal, onComplete, onError)
  }

  executeJobAction(
    request: JobActionRequest, onUpdate: JobActionCallback,
    signal?: AbortSignal, onComplete?: () => void, onError?: (error: Error) => void
  ): void {
    _executeJobAction(request, onUpdate, signal, onComplete, onError)
  }

  executeBulkAction(request: BulkActionRequest, callback: BulkActionCallback): () => void {
    return _executeBulkAction(request, callback)
  }

  executeWorkloadAction(
    request: WorkloadActionRequest, onUpdate: WorkloadActionCallback,
    signal?: AbortSignal, onComplete?: () => void, onError?: (error: Error) => void
  ): void {
    _executeWorkloadAction(request, onUpdate, signal, onComplete, onError)
  }

  async getManifest(request: GetManifestRequest): Promise<GetManifestResponse> {
    return _getManifest(request)
  }

  async applyManifest(request: ApplyManifestRequest): Promise<ApplyManifestResponse> {
    return _applyManifest(request) // request.mode rides through unchanged
  }

  async patchResource(request: PatchResourceRequest): Promise<PatchResourceResponse> {
    return _patchResource(request)
  }

  async addDebugContainer(request: AddDebugContainerRequest): Promise<AddDebugContainerResponse> {
    return _addDebugContainer(request)
  }

  async getResource(request: GetResourceRequest): Promise<ResourceObject> {
    return _getResource(request)
  }

  async listResources(request: ListResourcesRequest): Promise<ListResourcesResponse> {
    return _listResources(request)
  }

  // The signal is ignored: a Wails call cannot be aborted (the backend bounds it).
  async getResourceSchema(request: ResourceSchemaRequest, _signal?: AbortSignal): Promise<ResourceSchemaResponse> {
    return _getResourceSchema(request)
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Delegated: Sessions & Streaming (wails-sessions.ts)
  // ─────────────────────────────────────────────────────────────────────────

  watchPodLogs(request: PodLogsRequest, callback: LogEntryCallback, onStreamEnd?: LogStreamEndCallback): () => void {
    return _watchPodLogs(request, callback, onStreamEnd)
  }

  watchControllerLogs(request: ControllerLogsRequest, callback: LogEntryCallback, onStreamEnd?: LogStreamEndCallback): () => void {
    return _watchControllerLogs(request, callback, onStreamEnd)
  }

  watchNamespaceEvents(request: NamespaceEventsRequest, callback: EventEntryCallback, onStreamEnd?: EventStreamEndCallback): () => void {
    return _watchNamespaceEvents(request, callback, onStreamEnd)
  }

  watchResourceEvents(request: ResourceEventsRequest, callback: EventEntryCallback, onStreamEnd?: EventStreamEndCallback): () => void {
    return _watchResourceEvents(request, callback, onStreamEnd)
  }

  async getNodeStats(clusterId: string, nodeName: string): Promise<NodeStatsResponse> {
    return stats.getNodeStats(clusterId, nodeName)
  }

  async getClusterUsage(clusterId: string): Promise<ClusterUsageResponse> {
    return stats.getClusterUsage(clusterId)
  }

  async listHelmReleases(clusterId: string, namespace = '', labelsOnly = false): Promise<HelmReleaseList> {
    return helm.listHelmReleases(clusterId, namespace, labelsOnly)
  }

  async getHelmReleaseSummaries(clusterId: string, releases: HelmRevisionRef[]): Promise<HelmReleaseSummaries> {
    return helm.getHelmReleaseSummaries(clusterId, releases)
  }

  async getHelmReleaseHistory(clusterId: string, namespace: string, name: string): Promise<HelmReleaseHistory> {
    return helm.getHelmReleaseHistory(clusterId, namespace, name)
  }

  async getHelmRelease(clusterId: string, namespace: string, name: string, revision = 0): Promise<HelmReleaseDetail> {
    return helm.getHelmRelease(clusterId, namespace, name, revision)
  }

  async getHelmReleaseFailure(clusterId: string, namespace: string, name: string, revision = 0): Promise<HelmReleaseFailure> {
    return helm.getHelmReleaseFailure(clusterId, namespace, name, revision)
  }

  async planHelmOperation(clusterId: string, namespace: string, name: string, kind: HelmOperationKind, revision = 0): Promise<HelmOperationPlan> {
    return helm.planHelmOperation(clusterId, namespace, name, kind, revision)
  }

  // Wails cannot drop a running binding call; its events end with the operation.
  async runHelmOperation(req: HelmOperationRequest, onProgress?: HelmOperationProgress): Promise<HelmOperationResult> {
    return helm.runHelmOperation(req, onProgress)
  }

  async previewHelmValues(clusterId: string, namespace: string, name: string, valuesYaml: string, fullRender = false): Promise<HelmValuesPreview> {
    return helm.previewHelmValues(clusterId, namespace, name, valuesYaml, fullRender)
  }

  async previewHelmChartUpgrade(
    clusterId: string, namespace: string, name: string, source: string, chartVersion: string, valuesYaml: string,
  ): Promise<HelmChartUpgradePreview> {
    return helm.previewHelmChartUpgrade(clusterId, namespace, name, source, chartVersion, valuesYaml)
  }

  async listHelmSources(): Promise<HelmSources> {
    return helm.listHelmSources()
  }

  async getHelmChartUpdates(charts: HelmChartRef[]): Promise<HelmChartUpdates> {
    return helm.getHelmChartUpdates(charts)
  }

  async getHelmChartVersions(chart: string, currentVersion: string, project?: HelmChartProject): Promise<HelmChartSourceVersions[]> {
    return helm.getHelmChartVersions(chart, currentVersion, project)
  }

  async searchHelmCharts(query: string): Promise<HelmChartSearch> {
    return helm.searchHelmCharts(query)
  }

  async getHelmChart(origin: HelmChartOrigin, chart: string, version: string): Promise<HelmChartDetails> {
    return helm.getHelmChart(origin, chart, version)
  }

  async previewHelmInstall(
    clusterId: string, namespace: string, name: string, origin: HelmChartOrigin, chart: string, chartVersion: string,
    valuesYaml: string, createNamespace: boolean,
  ): Promise<HelmInstallPreview> {
    return helm.previewHelmInstall(clusterId, namespace, name, origin, chart, chartVersion, valuesYaml, createNamespace)
  }

  // A Wails call cannot be cancelled: the check ends within its own budget.
  async checkUpgradeReadiness(clusterId: string): Promise<UpgradeReport> {
    return _checkUpgradeReadiness(clusterId)
  }

  async getUsageHistory(req: UsageHistoryRequest): Promise<UsageHistoryResponse> {
    return stats.getUsageHistory(req)
  }

  async listNodeGroupLabels(clusterId: string): Promise<NodeGroupLabelsResponse> {
    return stats.listNodeGroupLabels(clusterId)
  }

  async getNodeGroupUsage(req: NodeGroupUsageRequest): Promise<NodeGroupUsageResponse> {
    return stats.getNodeGroupUsage(req)
  }

  async getTopology(request: GetTopologyRequest, signal?: AbortSignal): Promise<GetTopologyResponse> {
    return _getTopology(request, signal)
  }

  async getApiGroups(clusterId: string): Promise<ApiGroupsResponse> {
    return _getApiGroups(clusterId)
  }

  async getAllPermissions(clusterId: string, namespaces?: string[]): Promise<AllPermissionsResponse> {
    return _getAllPermissions(clusterId, namespaces)
  }

  async getPermissionsSummary(clusterId: string): Promise<PermissionsSummaryResponse> {
    return _getPermissionsSummary(clusterId)
  }

  async checkCreateAccess(request: CreateAccessRequest): Promise<CreateAccessResponse> {
    return _checkCreateAccess(request)
  }

  async setNamespaceScope(clusterId: string, namespaces: string[]): Promise<NamespaceScope> {
    return _setNamespaceScope(clusterId, namespaces)
  }

  async getNamespaceScope(clusterId: string, refresh: boolean): Promise<NamespaceScope> {
    return _getNamespaceScope(clusterId, refresh)
  }

  async createExecSession(request: ExecSessionRequest): Promise<ExecSessionResponse> {
    return _createExecSession(request)
  }

  async sendExecInput(request: SendExecInputRequest): Promise<{ success: boolean; error?: string }> {
    return _sendExecInput(request)
  }

  watchExecOutput(sessionId: string, callback: ExecOutputCallback): () => void {
    return _watchExecOutput(sessionId, callback)
  }

  async closeExecSession(sessionId: string): Promise<{ success: boolean; message?: string }> {
    return _closeExecSession(sessionId)
  }

  async canPortForward(
    clusterId: string, namespace: string, targetType: string, targetName: string
  ): Promise<CanPortForwardResult> {
    return _canPortForward(clusterId, namespace, targetType, targetName)
  }

  async getExposedPorts(
    clusterId: string, namespace: string, targetType: string, targetName: string
  ): Promise<ExposedPort[]> {
    return _getExposedPorts(clusterId, namespace, targetType, targetName)
  }

  async resolveServiceEndpoints(
    clusterId: string, namespace: string, serviceName: string
  ): Promise<ResolvedServiceEndpoints> {
    return _resolveServiceEndpoints(clusterId, namespace, serviceName)
  }

  async checkLocalPortAvailable(port: number): Promise<boolean> {
    return _checkLocalPortAvailable(port)
  }

  async createLocalPortForward(
    clusterId: string, namespace: string, targetType: string, targetName: string,
    targetPort: number, localPort: number
  ): Promise<LocalPortForwardResult> {
    return _createLocalPortForward(clusterId, namespace, targetType, targetName, targetPort, localPort)
  }

  async createPortForward(
    clusterId: string, namespace: string, targetType: string, targetName: string,
    targetPort: number, localPort: number
  ): Promise<PortForwardCreateResult> {
    return _createPortForward(clusterId, namespace, targetType, targetName, targetPort, localPort)
  }

  async listActiveSessions(clusterId: string): Promise<PortForwardSessionInfo[]> {
    return _listActiveSessions(clusterId)
  }

  async listActiveSessionsWithHealth(clusterId: string): Promise<PortForwardSessionHealth[]> {
    return _listActiveSessionsWithHealth(clusterId)
  }

  async closePortForwardSession(sessionId: string): Promise<CloseSessionResult> {
    return _closePortForwardSession(sessionId)
  }

  async listAllActiveSessions(): Promise<PortForwardSessionInfo[]> {
    return _listAllActiveSessions()
  }

  async listPortForwardSessions(clusterId = '', namespace = ''): Promise<PortForwardSessionInfo[]> {
    return _listPortForwardSessions(clusterId, namespace)
  }

  async listAllActiveSessionsWithHealth(): Promise<PortForwardSessionHealth[]> {
    return _listAllActiveSessionsWithHealth()
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Delegated: File Operations (wails-files.ts)
  // ─────────────────────────────────────────────────────────────────────────

  async listFiles(ctx: FileContext, path: string): Promise<FileEntry[]> {
    return _listFiles(ctx, path)
  }

  async downloadFile(
    ctx: FileContext,
    sourcePath: string,
    onProgress: (p: DownloadProgress) => void,
    _expectedSize?: number,
    signal?: AbortSignal,
  ): Promise<DownloadResult> {
    return _downloadFile(ctx, sourcePath, onProgress, signal)
  }

  async uploadFile(
    ctx: FileContext,
    destinationPath: string,
    file: File,
    onProgress: (p: UploadProgress) => void,
    signal?: AbortSignal,
  ): Promise<void> {
    return _uploadFile(ctx, destinationPath, file, onProgress, signal)
  }

  async deleteFiles(ctx: FileContext, paths: string[]): Promise<void> {
    return _deleteFiles(ctx, paths)
  }

  async getDownloadsPath(): Promise<string> {
    return _getDownloadsPath()
  }

  async saveTextFile(fileName: string, text: string): Promise<{ path: string; error: string }> {
    return _saveTextFile(fileName, text)
  }

  async revealInFinder(path: string): Promise<void> {
    return _revealInFinder(path)
  }

  async uploadFileByPath(
    localPath: string,
    ctx: FileContext,
    destinationPath: string,
    onProgress: (p: UploadProgress) => void,
    signal?: AbortSignal,
  ): Promise<void> {
    return _uploadFileByPath(localPath, ctx, destinationPath, onProgress, signal)
  }

  async selectFilesForUpload(): Promise<string[]> {
    return _selectFilesForUpload()
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Private: State management
  // ─────────────────────────────────────────────────────────────────────────

  private setConnectionState(state: ConnectionState): void {
    this.connectionState = state
    this.connectionListeners.forEach((cb) => cb(state))
  }
}
