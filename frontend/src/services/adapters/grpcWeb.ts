/**
 * grpcWeb.ts — GrpcWebAdapter: gRPC-Web implementation of ScoutClientAdapter.
 * Core watching infrastructure (connection, clusters, resources, metrics, discovery)
 * lives here. Domain operations are delegated to separate modules:
 *   - grpcWeb-mappers-*.ts: Proto-to-frontend type transformations (core, actions, sessions)
 *   - grpcWeb-actions.ts: Resource API, Manifest, Bulk/Node/CronJob/Workload actions
 *   - grpcWeb-sessions.ts: Logs, Events, Exec, Topology, Permissions
 *   - grpcWeb-files.ts: File browser (list/download/upload/delete)
 *
 * An installed extension adds its own members over this adapter's transport
 * (adapter parts) and its interceptors after the core's auth one
 * (extensions/types.ts).
 *
 * Architecture:
 *   Browser (gRPC-Web) → Envoy (:8080) → Scout (:50051)
 */

import { createClient, type Client, type Interceptor, type Transport } from '@connectrpc/connect'
import { createGrpcWebTransport } from '@connectrpc/connect-web'

// Proto services — only core services used directly in this file
import { ClusterService } from '@/gen/scout/v1/cluster_pb.js'
import { WatchService } from '@/gen/scout/v1/watch_pb.js'
import { ObservabilityService } from '@/gen/scout/v1/observability_pb.js'
import { DiscoveryService } from '@/gen/scout/v1/discovery_pb.js'
import { ApiService } from '@/gen/scout/v1/api_pb.js'
import { ActionService } from '@/gen/scout/v1/action_pb.js'
import { SessionService } from '@/gen/scout/v1/session_pb.js'
import { SystemService } from '@/gen/scout/v1/system_pb.js'
import { AuthService } from '@/gen/scout/v1/auth_pb.js'
import { StatsService } from '@/gen/scout/v1/stats_pb.js'
import { HelmService } from '@/gen/scout/v1/helm_pb.js'
import { UpgradeService } from '@/gen/scout/v1/upgrade_pb.js'

// Core mappers for methods that live in this file
import {
  mapClusterInfo,
  mapClusterUpdate,
  mapResourceEvents,
  mapApiDiscoverySnapshot,
} from './grpcWeb-mappers-core'

// Delegated modules — functions receive client/activeStreams as params
import {
  getResource as _getResource,
  getResourceSchema as _getResourceSchema,
  listResources as _listResources,
  getManifest as _getManifest,
  applyManifest as _applyManifest,
  patchResource as _patchResource,
  addDebugContainer as _addDebugContainer,
  executeBulkAction as _executeBulkAction,
  executeNodeAction as _executeNodeAction,
  executeCronJobAction as _executeCronJobAction,
  executeJobAction as _executeJobAction,
  executeWorkloadAction as _executeWorkloadAction,
} from './grpcWeb-actions'
import {
  watchPodLogs as _watchPodLogs,
  watchControllerLogs as _watchControllerLogs,
  watchResourceEvents as _watchResourceEvents,
  watchControllerEvents as _watchControllerEvents,
  watchNamespaceEvents as _watchNamespaceEvents,
  createExecSession as _createExecSession,
  sendExecInput as _sendExecInput,
  watchExecOutput as _watchExecOutput,
  closeExecSession as _closeExecSession,
  getTopology as _getTopology,
  getApiGroups as _getApiGroups,
  getAllPermissions as _getAllPermissions,
  getPermissionsSummary as _getPermissionsSummary,
  checkCreateAccess as _checkCreateAccess,
  setNamespaceScope as _setNamespaceScope,
  getNamespaceScope as _getNamespaceScope,
} from './grpcWeb-sessions'
import {
  listFiles as _listFiles,
  downloadFile as _downloadFile,
  uploadFile as _uploadFile,
  deleteFiles as _deleteFiles,
} from './grpcWeb-files'
import * as stats from './grpcWeb-stats'
import * as helm from './grpcWeb-helm'
import type {
  HelmOperationKind, HelmOperationPlan, HelmOperationProgress, HelmOperationRequest, HelmOperationResult,
  HelmReleaseDetail, HelmReleaseFailure, HelmReleaseHistory, HelmReleaseList, HelmRevisionRef, HelmReleaseSummaries, HelmValuesPreview,
  HelmChartRef, HelmChartSourceVersions, HelmChartUpdates, HelmChartUpgradePreview, HelmSources, HelmChartProject,
  HelmChartSearch, HelmChartDetails, HelmInstallPreview, HelmChartOrigin,
} from './types-helm'
import { checkUpgradeReadiness as _checkUpgradeReadiness } from './grpcWeb-upgrade'
import type { UpgradeReport } from './types-upgrade'
import {
  canPortForward as _canPortForward,
  getExposedPorts as _getExposedPorts,
  resolveServiceEndpoints as _resolveServiceEndpoints,
  listPortForwardSessions as _listPortForwardSessions,
  closePortForwardSession as _closePortForwardSession,
} from './grpcWeb-portforward'
import { createAuthFailureInterceptor } from './grpcWeb-interceptors'
import type {
  ClusterUsageResponse, NodeGroupLabelsResponse, NodeGroupUsageRequest, NodeGroupUsageResponse, NodeStatsResponse,
  UsageHistoryRequest, UsageHistoryResponse,
} from './types-stats'

