/**
 * types-core.ts — Core infrastructure types for Scout client adapters.
 * Connection state, cluster events, resource events, metrics, discovery,
 * watch requests, system info, port forward, and file browser types.
 */

// ============================================================
// Connection State
// ============================================================

// Connection state for UI feedback
export type ConnectionState =
  | { status: 'disconnected' }
  | { status: 'connecting' }
  | { status: 'connected' }
  | { status: 'reconnecting'; attempt: number }
  | { status: 'error'; message: string }

// ============================================================
// Cluster Types
// ============================================================

// Cluster types - aligned with Go backend (backend/clusters.go ClusterInfo).
// Enums are carried as full proto value names, the form Go's enum String()
// yields on the Wails transport and grpcWeb-mappers-core.ts reproduces.
export interface ClusterInfo {
  /**
   * Display label only — not unique, not stable. A remote cluster carries
   * the display name an extension gives it here, which may change on a
   * collision with a direct context, so it can change while the cluster
   * stays the same. Never key, store or route by it.
   */
  name: string
  server: string
  /**
   * The unique key: the clusters store is keyed by it, and it is the cluster
   * id in URLs (`/c/<context>`), pinned/recent views and every Scout RPC. A
   * kubeconfig context for direct clusters, the extension's key for remote ones.
   */
  context: string
  /**
   * Scout's stable routing key: equals `context` for direct clusters,
   * the extension's key for remote ones. Absent from an older scout.
   */
  id?: string
  /**
   * Where the record comes from. Both mappers always fill it; optional
   * only for placeholder records (HEARTBEAT / VALIDATION_PROGRESS). Read an
   * absent value as DIRECT.
   */
  provider?: ClusterProvider
  /** A remote cluster's registration phase; UNSPECIFIED for direct. Orthogonal to `status`. */
  phase?: ClusterPhase
  namespace?: string
  status: ClusterStatus
  version?: string
  errorMessage?: string
  // Typed sign-in-expired reason. Orthogonal to status:
  // gray needs-auth is driven by reason === 'CLUSTER_STATUS_REASON_NEEDS_AUTH', NOT
  // by status. Absent/UNSPECIFIED ⇒ not-need-auth.
  reason?: ClusterStatusReason
  /**
   * Unix ms of the last health check; absent when never checked. Scout
   * refreshes it without an event, so on a record from WatchClusters
   * it is the time of the last change — only a ListClusters/GetCluster read is
   * current. Never derive "checked N ago" from a streamed record.
   */
  lastCheck?: number
  /**
   * Remote clusters only: a partial loss of serving replicas — the cluster
   * holds a connection on `connected` of the `expected` replicas,
   * `connected < expected`. Present only for an ACTIVE cluster while it misses
   * some replica; absent with the full set or when Scout does not know the
   * replicas. It does not change `status`: requests go to a replica with the
   * connection, so the cluster still serves.
   */
  tunnelReplicas?: TunnelReplicas
}

/** A partial loss of the serving replicas holding a remote cluster's connection. */
export interface TunnelReplicas {
  /** Replicas the cluster should hold a connection to: min(ready replicas, server count). */
  expected: number
  /** Of them, replicas with a verified connection of this cluster; always below expected. */
  connected: number
}

export type ClusterStatusReason =
  | 'CLUSTER_STATUS_REASON_UNSPECIFIED'
  | 'CLUSTER_STATUS_REASON_NEEDS_AUTH'
  // Remote clusters — from the server's check of the connection
  // with the cluster's own credential; never a user's RBAC.
  | 'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE'
  | 'CLUSTER_STATUS_REASON_GATEWAY_UNAVAILABLE'
  | 'CLUSTER_STATUS_REASON_API_UNAVAILABLE'
  | 'CLUSTER_STATUS_REASON_AUTH_REJECTED'
  | 'CLUSTER_STATUS_REASON_RBAC_MISSING'
  | 'CLUSTER_STATUS_REASON_ACCESS_REVOKED'
  | 'CLUSTER_STATUS_REASON_ACCESS_UNAVAILABLE'

/**
 * No UNSPECIFIED member: an older scout leaves the field unset, and its
 * list held kubeconfig clusters only, so both mappers turn UNSPECIFIED — and
 * any value newer than this client — into DIRECT, the proto's compatibility
 * value (the record is then treated the way an older client treats it).
 */
