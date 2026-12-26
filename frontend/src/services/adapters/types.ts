/**
 * types.ts — Barrel re-export + ScoutClientAdapter interface.
 * The core's adapter types re-exported from sub-modules for backward
 * compatibility. External consumers import from this file; internal adapter
 * modules may import directly from types-core/types-actions/types-sessions.
 *
 * An extension adds its own members to ScoutClientAdapter by module
 * augmentation of this module and provides them as adapter parts
 * (extensions/types.ts adapterParts); this interface names only the
 * core's.
 */

// Re-export the core's types from sub-modules
export * from './types-core'
export * from './types-actions'
export * from './types-sessions'
export * from './types-stats'
export * from './types-helm'
export * from './types-upgrade'

// Import types needed by ScoutClientAdapter interface
import type {
  ConnectionState,
  ConnectionChangeCallback,
  ClusterInfo,
  ClusterEventCallback,
  WatchResourcesRequest,
  ResourceEventCallback,
  WatchApiDiscoveryRequest,
  ApiDiscoveryEventCallback,
  ApiGroupsResponse,
  BackendMemoryStats,
  InformerStats,
  SubscriptionStats,
  SystemVersion,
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
} from './types-core'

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

import type {
  PodLogsRequest,
  LogEntryCallback,
  LogStreamEndCallback,
  ControllerLogsRequest,
  ResourceEventsRequest,
  EventEntryCallback,
  EventStreamEndCallback,
  ControllerEventsRequest,
  NamespaceEventsRequest,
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

import type {
  ClusterUsageResponse, NodeGroupLabelsResponse, NodeGroupUsageRequest, NodeGroupUsageResponse, NodeStatsResponse,
  UsageHistoryRequest, UsageHistoryResponse,
} from './types-stats'
import type {
  HelmOperationKind, HelmOperationPlan, HelmOperationProgress, HelmOperationRequest, HelmOperationResult,
  HelmReleaseDetail, HelmReleaseFailure, HelmReleaseHistory, HelmReleaseList, HelmRevisionRef, HelmReleaseSummaries, HelmValuesPreview,
  HelmChartRef, HelmChartSourceVersions, HelmChartUpdates, HelmChartUpgradePreview, HelmSources, HelmChartProject,
  HelmChartSearch, HelmChartDetails, HelmInstallPreview, HelmChartOrigin,
} from './types-helm'
import type { UpgradeReport } from './types-upgrade'

// Adapter interface - implemented by Wails and gRPC-Web adapters
export interface ScoutClientAdapter {
  // Connection management
  // Note: adapters establish side-effect subscriptions (e.g. Wails event listeners,
  // gRPC-Web interceptors) in their constructor; there is no explicit connect() step.
  // Transport readiness is verified lazily on the first RPC (e.g. listClusters()).
  disconnect(): void
  getConnectionState(): ConnectionState
  onConnectionChange(callback: ConnectionChangeCallback): () => void

  // Debug/diagnostics
  getMemoryStats?(): Promise<BackendMemoryStats>
  forceGC?(): Promise<BackendMemoryStats>
  getInformerStats?(): Promise<InformerStats>
  // Unified subscription registry snapshot (Wails-only).
  getSubscriptionStats?(): Promise<SubscriptionStats>

  // System info
  getSystemVersion?(): Promise<SystemVersion>

  // Runtime config (web mode only -- reads server-side config keys)
  getServerConfig?(): Promise<Record<string, string>>

  // Clusters
  listClusters(): Promise<ClusterInfo[]>
  watchClusters(
    callback: ClusterEventCallback,
    onStreamEnd?: (reason: 'error' | 'closed') => void
  ): () => void
  // There is no stopWatchClusters() — each watchClusters call returns
  // a per-subscription unsubscribe closure that owns its subId.

  // User-initiated probe for a CLUSTER_STATUS_UNVERIFIED cluster.
  // Unary RPC; Scout enforces a 5s server-side deadline and runs exec
  // credential plugins with InteractiveMode=Never. Post-probe status arrives
  // organically via WatchClusters as a MODIFIED event — this method resolves
  // only when the probe RPC itself returns (no response payload is exposed
  // to callers; on failure the rejection's `message` carries Scout's
  // error_message so the UI can render an inline tooltip).
  probeCluster(clusterId: string): Promise<void>

  // Resources
  watchResources(
    request: WatchResourcesRequest,
    callback: ResourceEventCallback,
    onStreamEnd?: (reason: 'error' | 'closed') => void
  ): () => void
  stopWatchResources(request: WatchResourcesRequest): void

  // API Discovery
  watchKubernetesApiDiscovery(
    request: WatchApiDiscoveryRequest,
    callback: ApiDiscoveryEventCallback,
    onStreamEnd?: (reason: 'error' | 'closed') => void
  ): () => void
  // There is no stopWatchKubernetesApiDiscovery(req) — same rationale
  // as above. Per-call unsubscribe handle owns the subId.

  // ============================================================
  // Extended API Methods (optional, gRPC-Web only)
  // ============================================================

  // ApiService
  // signal cancels the call on gRPC-Web; a Wails call cannot be cancelled (drop a late answer).
  getResource?(request: GetResourceRequest, signal?: AbortSignal): Promise<ResourceObject>
  // signal cancels the call on gRPC-Web; a Wails call cannot be cancelled (drop a late answer).
  listResources?(request: ListResourcesRequest, signal?: AbortSignal): Promise<ListResourcesResponse>
  // Schema of the create form; a throw means "no schema".
  // signal cancels the call on gRPC-Web (a Wails call has its own timeout).
  getResourceSchema?(request: ResourceSchemaRequest, signal?: AbortSignal): Promise<ResourceSchemaResponse>

  // ActionService
  getManifest?(request: GetManifestRequest): Promise<GetManifestResponse>
  applyManifest?(request: ApplyManifestRequest): Promise<ApplyManifestResponse>
  /** Unary partial-update RPC; parity enforced across both adapters. */
  patchResource?(request: PatchResourceRequest): Promise<PatchResourceResponse>
  addDebugContainer?(request: AddDebugContainerRequest): Promise<AddDebugContainerResponse>
  executeBulkAction?(request: BulkActionRequest, callback: BulkActionCallback): () => void

  // ObservabilityService - Logs
  watchPodLogs?(request: PodLogsRequest, callback: LogEntryCallback, onStreamEnd?: LogStreamEndCallback): () => void
  watchControllerLogs?(request: ControllerLogsRequest, callback: LogEntryCallback, onStreamEnd?: LogStreamEndCallback): () => void

  // ObservabilityService - Events
  watchResourceEvents?(request: ResourceEventsRequest, callback: EventEntryCallback, onStreamEnd?: EventStreamEndCallback): () => void
  watchControllerEvents?(request: ControllerEventsRequest, callback: EventEntryCallback, onStreamEnd?: EventStreamEndCallback): () => void
  watchNamespaceEvents?(request: NamespaceEventsRequest, callback: EventEntryCallback, onStreamEnd?: EventStreamEndCallback): () => void

  // SessionService - Exec (container exec via Scout Session API)
  // Note: AttachPortForward excluded - bidirectional streaming not supported in gRPC-Web
  createExecSession?(request: ExecSessionRequest): Promise<ExecSessionResponse>
  sendExecInput?(request: SendExecInputRequest, signal?: AbortSignal): Promise<{ success: boolean; error?: string }>
  watchExecOutput?(sessionId: string, callback: ExecOutputCallback): () => void
  closeExecSession?(sessionId: string, signal?: AbortSignal): Promise<{ success: boolean; message?: string }>

  // ActionService - Node Operations
  executeNodeAction?(
    request: NodeActionRequest,
    onUpdate: NodeActionCallback,
    signal?: AbortSignal,
    onComplete?: () => void,
    onError?: (error: Error) => void
  ): void

  // ActionService - CronJob Operations
  executeCronJobAction?(
    request: CronJobActionRequest,
    onUpdate: CronJobActionCallback,
    signal?: AbortSignal,
    onComplete?: () => void,
    onError?: (error: Error) => void
  ): void

  // ActionService - Job Operations
  executeJobAction?(
    request: JobActionRequest,
    onUpdate: JobActionCallback,
    signal?: AbortSignal,
    onComplete?: () => void,
    onError?: (error: Error) => void
  ): void

  // DiscoveryService - Topology; signal stops the work in the hub too
  getTopology?(request: GetTopologyRequest, signal?: AbortSignal): Promise<GetTopologyResponse>

  // DiscoveryService - the cluster's API groups in one answer
  getApiGroups?(clusterId: string): Promise<ApiGroupsResponse>

  // Permissions Report; namespaces: only these (none = all)
  getAllPermissions?(clusterId: string, namespaces?: string[]): Promise<AllPermissionsResponse>
  getPermissionsSummary?(clusterId: string): Promise<PermissionsSummaryResponse>
  // One create check, no licence feature; a throw means "unknown".
  checkCreateAccess?(request: CreateAccessRequest): Promise<CreateAccessResponse>

  // Namespace scope (Desktop): hints the user works in, and the
  // access to each evaluated namespace. FAILED_PRECONDITION on Server.
  setNamespaceScope?(clusterId: string, namespaces: string[]): Promise<NamespaceScope>
  getNamespaceScope?(clusterId: string, refresh: boolean): Promise<NamespaceScope>

  // ActionService - Workload Operations
  executeWorkloadAction?(
    request: WorkloadActionRequest,
    onUpdate: WorkloadActionCallback,
    signal?: AbortSignal,
    onComplete?: () => void,
    onError?: (error: Error) => void
  ): void

  // SessionService - Port Forward
  canPortForward?(
    clusterId: string,
    namespace: string,
    targetType: string,
    targetName: string
  ): Promise<CanPortForwardResult>

  getExposedPorts?(
    clusterId: string,
    namespace: string,
    targetType: string,
    targetName: string
  ): Promise<ExposedPort[]>

  resolveServiceEndpoints?(
    clusterId: string,
    namespace: string,
    serviceName: string
  ): Promise<ResolvedServiceEndpoints>

  checkLocalPortAvailable?(port: number): Promise<boolean>

  createLocalPortForward?(
    clusterId: string,
    namespace: string,
    targetType: string,
    targetName: string,
    targetPort: number,
    localPort: number
  ): Promise<LocalPortForwardResult>

  /**
   * Unified creation path: embedded on Wails; on gRPC-Web only an extension
   * that brings remote port-forward adds it (adapterParts).
   */
  createPortForward?(
    clusterId: string,
    namespace: string,
    targetType: string,
    targetName: string,
    targetPort: number,
    localPort: number
  ): Promise<PortForwardCreateResult>

  /** List PF sessions without probing a browser-local port. */
  listPortForwardSessions?(clusterId?: string, namespace?: string): Promise<PortForwardSessionInfo[]>

  listActiveSessions?(clusterId: string): Promise<PortForwardSessionInfo[]>

  listActiveSessionsWithHealth?(clusterId: string): Promise<PortForwardSessionHealth[]>

  /** List all sessions from ALL clusters (no filter) */
  listAllActiveSessions?(): Promise<PortForwardSessionInfo[]>

  /** List all sessions from ALL clusters with health check */
  listAllActiveSessionsWithHealth?(): Promise<PortForwardSessionHealth[]>

  closePortForwardSession?(sessionId: string): Promise<CloseSessionResult>

  // ActionService - File Operations (File Browser)
  // A transfer's `signal` cancels it on both transports: the call rejects
  // with TransferCancelledError (transfer-cancel.ts).
  listFiles?(ctx: FileContext, path: string): Promise<FileEntry[]>
  downloadFile?(
    ctx: FileContext,
    sourcePath: string,
    onProgress: (p: DownloadProgress) => void,
    expectedSize?: number,
    signal?: AbortSignal,
  ): Promise<DownloadResult>
  uploadFile?(
    ctx: FileContext,
    destinationPath: string,
    file: File,
    onProgress: (p: UploadProgress) => void,
    signal?: AbortSignal,
  ): Promise<void>
  deleteFiles?(ctx: FileContext, paths: string[]): Promise<void>

  // File save/reveal operations (Wails only - not available in gRPC-Web)
  getDownloadsPath?(): Promise<string>
  /** Saves generated text (a table export) to Downloads; returns the path. */
  saveTextFile?(fileName: string, text: string): Promise<{ path: string; error: string }>
  revealInFinder?(path: string): Promise<void>

  // Upload file by local path (Wails embedded mode only).
  // When available, fileBrowserStore uses this instead of chunk-based uploadFile.
  uploadFileByPath?: (
    localPath: string,
    ctx: FileContext,
    destinationPath: string,
    onProgress: (p: UploadProgress) => void,
    signal?: AbortSignal,
  ) => Promise<void>

  // Open native file dialog and return selected paths (Wails embedded mode only).
  // Returns empty array if cancelled. Used by fileBrowserStore.uploadFilesFromDisk().
  selectFilesForUpload?: () => Promise<string[]>

  // StatsService - Node Statistics (GetNodeStats)
  getNodeStats?(clusterId: string, nodeName: string): Promise<NodeStatsResponse>
  // StatsService - the cluster's usage from its metrics store
  getClusterUsage?(clusterId: string): Promise<ClusterUsageResponse>
  // StatsService - one object's usage over time, for its detail page.
  // signal aborts the call on gRPC-Web; Wails ignores it (the caller drops stale answers).
  getUsageHistory?(req: UsageHistoryRequest, signal?: AbortSignal): Promise<UsageHistoryResponse>
  // StatsService - the cluster's nodes over time by node labels; signal as above.
  listNodeGroupLabels?(clusterId: string, signal?: AbortSignal): Promise<NodeGroupLabelsResponse>
  getNodeGroupUsage?(req: NodeGroupUsageRequest, signal?: AbortSignal): Promise<NodeGroupUsageResponse>

  // HelmService - Helm releases and their operations. revision 0 = latest.
  // Both transports implement it; optional like the other services so a test
  // double need not.
  /** labelsOnly: rows from the release Secrets' labels, no record read; getHelmReleaseSummaries fills them in. */
  listHelmReleases?(clusterId: string, namespace?: string, labelsOnly?: boolean): Promise<HelmReleaseList>
  /** At most 50 refs. signal aborts the call on gRPC-Web; Wails ignores it (the caller drops stale answers). */
  getHelmReleaseSummaries?(clusterId: string, releases: HelmRevisionRef[], signal?: AbortSignal): Promise<HelmReleaseSummaries>
  getHelmReleaseHistory?(clusterId: string, namespace: string, name: string): Promise<HelmReleaseHistory>
  getHelmRelease?(clusterId: string, namespace: string, name: string, revision?: number): Promise<HelmReleaseDetail>
  getHelmReleaseFailure?(clusterId: string, namespace: string, name: string, revision?: number): Promise<HelmReleaseFailure>
  planHelmOperation?(clusterId: string, namespace: string, name: string, kind: HelmOperationKind, revision?: number): Promise<HelmOperationPlan>
  /** signal stops listening (gRPC-Web); the operation itself runs on in Scout. */
  runHelmOperation?(req: HelmOperationRequest, onProgress?: HelmOperationProgress, signal?: AbortSignal): Promise<HelmOperationResult>
  previewHelmValues?(clusterId: string, namespace: string, name: string, valuesYaml: string, fullRender?: boolean): Promise<HelmValuesPreview>
  previewHelmChartUpgrade?(
    clusterId: string, namespace: string, name: string, source: string, chartVersion: string, valuesYaml: string,
  ): Promise<HelmChartUpgradePreview>
  listHelmSources?(): Promise<HelmSources>
  /** signal stops the call when the view goes away (gRPC-Web; a Wails call runs to its end). */
  getHelmChartUpdates?(charts: HelmChartRef[], signal?: AbortSignal): Promise<HelmChartUpdates>
  getHelmChartVersions?(chart: string, currentVersion: string, project?: HelmChartProject, signal?: AbortSignal): Promise<HelmChartSourceVersions[]>
  /** Charts to install, by name or description, in the chart sources (and Artifact Hub when on). */
  searchHelmCharts?(query: string, signal?: AbortSignal): Promise<HelmChartSearch>
  /** One version of a chart: README, default values, schema, Kubernetes range, CRDs. */
  getHelmChart?(origin: HelmChartOrigin, chart: string, version: string): Promise<HelmChartDetails>
  /** valuesYaml: the user's overrides only. */
  previewHelmInstall?(
    clusterId: string, namespace: string, name: string, origin: HelmChartOrigin, chart: string, chartVersion: string,
    valuesYaml: string, createNamespace: boolean,
  ): Promise<HelmInstallPreview>

  // UpgradeService - what upgrading the cluster's Kubernetes would break, every
  // step up to the newest known minor in one call (the client picks the target).
  checkUpgradeReadiness?(clusterId: string, signal?: AbortSignal): Promise<UpgradeReport>

  // ClusterService - Force Revalidate (Wails desktop only)
  // Triggers immediate Scout health revalidation for one or all clusters.
  // Non-blocking: results arrive via WatchClusters stream as MODIFIED events.
  forceRevalidateClusters?(clusterName: string): Promise<{ triggered: boolean; count: number }>
}