// ScoutClientAdapter interface from barrel
import type { ScoutClientAdapter } from './types'
// Core types
import type {
  ConnectionState,
  ClusterInfo,
  ClusterEventCallback,
  ResourceEventCallback,
  ApiDiscoveryEventCallback,
  ConnectionChangeCallback,
  WatchResourcesRequest,
  WatchApiDiscoveryRequest,
  FileContext,
  FileEntry,
  DownloadProgress,
  UploadProgress,
  DownloadResult,
  SystemVersion,
  CanPortForwardResult,
  ExposedPort,
  ResolvedServiceEndpoints,
  PortForwardSessionInfo,
  CloseSessionResult,
  ApiGroupsResponse,
} from './types-core'
// Action types
import type {
  GetResourceRequest,
  ResourceObject,
  ListResourcesRequest,
  ListResourcesResponse,
  ResourceSchemaRequest,
  ResourceSchemaResponse,
  GetManifestRequest,
  GetManifestResponse,
  ApplyManifestRequest,
  ApplyManifestResponse,
  PatchResourceRequest,
  PatchResourceResponse,
  AddDebugContainerRequest,
  AddDebugContainerResponse,
  BulkActionRequest,
  BulkActionCallback,
  NodeActionRequest,
  NodeActionCallback,
  CronJobActionRequest,
  CronJobActionCallback,
  JobActionRequest,
  JobActionCallback,
  WorkloadActionRequest,
  WorkloadActionCallback,
} from './types-actions'
// Session types
import type {
  PodLogsRequest,
  ControllerLogsRequest,
  LogEntryCallback,
  LogStreamEndCallback,
  ResourceEventsRequest,
  ControllerEventsRequest,
  NamespaceEventsRequest,
  EventEntryCallback,
  EventStreamEndCallback,
  ExecSessionRequest,
  ExecSessionResponse,
  SendExecInputRequest,
  ExecOutputCallback,
  GetTopologyRequest,
  GetTopologyResponse,
  AllPermissionsResponse,
  PermissionsSummaryResponse,
  CreateAccessRequest,
  CreateAccessResponse,
  NamespaceScope,
} from './types-sessions'

/** What an installed extension adds to the adapter (extensions/types.ts). */
export interface GrpcWebExtensionOptions {
  /** Placed after the auth-failure interceptor, in order. */
  interceptors?: Interceptor[]
  /** Members built over the adapter's transport and origin, assigned onto the adapter. */
  parts?: (transport: Transport, baseUrl: string) => Partial<ScoutClientAdapter>
}

/**
 * GrpcWebAdapter - gRPC-Web implementation of ScoutClientAdapter
 *
 * Uses Connect-ES v2 for browser-based gRPC-Web communication.
 * Requires Envoy proxy configured to translate gRPC-Web to gRPC.
 */
export class GrpcWebAdapter implements ScoutClientAdapter {
  private transport: Transport
  private connectionState: ConnectionState = { status: 'disconnected' }
  private connectionListeners = new Set<ConnectionChangeCallback>()
  private activeStreams = new Set<AbortController>()