export type ClusterProvider =
  | 'CLUSTER_PROVIDER_DIRECT'   // kubeconfig context
  | 'CLUSTER_PROVIDER_REMOTE'   // a remote cluster an extension serves, under its key

/**
 * Durable state of a remote cluster's registration, not connection liveness:
 * a disconnect leaves it unchanged, revoke is a MODIFIED to REVOKED (not a
 * REMOVED). UNSPECIFIED for direct clusters and for a value newer than this client.
 */
export type ClusterPhase =
  | 'CLUSTER_PHASE_UNSPECIFIED'
  | 'CLUSTER_PHASE_PENDING'
  | 'CLUSTER_PHASE_ACTIVE'
  | 'CLUSTER_PHASE_REVOKED'
  | 'CLUSTER_PHASE_ERROR'

export type ClusterStatus =
  | 'CLUSTER_STATUS_UNKNOWN'
  | 'CLUSTER_STATUS_HEALTHY'
  | 'CLUSTER_STATUS_UNHEALTHY'
  | 'CLUSTER_STATUS_UNVERIFIED'  // exec-auth cluster, probe deferred on Desktop.
                                  // Server builds never emit this value
                                  // (Scout's compile-time DeferExecAuthProbe flag is OFF).
                                  // UI surfaces it as a click-to-connect state.
  | 'CLUSTER_STATUS_DEGRADED'    // remote cluster, recoverable failure:
                                  // open sessions survive, subscriptions are not gated.

// ClusterAction values from protobuf ClusterUpdate.Action enum (String() returns short names)
export type ClusterAction =
  | 'ADDED'
  | 'MODIFIED'
  | 'REMOVED'
  | 'HEARTBEAT'
  | 'VALIDATION_PROGRESS'

export type ClusterChangeType =
  | 'UNSPECIFIED'
  | 'STATUS_ONLY'
  | 'METADATA'
  | 'CONFIGURATION'

/** Pass kind as the protobuf enum name. */
export type ValidationPassKind =
  | 'VALIDATION_PASS_KIND_UNSPECIFIED'
  | 'VALIDATION_PASS_KIND_INITIAL'
  | 'VALIDATION_PASS_KIND_PERIODIC'
  | 'VALIDATION_PASS_KIND_FORCED'

/**
 * Progress of one cluster-validation pass.
 *
 * `done` is absolute rather than a delta because scout's watcher fan-out is
 * non-blocking and drops events for a full buffer — a lost intermediate message
 * must be harmless. `finished` is its own field because the hard-timeout exit
 * ends a pass with `done < total`.
 */
export interface ValidationProgress {
  done: number
  total: number
  kind: ValidationPassKind
  finished: boolean
  /**
   * How many REGISTERED clusters the pass did not take at all. Constant for the whole pass, like `total` — both are fixed by
   * scout's bucket sort before the first worker starts — so any event of the
   * pass carries the authoritative value.
   *
   * `total + skipped` is what was registered AT PASS TIME, which is NOT the same
   * as the number of clusters currently in the list: a kubeconfig hot-reload can
   * land between the pass and the render. Do not present the sum as a count of
   * anything the user can see on screen.
   */
  skipped: number
}

export interface ClusterEvent {
  action: ClusterAction
  cluster: ClusterInfo
  changeType?: ClusterChangeType
  /** Set only for VALIDATION_PROGRESS, where `cluster` carries nothing. */
  progress?: ValidationProgress
}

// ============================================================
// Resource Types
// ============================================================

// Resource types - aligned with Go backend (protobuf enum.String() returns short names)
export type ResourceEventType =
  | 'BULK_SYNC_START'
  | 'ADDED'
  | 'MODIFIED'
  | 'DELETED'
  | 'BULK_SYNC_END'
  | 'METRICS_UPDATE'
  | 'STATE_UPDATE'
  | 'HEARTBEAT'
  | 'SUBSCRIPTION_CLOSED'
  | 'ERROR'
  | 'TABLE_DEFINITION'  // Column definitions (first event when includeTableCells=true)
  | 'RECONNECTED'
  | 'METRICS_DEGRADED'
  | 'METRICS_RESTORED'

/** Subscription status from Scout metadata (STATE_UPDATE events) */
export type SubscriptionStatusType =
  | 'SUBSCRIPTION_INITIALIZING'
  | 'SUBSCRIPTION_SYNCHRONIZING'
  | 'SUBSCRIPTION_LIVE'
  | 'SUBSCRIPTION_DISCONNECTED'

/**
 * Source of an all-namespaces subscription (STATE_UPDATE events):
 * CLUSTER — one informer across the cluster; NAMESPACES — merged from the
 * namespaces the user may read (Desktop). Absent for a namespaced request.
 */
export type SubscriptionScopeType = 'CLUSTER' | 'NAMESPACES'

export interface ContainerUsageMetric {
  name: string
  cpu?: string     // e.g. "50m"
  memory?: string  // e.g. "64Mi"
}

export interface ResourceMetrics {
  cpuUsage?: string
  memoryUsage?: string
  /** Per-container usage breakdown (pods only, from PodUsageMetrics.containers) */
  containers?: ContainerUsageMetric[]
}

/**
 * Structured data from Scout API table-only mode.
 * Contains labels and resource-specific fields.
 *
 * Populated when includeTableCells=true AND includeObject=false.
 * Provides QuickInfoBar data without full K8s object overhead (~50x smaller).
 */
export interface StructuredData {
  // All resources - labels from metadata.labels
  labels?: Record<string, string>

  // Base fields (all resources) — from BuildStructuredData() + AddTimestampsToStructuredData()
  creationTimestamp?: string // RFC3339, always present
  deletionTimestamp?: string // RFC3339, only when resource is being deleted (Terminating)

  // Pod-specific: who runs the pod. Empty for a pod nobody owns,
  // absent from a Scout before 0.8.2.
  owner?: { kind?: string; name?: string; custom?: boolean }

  // Pod-specific (from status object)
  status?: {
    phase?: string
    podIP?: string
    reason?: string // Pod-level reason (Evicted, Shutdown, BackoffLimitExceeded, etc.)
    conditions?: Array<{
      type: string
      status: string
      reason?: string
      message?: string
    }>
    containerStatuses?: ContainerStatusInfo[]
    initContainerStatuses?: ContainerStatusInfo[]
  }

  // Node-specific (from spec.taints)
  taints?: Array<{ key: string; value?: string; effect: string }>

  // Pod-specific (from spec.nodeName)
  nodeName?: string

  // Service-specific
  externalIPs?: string[]
  selector?: Record<string, string>
  endpoints?: Array<{
    ip: string
    port: number
    protocol?: string
    ready: boolean
    podName?: string
  }>

  // Metrics enrichment — nodes, namespaces, workloads (NodeMetricsEnricher, etc.)
  // Shape varies per resource type: flat K8s quantity strings ("2500m", "4Gi"), numbers
  // (pod_count), unknown[] (e.g. quotas), or nested per-resource maps (node
  // requests/limits/allocatable: Record<resourceName, quantityString>).
  // Populated via synthetic MODIFIED events (debounce 500ms). Absent until first enrichment.
  metrics?: Record<string, string | number | unknown[] | Record<string, string>>

  // Ingress-specific (from buildIngressStructuredData)
  // addresses absent = LB pending; hasTLS absent (not false) = no TLS configured
  addresses?: string[]
  backends?: Array<{
    host: string         // empty string for defaultBackend or missing host
    serviceName: string
    servicePort: string  // always string: "80" or "http" (normalized by Scout)
  }>
  hasTLS?: true          // ABSENT when no TLS — never set to false

  // NetworkPolicy-specific (from buildNetworkPolicyStructuredData)
  // isSelectAll/hasIngressRules/hasEgressRules always present for netpol rows,
  // but typed as optional because StructuredData is shared across all resource types.
  policyTypes?: string[]       // ["Ingress"], ["Egress"], ["Ingress","Egress"]; ABSENT when not specified in manifest
  isSelectAll?: boolean        // true when podSelector is empty/absent (namespace-wide scope)
  hasIngressRules?: boolean    // true when spec.ingress[] is non-empty
  hasEgressRules?: boolean     // true when spec.egress[] is non-empty
}