  // Service clients (created lazily on first use)
  private clusterClient: Client<typeof ClusterService> | null = null
  private watchClient: Client<typeof WatchService> | null = null
  private observabilityClient: Client<typeof ObservabilityService> | null = null
  private discoveryClient: Client<typeof DiscoveryService> | null = null
  private apiClient: Client<typeof ApiService> | null = null
  private actionClient: Client<typeof ActionService> | null = null
  private sessionClient: Client<typeof SessionService> | null = null
  private systemClient: Client<typeof SystemService> | null = null
  private authClient: Client<typeof AuthService> | null = null
  private statsClient: Client<typeof StatsService> | null = null
  private helmClient: Client<typeof HelmService> | null = null
  private upgradeClient: Client<typeof UpgradeService> | null = null

  constructor(baseUrl: string, extension: GrpcWebExtensionOptions = {}) {
    // Build interceptor chain:
    // 1. Auth failure (catches 401/Unauthenticated, triggers OIDC sign-out)
    // 2. The extension's, in its order (e.g. its guards and its routing)
    const interceptors: Interceptor[] = [
      createAuthFailureInterceptor(() => this.disconnect()),
      ...(extension.interceptors ?? []),
    ]

    // Create gRPC-Web transport with binary format (application/grpc-web+proto)
    this.transport = createGrpcWebTransport({
      baseUrl,
      useBinaryFormat: true,
      interceptors,
    })

    // The extension's members, over the same transport and interceptors. A
    // part adds members; replacing one of the core's would change the core
    // behind its back, so it is refused.
    if (extension.parts) {
      const parts = extension.parts(this.transport, baseUrl)
      for (const key of Object.keys(parts)) {
        if (key in this) throw new Error(`adapter part "${key}" would replace a member of the core adapter`)
      }
      Object.assign(this, parts)
    }
  }

  // ============================================================
  // Connection Management
  // ============================================================

  disconnect(): void {
    // Abort all active streams
    this.activeStreams.forEach((controller) => controller.abort())
    this.activeStreams.clear()

    // Clear clients
    this.clusterClient = null
    this.watchClient = null
    this.observabilityClient = null
    this.discoveryClient = null
    this.apiClient = null
    this.actionClient = null
    this.sessionClient = null
    this.systemClient = null
    this.authClient = null
    this.statsClient = null
    this.helmClient = null
    this.upgradeClient = null

    // Clear connection listeners to prevent orphaned callbacks
    this.connectionListeners.clear()

    this.setConnectionState({ status: 'disconnected' })
  }

  getConnectionState(): ConnectionState {
    return this.connectionState
  }

  onConnectionChange(callback: ConnectionChangeCallback): () => void {
    this.connectionListeners.add(callback)
    return () => this.connectionListeners.delete(callback)
  }

  private setConnectionState(state: ConnectionState): void {
    this.connectionState = state
    this.connectionListeners.forEach((cb) => cb(state))
  }

  // ============================================================
  // Cluster Methods
  // ============================================================

  async listClusters(): Promise<ClusterInfo[]> {
    const client = this.getClusterClient()
    const response = await client.listClusters({})

    return response.clusters.map((c) => mapClusterInfo(c))
  }

  // User-initiated probe of a CLUSTER_STATUS_UNVERIFIED cluster.
  // Scout enforces a 5s server-side deadline. On exec-plugin failure Scout
  // returns CLUSTER_STATUS_UNHEALTHY + error_message inside the response;
  // we surface that as a rejection so the store-action can store it in
  // probeErrors (mirroring the Wails-side contract — see wails.ts).
  // On success the post-probe HEALTHY status arrives via WatchClusters.
  async probeCluster(clusterId: string): Promise<void> {
    const client = this.getClusterClient()
    const response = await client.probeCluster({ clusterName: clusterId })
    if (response.errorMessage) {
      throw new Error(response.errorMessage)
    }
  }