/** Container status shape — shared between containerStatuses and initContainerStatuses */
export interface ContainerStatusInfo {
  name: string
  ready: boolean
  restartCount: number
  imageID?: string
  state?: {
    waiting?: { reason?: string; message?: string }
    running?: { startedAt?: string }
    terminated?: {
      reason?: string
      exitCode?: number
      signal?: number
      message?: string
    }
  }
  lastState?: {
    terminated?: { reason?: string; exitCode?: number; signal?: number }
  }
}

/** Pod UI status — computed from structuredData in handleGenericCellsEvent */
export type PodUIStatus =
  | 'Terminating'
  | 'Evicted'
  | 'NodeShutdown'
  | 'Unknown'
  | 'CrashLoopBackOff'
  | 'OOMKilled'
  | 'ImageError'
  | 'ConfigError'
  | 'StartError'
  | 'Error'
  | 'Failed'
  | 'NotReady'
  | 'Initializing'
  | 'Starting'
  | 'Pending'
  | 'Completed'
  | 'Running'

/** Semantic color for pod UI status — maps to existing CSS tokens in globals.css */
export type PodUIColor = 'error' | 'warning' | 'info' | 'muted' | 'success'

export interface ErrorInfo {
  code: string
  message: string
  isRetryable: boolean
}

// PrinterColumn represents a table column definition from Kubernetes API
export interface PrinterColumn {
  name: string        // "NAME", "READY", "STATUS"
  type: string        // "string", "integer", "date"
  format: string      // "name", "date-time", ""
  description: string // Column description
  priority: number    // 0=always, >0=wide mode only
}

// TableDefinition contains column definitions for table rendering
export interface TableDefinition {
  columns: PrinterColumn[]
}

/**
 * ResourceRow - row data for generic table views (Table Cells API)
 *
 * Contains pre-formatted cell values from server, matching column order
 * from TableDefinition.
 *
 * In table-only mode (includeTableCells=true, includeObject=false),
 * also contains structuredData with labels and resource-specific fields.
 */
export interface ResourceRow {
  uid: string              // Resource UID for identification
  name: string             // Resource name
  namespace?: string       // Resource namespace (empty for cluster-scoped)
  cells: string[]          // Pre-formatted cell values matching column order

  // Table-only mode fields (from Scout API structured_data extension)
  structuredData?: StructuredData  // Labels + resource-specific data
  creationTimestamp?: Date         // Resource creation time (UTC)

  // Computed fields
  uiStatus?: PodUIStatus          // pods only
  uiColor?: PodUIColor            // pods (all colors) + workload controllers (all colors)
  workloadContainers?: Array<{ name: string; image: string }>  // workloads only (from hidden columns)
}

/**
 * BulkSyncInfo contains progress information for bulk sync operations.
 * Sent with BULK_SYNC_START and BULK_SYNC_END events.
 */
export interface BulkSyncInfo {
  totalObjects: number           // Total objects to sync
  processedObjects?: number      // Objects processed so far
  remainingObjects?: number      // Objects remaining
  isComplete?: boolean           // Whether sync is complete
  startedAt?: string             // ISO timestamp when sync started
}

export interface ResourceEvent {
  clusterId: string
  eventType: ResourceEventType
  resourceType: string
  object?: Record<string, unknown>
  metrics?: ResourceMetrics
  errorInfo?: ErrorInfo

  // Table Cells API fields
  resourceUid?: string           // Resource UID for identification
  resourceName?: string          // Resource name
  resourceNamespace?: string     // Resource namespace (empty for cluster-scoped)
  cells?: string[]               // Pre-formatted cell values
  tableDefinition?: TableDefinition // Column definitions (TABLE_DEFINITION event)

  // Structured Data Extension (table-only mode)
  // Populated when includeTableCells=true AND includeObject=false
  structuredData?: StructuredData      // Labels + resource-specific data
  creationTimestamp?: string           // ISO timestamp string from protobuf

  // Bulk sync progress (BULK_SYNC_START, BULK_SYNC_END events)
  bulkSyncInfo?: BulkSyncInfo