  watchClusters(
    callback: ClusterEventCallback,
    onStreamEnd?: (reason: 'error' | 'closed') => void
  ): () => void {
    const abortController = new AbortController()
    this.activeStreams.add(abortController)

    const client = this.getClusterClient()

    // Start streaming in background
    ;(async () => {
      try {
        for await (const update of client.watchClusters(
          {},
          { signal: abortController.signal }
        )) {
          // null = an update the store must not see (unknown Action,
          // or a cluster Action without its cluster). Dropped silently — this
          // stream is chatty, and a log line per dropped message is the
          // per-event noise the Wails path no longer has.
          const event = mapClusterUpdate(update)
          if (event) callback(event)
        }
        // Stream closed normally (server-side close)
        if (!abortController.signal.aborted) {
          onStreamEnd?.('closed')
        }
      } catch (error) {
        if (!abortController.signal.aborted) {
          console.error('[GrpcWebAdapter] watchClusters error:', error)
          this.handleStreamError(error)
          onStreamEnd?.('error')
        }
      } finally {
        this.activeStreams.delete(abortController)
      }
    })()

    return () => {
      abortController.abort()
      this.activeStreams.delete(abortController)
    }
  }

  // stopWatchClusters() is not part of IScoutAdapter. The per-call
  // unsubscribe closure returned by watchClusters() owns its AbortController.

  // ============================================================
  // Resource Watch
  // ============================================================

  watchResources(
    request: WatchResourcesRequest,
    callback: ResourceEventCallback,
    onStreamEnd?: (reason: 'error' | 'closed') => void
  ): () => void {
    const abortController = new AbortController()
    this.activeStreams.add(abortController)

    const client = this.getWatchClient()

    ;(async () => {
      try {
        for await (const event of client.watchResources(
          {
            clusterId: request.clusterId,
            namespace: request.namespace,
            resourceType: request.resourceType,
            labelSelector: request.labelSelector ?? '',
            fieldSelector: request.fieldSelector ?? '',
            includeTableCells: request.includeTableCells ?? false,
            includeObject: request.includeObject ?? true,
            includeBulkSync: true,
            bulkSyncIntervalMin: request.bulkSyncIntervalMin ?? 0,
          },
          { signal: abortController.signal }
        )) {
          // Unpack batch into N events at adapter boundary
          for (const mapped of mapResourceEvents(request.clusterId, request.resourceType, event)) {
            callback(mapped)
          }
        }
        // Stream closed normally (server-side close)
        if (!abortController.signal.aborted) {
          onStreamEnd?.('closed')
        }
      } catch (error) {
        // Notify callback about stream error so frontend can handle reconnection
        if (!abortController.signal.aborted) {
          console.error('[GrpcWebAdapter] watchResources error:', error)
          callback({
            clusterId: request.clusterId,
            resourceType: request.resourceType,
            eventType: 'ERROR',
            errorInfo: {
              code: 'STREAM_ERROR',
              message: `gRPC-Web stream closed: ${error instanceof Error ? error.message : String(error)}`,
              isRetryable: true,
            },
          })
          onStreamEnd?.('error')
        }
      } finally {
        this.activeStreams.delete(abortController)
      }
    })()

    return () => {
      abortController.abort()
      this.activeStreams.delete(abortController)
    }
  }

  stopWatchResources(_request: WatchResourcesRequest): void {
    // Handled by abort controller
  }

  // ============================================================
  // API Discovery
  // ============================================================

  watchKubernetesApiDiscovery(
    request: WatchApiDiscoveryRequest,
    callback: ApiDiscoveryEventCallback,
    onStreamEnd?: (reason: 'error' | 'closed') => void
  ): () => void {
    const abortController = new AbortController()
    this.activeStreams.add(abortController)

    const client = this.getDiscoveryClient()

    ;(async () => {
      try {
        for await (const snapshot of client.watchKubernetesApiDiscovery(
          { clusterId: request.clusterId },
          { signal: abortController.signal }
        )) {
          callback(mapApiDiscoverySnapshot(snapshot))
        }
        // Stream closed normally (server-side close)
        if (!abortController.signal.aborted) {
          onStreamEnd?.('closed')
        }
      } catch (error) {
        if (!abortController.signal.aborted) {
          console.error('[GrpcWebAdapter] watchApiDiscovery error:', error)
          onStreamEnd?.('error')
        }
      } finally {
        this.activeStreams.delete(abortController)
      }
    })()

    return () => {
      abortController.abort()
      this.activeStreams.delete(abortController)
    }
  }

  // stopWatchKubernetesApiDiscovery is not part of IScoutAdapter.
  // Per-call unsubscribe closure owns its AbortController.

  // ============================================================
  // SystemService - Version Info
  // ============================================================