  // Subscription metadata (STATE_UPDATE events)
  subscriptionStatus?: SubscriptionStatusType
  subscriptionScope?: SubscriptionScopeType
  scopeNamespaces?: string[]   // NAMESPACES: the namespaces data comes from
  scopeTruncated?: boolean     // NAMESPACES: more readable than served
}

// ============================================================
// API Discovery Types
// ============================================================

// API Discovery types - aligned with scout.v1.discovery.proto
export interface ApiResource {
  group: string       // API group (empty for core)
  version: string     // API version (e.g., "v1")
  kind: string        // Resource kind singular (e.g., "Pod")
  name: string        // Resource name plural (e.g., "pods")
  namespaced: boolean // true if namespaced
  verbs: string[]     // Supported verbs (e.g., ["get", "list", "watch"])
  shortNames?: string[] // Short names (e.g., ["po"] for pods)
  categories?: string[] // Categories (e.g., ["all"])
}

export interface ApiDiscoverySnapshot {
  clusterId: string
  resources: ApiResource[]
  updatedAt?: string
  resourceCount: number
  errorInfo?: ErrorInfo
  isHeartbeat?: boolean  // true if heartbeat message (empty resources, don't process as data)
}

/** One API group a cluster serves (DiscoveryService.GetApiGroups) */
export interface ApiGroup {
  name: string           // "" for the core group
  version: string        // preferred version
  resourceCount: number  // resource types, subresources not counted
}

/** A cluster's API groups, sorted by name (core first) */
export interface ApiGroupsResponse {
  groups: ApiGroup[]
  updatedAt?: string     // RFC3339; when the discovery cache was refreshed
}

// ============================================================
// Callback Types
// ============================================================

export type ClusterEventCallback = (event: ClusterEvent) => void
export type ResourceEventCallback = (event: ResourceEvent) => void
export type ApiDiscoveryEventCallback = (snapshot: ApiDiscoverySnapshot) => void
export type ConnectionChangeCallback = (state: ConnectionState) => void

// ============================================================
// Watch Request Types
// ============================================================

export interface WatchResourcesRequest {
  clusterId: string
  namespace: string
  resourceType: string
  includeTableCells?: boolean  // Include server-side table cells (default: false)
  includeObject?: boolean      // Include full K8s object (default: true)
  labelSelector?: string       // K8s label selector for server-side filtering (e.g., "app=nginx,env!=dev")
  fieldSelector?: string       // K8s field selector (e.g., "status.phase=Running")
  preferJsonEncoding?: boolean // Use JSON bytes for structured_data (gRPC-Web only, default: false)
  bulkSyncIntervalMin?: number // Periodic stream repair interval in minutes (0 = server default, -1 = only after a dropped event, >0 = interval)
  subscriptionId?: string      // Per-subscription Wails channel ID (optional in shared type — GrpcWebAdapter ignores,
                               // WailsAdapter always provides via crypto.randomUUID())
}

export interface WatchApiDiscoveryRequest {
  clusterId: string
}

// ============================================================
// System Info & Diagnostics
// ============================================================

// Memory stats from Go backend
export interface BackendMemoryStats {
  heapAllocMB: number
  heapSysMB: number
  heapObjectsCount: number
  goroutineCount: number
  activeWatchers: string[]
  // Unified subscription registry snapshot.
  // Optional because gRPC-Web adapters lack the binding — Wails-only field.
  subscriptions?: SubscriptionStats
}

// Registry snapshot returned by GetMemoryStats / GetSubscriptionStats.
export interface SubscriptionStats {
  total: number
  byFamily: Record<string, number>
  reaperCancels: number
  supersessionCancels: number
  heartbeatsReceived: number
  registerCount: number
  explicitCancels: number
}

// Scout server version info
export interface SystemVersion {
  version: string
  buildTime?: string
  goVersion?: string
}

// Informer stats from Scout embedded SDK (for debug panel)
export interface InformerInfo {
  key: string
  refCount: number
  status: 'ACTIVE' | 'STALE'
  cacheSize: number
  createdAt: string // ISO date from Go time.Time
  resourceType: string
  namespace: string
  clusterName: string
  ttlRemaining: number // nanoseconds (Go time.Duration)
}