  async getSystemVersion(): Promise<SystemVersion> {
    const client = this.getSystemClient()
    const response = await client.getVersion({})
    return {
      version: response.version,
      buildTime: response.buildTime,
      goVersion: response.goVersion,
    }
  }

  async getServerConfig(): Promise<Record<string, string>> {
    const client = this.getSystemClient()
    const response = await client.getConfig({})
    // Proto map<string,string> is already a plain object in Connect-ES v2
    return response.config as Record<string, string>
  }

  // ============================================================
  // Delegated: Resource API + Actions (grpcWeb-actions.ts)
  // ============================================================

  async getResource(request: GetResourceRequest, signal?: AbortSignal): Promise<ResourceObject> {
    return _getResource(this.getApiClient(), request, signal)
  }

  async listResources(request: ListResourcesRequest, signal?: AbortSignal): Promise<ListResourcesResponse> {
    return _listResources(this.getApiClient(), request, signal)
  }

  async getResourceSchema(request: ResourceSchemaRequest, signal?: AbortSignal): Promise<ResourceSchemaResponse> {
    return _getResourceSchema(this.getApiClient(), request, signal)
  }

  async getManifest(request: GetManifestRequest): Promise<GetManifestResponse> {
    return _getManifest(this.getActionClient(), request)
  }

  async applyManifest(request: ApplyManifestRequest): Promise<ApplyManifestResponse> {
    return _applyManifest(this.getActionClient(), request) // request.mode rides through
  }

  async patchResource(request: PatchResourceRequest): Promise<PatchResourceResponse> {
    return _patchResource(this.getActionClient(), request)
  }

  async addDebugContainer(request: AddDebugContainerRequest): Promise<AddDebugContainerResponse> {
    return _addDebugContainer(this.getActionClient(), request)
  }

  executeBulkAction(request: BulkActionRequest, callback: BulkActionCallback): () => void {
    return _executeBulkAction(this.getActionClient(), this.activeStreams, request, callback)
  }

  executeNodeAction(
    request: NodeActionRequest,
    onUpdate: NodeActionCallback,
    signal?: AbortSignal,
    onComplete?: () => void,
    onError?: (error: Error) => void
  ): void {
    _executeNodeAction(this.getActionClient(), this.activeStreams, request, onUpdate, signal, onComplete, onError)
  }

  executeCronJobAction(
    request: CronJobActionRequest,
    onUpdate: CronJobActionCallback,
    signal?: AbortSignal,
    onComplete?: () => void,
    onError?: (error: Error) => void
  ): void {
    _executeCronJobAction(this.getActionClient(), this.activeStreams, request, onUpdate, signal, onComplete, onError)
  }

  executeJobAction(
    request: JobActionRequest,
    onUpdate: JobActionCallback,
    signal?: AbortSignal,
    onComplete?: () => void,
    onError?: (error: Error) => void
  ): void {
    _executeJobAction(this.getActionClient(), this.activeStreams, request, onUpdate, signal, onComplete, onError)
  }

  executeWorkloadAction(
    request: WorkloadActionRequest,
    onUpdate: WorkloadActionCallback,
    signal?: AbortSignal,
    onComplete?: () => void,
    onError?: (error: Error) => void
  ): void {
    _executeWorkloadAction(this.getActionClient(), this.activeStreams, request, onUpdate, signal, onComplete, onError)
  }

  // ============================================================
  // Delegated: Sessions + Streaming (grpcWeb-sessions.ts)
  // ============================================================

  watchPodLogs(request: PodLogsRequest, callback: LogEntryCallback, onStreamEnd?: LogStreamEndCallback): () => void {
    return _watchPodLogs(this.getObservabilityClient(), this.activeStreams, request, callback, onStreamEnd)
  }

  watchControllerLogs(request: ControllerLogsRequest, callback: LogEntryCallback, onStreamEnd?: LogStreamEndCallback): () => void {
    return _watchControllerLogs(this.getObservabilityClient(), this.activeStreams, request, callback, onStreamEnd)
  }

  watchResourceEvents(request: ResourceEventsRequest, callback: EventEntryCallback, onStreamEnd?: EventStreamEndCallback): () => void {
    return _watchResourceEvents(this.getObservabilityClient(), this.activeStreams, request, callback, onStreamEnd)
  }