export interface InformerStats {
  activeInformers: number
  staleInformers: number
  totalCacheSize: number
  ttlDuration: number // nanoseconds
  informers: InformerInfo[]
}

// ============================================================
// Port Forward Types (SessionService)
// ============================================================

/** Result of CanPortForward check */
export interface CanPortForwardResult {
  canForward: boolean
  reason?: string
  availablePods?: PodEndpoint[]
}

/** Pod backing a service */
export interface PodEndpoint {
  podName: string
  podIP: string
  isReady: boolean
}

/** Exposed port from Pod or Service */
export interface ExposedPort {
  port: number
  protocol: string           // "TCP" or "UDP"
  name?: string              // e.g., "http", "grpc"
  containerName?: string     // For Pods (display only)
  targetPort?: number        // For Services (port on pod)
}

/** Pod endpoint returned when resolving a Service target. */
export interface ServiceEndpoint {
  podName: string
  podIP: string
  isReady: boolean
  nodeName?: string
  ports: number[]
}

/** Service metadata used by the port-forward dialog. */
export interface ResolvedServiceEndpoints {
  endpoints: ServiceEndpoint[]
  serviceType: string
  clusterIP?: string
  externalIP?: string
}

/** Result of CreateLocalPortForward */
export interface LocalPortForwardResult {
  sessionId: string
  localPort: number
  status: string             // "ACTIVE" or "ERROR"
  message?: string
}

export type PortForwardMode = 'embedded' | 'remote'
export type RemotePortForwardState = 'pending-helper' | 'attached' | 'closing' | 'closed'

/** Unified CreatePortForward result; the JWT exists only in the remote branch. */
export type PortForwardCreateResult = {
  sessionId: string
  mode: 'embedded'
  localPort: number
  status: string
  message?: string
} | {
  sessionId: string
  mode: 'remote'
  localPort: number
  token: string
  serverAddress: string
  expiresIn: number
}

/** Port forward session info from backend */
export interface PortForwardSessionInfo {
  sessionId: string
  clusterName: string
  namespace: string
  targetType: string         // "pod" or "service"
  targetName: string
  localPort: number
  podPort: number
  mode: string               // "embedded" or "remote"
  remoteState?: RemotePortForwardState
  createdAt?: Date
  healthStatus: string       // "healthy", "unhealthy", "degraded", "unknown"
  lastHealthCheck?: Date
  lastHealthy?: Date
  healthError?: string
}

/** Port forward session with local port health check */
export interface PortForwardSessionHealth {
  sessionInfo: PortForwardSessionInfo
  localPortReachable: boolean
}

/** Result of CloseSession */
export interface CloseSessionResult {
  success: boolean
  message?: string
}

// ============================================================
// File Browser Types (ActionService - File Operations)
// ============================================================

/** Context for file operations - identifies target container */
export interface FileContext {
  clusterId: string
  namespace: string
  podName: string
  container: string
}

/** File entry from ls -la output (size in bytes) */
export interface FileEntry {
  name: string
  type: 'file' | 'directory' | 'symlink'
  size: number
  permissions: string
  owner: string
  group: string
  modified: string
  linkTarget?: string // For symlinks: path they point to (e.g., '/tmp/target')
}

/** Download progress event */
export interface DownloadProgress {
  sessionId: string
  fileName: string
  bytesReceived: number
  totalBytes: number
  isComplete: boolean
}

/** Upload progress event */
export interface UploadProgress {
  fileName: string
  bytesUploaded: number
  totalBytes: number
  chunksUploaded: number
  totalChunks: number
  isComplete: boolean
  isFinalizing?: boolean // true while last chunk RPC is in-flight (Scout writes file to pod)
}

/**
 * Result returned by downloadFile() — describes how the file was saved.
 * The `method` field lets the store show appropriate UI feedback.
 */
export interface DownloadResult {
  /**
   * 'direct'       — Wails: Go wrote directly to ~/Downloads/
   * 'stream-saver' — Web: piped through StreamSaver.js Service Worker
   * 'blob'         — Web: accumulated in BlobSink (Safari/fallback)
   */
  method: 'direct' | 'stream-saver' | 'blob'
  /** Full path to saved file — populated only for method === 'direct' */
  path?: string
  /** Total bytes written */
  totalBytes: number
}