  watchControllerEvents(request: ControllerEventsRequest, callback: EventEntryCallback, onStreamEnd?: EventStreamEndCallback): () => void {
    return _watchControllerEvents(this.getObservabilityClient(), this.activeStreams, request, callback, onStreamEnd)
  }

  watchNamespaceEvents(request: NamespaceEventsRequest, callback: EventEntryCallback, onStreamEnd?: EventStreamEndCallback): () => void {
    return _watchNamespaceEvents(this.getObservabilityClient(), this.activeStreams, request, callback, onStreamEnd)
  }

  async createExecSession(request: ExecSessionRequest): Promise<ExecSessionResponse> {
    return _createExecSession(this.getSessionClient(), request)
  }

  async sendExecInput(request: SendExecInputRequest, signal?: AbortSignal): Promise<{ success: boolean; error?: string }> {
    return _sendExecInput(this.getSessionClient(), request, signal)
  }

  watchExecOutput(sessionId: string, callback: ExecOutputCallback): () => void {
    return _watchExecOutput(this.getSessionClient(), this.activeStreams, sessionId, callback)
  }

  async closeExecSession(sessionId: string, signal?: AbortSignal): Promise<{ success: boolean; message?: string }> {
    return _closeExecSession(this.getSessionClient(), sessionId, signal)
  }

  async canPortForward(
    clusterId: string, namespace: string, targetType: string, targetName: string,
  ): Promise<CanPortForwardResult> {
    return _canPortForward(this.getSessionClient(), clusterId, namespace, targetType, targetName)
  }

  async getExposedPorts(
    clusterId: string, namespace: string, targetType: string, targetName: string,
  ): Promise<ExposedPort[]> {
    return _getExposedPorts(this.getSessionClient(), clusterId, namespace, targetType, targetName)
  }

  async resolveServiceEndpoints(
    clusterId: string, namespace: string, serviceName: string,
  ): Promise<ResolvedServiceEndpoints> {
    return _resolveServiceEndpoints(this.getSessionClient(), clusterId, namespace, serviceName)
  }

  // createPortForward: remote sessions only, added by an extension that brings
  // remote port-forward (adapterParts).

  async listPortForwardSessions(clusterId = '', namespace = ''): Promise<PortForwardSessionInfo[]> {
    return _listPortForwardSessions(this.getSessionClient(), clusterId, namespace)
  }

  async closePortForwardSession(sessionId: string): Promise<CloseSessionResult> {
    return _closePortForwardSession(this.getSessionClient(), sessionId)
  }

  async getTopology(request: GetTopologyRequest, signal?: AbortSignal): Promise<GetTopologyResponse> {
    return _getTopology(this.getDiscoveryClient(), request, signal)
  }

  async getApiGroups(clusterId: string): Promise<ApiGroupsResponse> {
    return _getApiGroups(this.getDiscoveryClient(), clusterId)
  }

  async getAllPermissions(clusterId: string, namespaces?: string[]): Promise<AllPermissionsResponse> {
    return _getAllPermissions(this.getAuthClient(), clusterId, namespaces)
  }

  async getPermissionsSummary(clusterId: string): Promise<PermissionsSummaryResponse> {
    return _getPermissionsSummary(this.getAuthClient(), clusterId)
  }

  async checkCreateAccess(request: CreateAccessRequest): Promise<CreateAccessResponse> {
    return _checkCreateAccess(this.getAuthClient(), request)
  }

  async setNamespaceScope(clusterId: string, namespaces: string[]): Promise<NamespaceScope> {
    return _setNamespaceScope(this.getAuthClient(), clusterId, namespaces)
  }

  async getNamespaceScope(clusterId: string, refresh: boolean): Promise<NamespaceScope> {
    return _getNamespaceScope(this.getAuthClient(), clusterId, refresh)
  }

  // ============================================================
  // Delegated: Stats (grpcWeb-stats.ts)
  // ============================================================

  async getNodeStats(clusterId: string, nodeName: string): Promise<NodeStatsResponse> {
    return stats.getNodeStats(this.getStatsClient(), clusterId, nodeName)
  }

  async getClusterUsage(clusterId: string): Promise<ClusterUsageResponse> {
    return stats.getClusterUsage(this.getStatsClient(), clusterId)
  }

  async getUsageHistory(req: UsageHistoryRequest, signal?: AbortSignal): Promise<UsageHistoryResponse> {
    return stats.getUsageHistory(this.getStatsClient(), req, signal)
  }

  async listNodeGroupLabels(clusterId: string, signal?: AbortSignal): Promise<NodeGroupLabelsResponse> {
    return stats.listNodeGroupLabels(this.getStatsClient(), clusterId, signal)
  }

  async getNodeGroupUsage(req: NodeGroupUsageRequest, signal?: AbortSignal): Promise<NodeGroupUsageResponse> {
    return stats.getNodeGroupUsage(this.getStatsClient(), req, signal)
  }

  // Delegated: Helm releases (grpcWeb-helm.ts)

  async listHelmReleases(clusterId: string, namespace = '', labelsOnly = false): Promise<HelmReleaseList> {
    return helm.listHelmReleases(this.getHelmClient(), clusterId, namespace, labelsOnly)
  }

  async getHelmReleaseSummaries(clusterId: string, releases: HelmRevisionRef[], signal?: AbortSignal): Promise<HelmReleaseSummaries> {
    return helm.getHelmReleaseSummaries(this.getHelmClient(), clusterId, releases, signal)
  }

  async getHelmReleaseHistory(clusterId: string, namespace: string, name: string): Promise<HelmReleaseHistory> {
    return helm.getHelmReleaseHistory(this.getHelmClient(), clusterId, namespace, name)
  }

  async getHelmRelease(clusterId: string, namespace: string, name: string, revision = 0): Promise<HelmReleaseDetail> {
    return helm.getHelmRelease(this.getHelmClient(), clusterId, namespace, name, revision)
  }

  async getHelmReleaseFailure(clusterId: string, namespace: string, name: string, revision = 0): Promise<HelmReleaseFailure> {
    return helm.getHelmReleaseFailure(this.getHelmClient(), clusterId, namespace, name, revision)
  }

  async planHelmOperation(clusterId: string, namespace: string, name: string, kind: HelmOperationKind, revision = 0): Promise<HelmOperationPlan> {
    return helm.planHelmOperation(this.getHelmClient(), clusterId, namespace, name, kind, revision)
  }

  async runHelmOperation(req: HelmOperationRequest, onProgress?: HelmOperationProgress, signal?: AbortSignal): Promise<HelmOperationResult> {
    return helm.runHelmOperation(this.getHelmClient(), req, onProgress, signal)
  }

  async previewHelmValues(clusterId: string, namespace: string, name: string, valuesYaml: string, fullRender = false): Promise<HelmValuesPreview> {
    return helm.previewHelmValues(this.getHelmClient(), clusterId, namespace, name, valuesYaml, fullRender)
  }

  async previewHelmChartUpgrade(
    clusterId: string, namespace: string, name: string, source: string, chartVersion: string, valuesYaml: string,
  ): Promise<HelmChartUpgradePreview> {
    return helm.previewHelmChartUpgrade(this.getHelmClient(), clusterId, namespace, name, source, chartVersion, valuesYaml)
  }

  async listHelmSources(): Promise<HelmSources> {
    return helm.listHelmSources(this.getHelmClient())
  }

  async getHelmChartUpdates(charts: HelmChartRef[], signal?: AbortSignal): Promise<HelmChartUpdates> {
    return helm.getHelmChartUpdates(this.getHelmClient(), charts, signal)
  }

  async getHelmChartVersions(chart: string, currentVersion: string, project?: HelmChartProject, signal?: AbortSignal): Promise<HelmChartSourceVersions[]> {
    return helm.getHelmChartVersions(this.getHelmClient(), chart, currentVersion, project, signal)
  }

  async searchHelmCharts(query: string, signal?: AbortSignal): Promise<HelmChartSearch> {
    return helm.searchHelmCharts(this.getHelmClient(), query, signal)
  }

  async getHelmChart(origin: HelmChartOrigin, chart: string, version: string): Promise<HelmChartDetails> {
    return helm.getHelmChart(this.getHelmClient(), origin, chart, version)
  }

  async previewHelmInstall(
    clusterId: string, namespace: string, name: string, origin: HelmChartOrigin, chart: string, chartVersion: string,
    valuesYaml: string, createNamespace: boolean,
  ): Promise<HelmInstallPreview> {
    return helm.previewHelmInstall(this.getHelmClient(), clusterId, namespace, name, origin, chart, chartVersion, valuesYaml, createNamespace)
  }

  // Delegated: Upgrade readiness (grpcWeb-upgrade.ts)

  async checkUpgradeReadiness(clusterId: string, signal?: AbortSignal): Promise<UpgradeReport> {
    return _checkUpgradeReadiness(this.getUpgradeClient(), clusterId, signal)
  }

  // ============================================================
  // Delegated: File Browser (grpcWeb-files.ts)
  // ============================================================

  async listFiles(ctx: FileContext, path: string): Promise<FileEntry[]> {
    return _listFiles(this.getSessionClient(), this.activeStreams, ctx, path)
  }

  async downloadFile(
    ctx: FileContext,
    sourcePath: string,
    onProgress: (p: DownloadProgress) => void,
    expectedSize?: number,
    signal?: AbortSignal,
  ): Promise<DownloadResult> {
    return _downloadFile(this.getActionClient(), this.activeStreams, ctx, sourcePath, onProgress, expectedSize, signal)
  }

  async uploadFile(
    ctx: FileContext,
    destinationPath: string,
    file: File,
    onProgress: (p: UploadProgress) => void,
    signal?: AbortSignal,
  ): Promise<void> {
    return _uploadFile(this.getSessionClient(), this.activeStreams, ctx, destinationPath, file, onProgress, signal)
  }

  async deleteFiles(ctx: FileContext, paths: string[]): Promise<void> {
    return _deleteFiles(this.getSessionClient(), this.activeStreams, ctx, paths)
  }

  // ============================================================
  // Private: Client Getters (lazy initialization)
  // ============================================================

  private getClusterClient(): Client<typeof ClusterService> {
    if (!this.clusterClient) {
      this.clusterClient = createClient(ClusterService, this.transport)
    }
    return this.clusterClient
  }

  private getWatchClient(): Client<typeof WatchService> {
    if (!this.watchClient) {
      this.watchClient = createClient(WatchService, this.transport)
    }
    return this.watchClient
  }

  private getObservabilityClient(): Client<typeof ObservabilityService> {
    if (!this.observabilityClient) {
      this.observabilityClient = createClient(ObservabilityService, this.transport)
    }
    return this.observabilityClient
  }

  private getDiscoveryClient(): Client<typeof DiscoveryService> {
    if (!this.discoveryClient) {
      this.discoveryClient = createClient(DiscoveryService, this.transport)
    }
    return this.discoveryClient
  }

  private getApiClient(): Client<typeof ApiService> {
    if (!this.apiClient) {
      this.apiClient = createClient(ApiService, this.transport)
    }
    return this.apiClient
  }

  private getActionClient(): Client<typeof ActionService> {
    if (!this.actionClient) {
      this.actionClient = createClient(ActionService, this.transport)
    }
    return this.actionClient
  }

  private getSessionClient(): Client<typeof SessionService> {
    if (!this.sessionClient) {
      this.sessionClient = createClient(SessionService, this.transport)
    }
    return this.sessionClient
  }

  private getSystemClient(): Client<typeof SystemService> {
    if (!this.systemClient) {
      this.systemClient = createClient(SystemService, this.transport)
    }
    return this.systemClient
  }

  private getAuthClient(): Client<typeof AuthService> {
    if (!this.authClient) {
      this.authClient = createClient(AuthService, this.transport)
    }
    return this.authClient
  }

  private getHelmClient(): Client<typeof HelmService> {
    if (!this.helmClient) {
      this.helmClient = createClient(HelmService, this.transport)
    }
    return this.helmClient
  }

  private getUpgradeClient(): Client<typeof UpgradeService> {
    if (!this.upgradeClient) {
      this.upgradeClient = createClient(UpgradeService, this.transport)
    }
    return this.upgradeClient
  }

  private getStatsClient(): Client<typeof StatsService> {
    if (!this.statsClient) {
      this.statsClient = createClient(StatsService, this.transport)
    }
    return this.statsClient
  }

  // ============================================================
  // Private: Error Handling
  // ============================================================

  private handleStreamError(error: unknown): void {
    // On stream error, update connection state if not already in error
    if (this.connectionState.status !== 'error') {
      const message = error instanceof Error ? error.message : String(error)
      // Don't set error state for aborted streams
      if (!message.includes('aborted')) {
        this.setConnectionState({ status: 'error', message })
      }
    }
  }
}
