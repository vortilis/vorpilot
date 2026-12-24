/**
 * types-sessions.ts — Session, streaming, and query types for Scout client adapters.
 * Logs, events, exec sessions, topology, and permissions types.
 */

// ============================================================
// ObservabilityService - Logs Types
// ============================================================

// Log event types (matches proto LogEntry.EventType enum 0-6)
export type LogEventType =
  | 'LOG'                 // 0: Normal log line
  | 'ERROR'               // 1: Streaming error (temporary)
  | 'RECONNECTED'         // 2: Stream restored
  | 'CLOSED'              // 3: Stream closed permanently
  | 'POD_ADDED'           // 4: Pod added (controller logs)
  | 'POD_REMOVED'         // 5: Pod removed (controller logs)
  | 'CONTROLLER_DELETED'  // 6: Controller deleted (reserved)

// Error codes for log streaming (matches proto ErrorCode enum)
export type LogErrorCode =
  // Metrics errors (1-2)
  | 'METRICS_UNAVAILABLE'       // 1: Metrics-server unavailable
  | 'METRICS_API_ERROR'         // 2: Metrics API error
  // Cluster errors (3-5)
  | 'CLUSTER_UNAVAILABLE'       // 3: Cluster unavailable
  | 'AUTHENTICATION_FAILED'     // 4: Authentication error
  | 'PERMISSION_DENIED'         // 5: Insufficient permissions
  // Log streaming errors (6-12)
  | 'POD_NOT_FOUND'             // 6: Pod doesn't exist
  | 'POD_DELETED'               // 7: Pod was deleted
  | 'CONTAINER_NOT_FOUND'       // 8: Container not found
  | 'CONTAINER_TERMINATED'      // 9: Container terminated
  | 'CONTAINER_WAITING'         // 10: Container in Waiting state
  | 'STREAM_INTERRUPTED'        // 11: Network/IO error
  | 'TIMEOUT'                   // 12: Reconnect timeout exceeded
  // Events API errors (13-15)
  | 'WATCH_CLOSED'              // 13: Watch closed
  | 'RESOURCE_VERSION_TOO_OLD'  // 14: 410 Gone
  | 'API_ERROR'                 // 15: Generic K8s API error

export interface PodLogsRequest {
  clusterId: string
  namespace: string
  podName: string
  containerName?: string        // empty = all containers
  tailLines?: number            // default: 100
  follow?: boolean              // default: true
  timestamps?: boolean          // default: true
  previous?: boolean            // legacy proto field 7 — DO NOT co-set with includePrevious
  includePrevious?: boolean     // smart previous-instance dump (proto field 9)
  sinceSeconds?: number         // logs from last N seconds
  sinceTime?: string            // ISO timestamp
  limitBytes?: number           // 0 = no limit
  timeoutSeconds?: number       // 0 = no timeout
}

export interface ControllerLogsRequest {
  clusterId: string
  namespace: string
  controllerType: string        // Deployment, StatefulSet, DaemonSet, Job, etc.
  controllerName: string
  tailLines?: number
  follow?: boolean
  timestamps?: boolean
  podNameFilter?: string        // filter for pod names (single pod or regex)
  containerFilter?: string      // filter for container names
  includeTerminated?: boolean   // include terminated pod logs
  includePrevious?: boolean     // smart previous-instance dump (proto field 9)
  maxPods?: number              // 0 = no limit, default: 50
  sinceSeconds?: number
  sinceTime?: string            // ISO timestamp
  timeoutSeconds?: number       // 0 = no timeout
}

// Pod lifecycle info for POD_ADDED/POD_REMOVED events
export interface PodLifecycleInfo {
  podName: string
  reason: string                // "ScaleUp", "RollingUpdate", "Deleted", "Crashed"
  totalPods: number
  timestamp?: string
}

export interface LogEntry {
  timestamp?: string
  message: string
  containerName?: string
  podName?: string
  namespace?: string
  stream?: 'stdout' | 'stderr'  // proto: string "stdout"/"stderr"
  eventType?: LogEventType      // LOG, ERROR, RECONNECTED, etc.
  errorMessage?: string         // for ERROR/CLOSED events
  errorCode?: LogErrorCode      // classified error
  transportError?: boolean      // adapter-level RPC failure, not a child log event
  nodeName?: string             // node where pod runs
  podPhase?: string             // pod phase at log time
  streamClosed?: boolean        // true if stream from this container closed
  reconnectAttempt?: number     // reconnect attempt number
  fromPrevious?: boolean        // this line is from a crashed/previous instance (proto field 16)
  linesMissed?: number          // approx lines missed (optional)
  podLifecycle?: PodLifecycleInfo // for POD_ADDED/POD_REMOVED events
  gap?: boolean                 // client-made line: a reopened stream skipped what is before it (useResourceLogs)
}

export type LogEntryCallback = (entry: LogEntry) => void
export type LogStreamEndCallback = (reason: 'error' | 'closed') => void

// ============================================================
// ObservabilityService - Events Types
// ============================================================

export interface ResourceEventsRequest {
  clusterId: string
  namespace: string
  resourceType: string
  resourceName: string
}

export interface ControllerEventsRequest {
  clusterId: string
  namespace: string
  controllerType: string
  controllerName: string
}

export interface NamespaceEventsRequest {
  clusterId: string
  namespace: string
  types?: string[]
  sinceMinutes?: number  // 0 or undefined = no limit, >0 = last N minutes
}

export interface EventEntry {
  streamEventType?: 'EVENT' | 'ERROR' | 'RECONNECTED' | 'UNSPECIFIED'
  uid?: string         // K8s metadata.uid — primary dedup key when present
  name?: string        // K8s metadata.name of the Event resource (not involvedObject.name)
  type: string
  reason: string
  message: string
  eventTime?: string   // K8s Events v1 API primary timestamp (RFC3339 ISO string)
  firstTimestamp?: string
  lastTimestamp?: string
  count: number
  source?: string
  involvedObjectKind?: string
  involvedObjectName?: string
  involvedObjectNamespace?: string
}

export type EventEntryCallback = (entry: EventEntry) => void

/** Callback for stream end notification (error or server-closed). */
export type EventStreamEndCallback = (reason: 'error' | 'closed') => void

// ============================================================
// SessionService - Exec Types (container exec via Scout API)
// ============================================================

/** Protocol for exec connection (KEP-4006 websocket/spdy) */
export type SessionProtocol = 'AUTO' | 'WEBSOCKET' | 'SPDY'

/** Reason for exec session exit; SESSION_CLOSED: Scout closed it, the message says why */
export type ExitReason =
  | 'NORMAL'
  | 'SIGNAL'
  | 'OOM'
  | 'CONTAINER_CRASHED'
  | 'POD_DELETED'
  | 'CONNECTION_LOST'
  | 'SESSION_CLOSED'

/** Exec session connection status */
export type SessionStatus =
  | 'STARTING'
  | 'RUNNING'
  | 'TERMINATED'
  | 'LOST'

/** Error codes for exec session failures (from observability.proto) */
export type ExecErrorCode =
  | 'CLUSTER_UNAVAILABLE'
  | 'AUTHENTICATION_FAILED'
  | 'PERMISSION_DENIED'
  | 'POD_NOT_FOUND'
  | 'POD_DELETED'
  | 'CONTAINER_NOT_FOUND'
  | 'CONTAINER_TERMINATED'
  | 'CONTAINER_WAITING'
  | 'STREAM_INTERRUPTED'
  | 'TIMEOUT'
  | 'API_ERROR'

/** Terminal dimensions */
export interface TerminalSize {
  rows: number
  cols: number
}

/** Request to create exec session */
export interface ExecSessionRequest {
  clusterId: string
  namespace: string
  podName: string
  container?: string              // optional, defaults to first container
  command: string[]               // e.g., ["/bin/sh"] or ["/bin/bash"]
  tty?: boolean                   // default: true
  initialSize?: TerminalSize
  protocol?: SessionProtocol      // default: AUTO
}

/** Response from CreateExecSession */
export interface ExecSessionResponse {
  sessionId: string
  status: 'READY' | 'ERROR'
  message?: string
}

/** Request to send input to exec session */
export interface SendExecInputRequest {
  sessionId: string
  data?: Uint8Array               // keystroke data (binary)
  resize?: TerminalSize           // terminal resize event
  signal?: 'SIGINT' | 'SIGTERM' | 'SIGKILL'  // control signal
  // End of the command's input (sessions without a TTY): the command
  // reads EOF, output and the exit event keep flowing. A 0x04 byte is plain
  // data without a TTY.
  closeStdin?: boolean
}

/** Exit event details */
export interface ExitEvent {
  exitCode: number
  signal?: string                 // signal name if killed by signal
  reason: ExitReason
  message?: string
}

/** Error event details */
export interface ExecErrorEvent {
  errorCode: ExecErrorCode
  message: string
  recoverable: boolean
}

/** Session state change event */
export interface SessionStateEvent {
  status: SessionStatus
  message?: string
}

/**
 * Exec output event (server-streaming)
 * Only one field is set per event (oneof pattern)
 */
export interface ExecOutput {
  stdout?: Uint8Array             // stdout data (binary)
  stderr?: Uint8Array             // stderr data (binary)
  exit?: ExitEvent                // process exited
  error?: ExecErrorEvent          // session error
  state?: SessionStateEvent       // state change
  timestamp?: string              // ISO timestamp
}

/** Callback for exec output events.
 * May be async — watchExecOutput awaits it to preserve backpressure.
 * Existing sync callbacks returning void are safe (await undefined is a no-op).
 */
export type ExecOutputCallback = (output: ExecOutput) => void | Promise<void>

// ============================================================
// Topology Types (DiscoveryService.GetTopology)
// ============================================================

/** Visual grouping categories for topology nodes */
export type TopologyNodeGroup =
  | 'UNSPECIFIED'
  | 'WORKLOAD'   // Deployment, StatefulSet, DaemonSet, ReplicaSet, Pod, Job, CronJob
  | 'NETWORK'    // Service, Ingress, IngressClass, NetworkPolicy
  | 'CONFIG'     // ConfigMap, Secret
  | 'STORAGE'    // PVC, PV, StorageClass
  | 'IDENTITY'   // ServiceAccount, Role, ClusterRole, RoleBinding, ClusterRoleBinding
  | 'SCALING'    // HPA, PDB
  | 'EXTERNAL'          // External endpoints (LoadBalancer, managed)
  | 'EXTERNAL_MANUAL'   // External endpoints (Manual/Headless)

/** Health status of a topology node */
export type TopologyNodeStatus =
  | 'UNSPECIFIED'
  | 'HEALTHY'    // All good
  | 'WARNING'    // Degraded but functioning
  | 'ERROR'      // Not functioning
  | 'UNKNOWN'    // Cannot determine status

/** Types of relationships between resources */
export type TopologyRelation =
  | 'UNSPECIFIED'
  | 'OWNS'          // ownerReference (Deployment → RS → Pod)
  | 'SELECTS'       // label selector (Service → Pod)
  | 'USES_CONFIG'   // mounts/references (Pod → ConfigMap/Secret)
  | 'USES_STORAGE'  // PVC mount (Pod → PVC)
  | 'USES_IDENTITY' // serviceAccountName (Pod → SA)
  | 'BINDS'         // roleRef (RoleBinding → Role)
  | 'ROUTES'        // backend (Ingress → Service)
  | 'SCALES'        // scaleTargetRef (HPA → Deployment)
  | 'PROTECTS'      // selector (PDB → Deployment)
  | 'ISOLATES'      // podSelector (NetworkPolicy → Pod)
  | 'GRANTS'        // subjects (RoleBinding → SA)

/** Visual style hints for edges */
export type TopologyEdgeStyle =
  | 'UNSPECIFIED'
  | 'SOLID'    // Hard dependency (owner reference, binding)
  | 'DASHED'   // Soft dependency (selector)
  | 'BLOCKED'  // Blocked by NetworkPolicy (red)

/** Error codes for partial failures */
export type TopologyErrorCode =
  | 'UNSPECIFIED'
  | 'NOT_FOUND'  // 404 - resource doesn't exist
  | 'FORBIDDEN'  // 403 - no permission to read
  | 'TIMEOUT'    // Request timeout
  | 'API_ERROR'  // 5xx from K8s API

/** A node in the topology graph representing a K8s resource */
export interface TopologyNode {
  id: string           // Unique: "Kind/namespace/name" or "Kind//name"
  kind: string         // Resource kind singular: "Deployment", "Service"
  name: string         // Resource name
  namespace: string    // Namespace (empty for cluster-scoped)
  apiGroup: string     // API group: "apps", "batch", "" for core
  apiVersion: string   // API version: "v1", "v1beta1"
  group: TopologyNodeGroup
  status: TopologyNodeStatus
  summary: Record<string, string>  // Quick info: "replicas"="3/3"
}

/** An edge representing a relationship between nodes */
export interface TopologyEdge {
  id: string
  source: string       // Source node ID
  target: string       // Target node ID
  relation: TopologyRelation
  style: TopologyEdgeStyle
  isBlocked: boolean   // True if NetworkPolicy blocks this connection
}

/** The topology graph structure */
export interface TopologyGraph {
  rootId: string       // ID of the root node (entry point)
  nodes: TopologyNode[]
  edges: TopologyEdge[]
}

/** Partial error during graph building */
export interface TopologyError {
  resourceId: string   // Resource that caused the error
  message: string
  code: TopologyErrorCode
}

/** Options for controlling graph building behavior */
export interface TopologyOptions {
  maxDepth?: number              // Max traversal depth (default: 2, max: 5)
  includePods?: boolean          // Include individual pods (default: false)
  includeRbac?: boolean          // Include RBAC chain (default: true)
  includeNetwork?: boolean       // Include network relations (default: true)
  includeStorage?: boolean       // Include storage (default: true)
  includeConfig?: boolean        // Include config (default: true)
  includeScaling?: boolean       // Include scaling (default: true)
  checkNetworkPolicies?: boolean // Check NetworkPolicy blocks (default: false)
  timeoutSeconds?: number        // Max execution time (default: 30)
  maxNodes?: number              // Max nodes in graph (default: 100)
}

/** Request for resource topology graph */
export interface GetTopologyRequest {
  clusterId: string
  namespace: string
  resourceType: string  // Plural form: "deployments", "services"
  name: string
  options?: TopologyOptions
}

/** Response with topology graph */
export interface GetTopologyResponse {
  graph: TopologyGraph | null
  errors: TopologyError[]
}

// ============================================================
// Permissions Report Types
// ============================================================

/** Single permission rule from SelfSubjectRulesReview */
export interface ResourceRule {
  verbs: string[]         // ["get", "list", "watch", "*"]
  apiGroups: string[]     // ["", "apps", "networking.k8s.io"]
  resources: string[]     // ["pods", "deployments", "*"]
  resourceNames?: string[] // ["my-secret"] - optional restriction
}

/** Permission set for a scope (namespace or cluster) */
export interface PermissionSet {
  resourceRules: ResourceRule[]
  incomplete: boolean // true if K8s couldn't compute all rules
}

/** Response from GetAllPermissions - full report (auth.proto says more of each field) */
export interface AllPermissionsResponse {
  clusterScope: PermissionSet                // granted cluster-wide: holds in every namespace
  namespaces: Record<string, PermissionSet>  // ns_name -> permissions, the cluster-wide ones included
  namespaceCount: number                     // namespaces asked about
  uncheckedNamespaces: string[]              // of those, the ones that did not answer
  namespacesLimited: boolean                 // the user may not list namespaces: only known ones
  namespacesTruncated: boolean               // more of them than Scout evaluates
  namespacesProblem: string                  // why namespaces may be missing; "" = none
}

/** Response from GetPermissionsSummary - quick cluster-scope only */
export interface PermissionsSummaryResponse {
  clusterScope: PermissionSet
}

/** Request of CheckCreateAccess: may the caller create this type here? */
export interface CreateAccessRequest {
  clusterId: string
  /** API group, '' for core. */
  group: string
  /** Plural resource name, e.g. 'deployments'. */
  resource: string
  /** '' for cluster-scoped resources or a cluster-wide check. */
  namespace: string
}

/**
 * Answer of CheckCreateAccess. A thrown error means "unknown" (the authorizer
 * could not decide, or the hub predates the method) — callers must not treat
 * it as a denial.
 */
export interface CreateAccessResponse {
  allowed: boolean
  reason: string
}

// ============================================================
// Namespace Scope (Desktop)
// ============================================================

/**
 * What the user may do in an evaluated namespace. NO_ACCESS also covers a
 * namespace that does not exist when the user may not read namespaces (the
 * API server answers both with 403); UNKNOWN — the review did not answer.
 */
export type NamespaceAccessState = 'ACCESSIBLE' | 'NO_ACCESS' | 'NOT_FOUND' | 'UNKNOWN'

export interface NamespaceAccess {
  name: string
  state: NamespaceAccessState
  fromContext: boolean   // the kubeconfig context's namespace
  hinted: boolean        // added by the user (SetNamespaceScope)
}

/** The user's namespace scope in a cluster (AuthService Set/GetNamespaceScope) */
export interface NamespaceScope {
  limited: boolean             // may not list namespaces across the cluster
  contextNamespace: string     // Desktop only; empty on Server
  // Desktop: context namespace, hints, then (not limited) all by name.
  // Server: the namespaces bound to the user's groups.
  namespaces: NamespaceAccess[]
  truncated: boolean           // more candidates than Scout evaluates
  unlistedNoAccess: boolean    // a namespace not in `namespaces` gives the user nothing to read
  problem: string              // why the scope could not be built ('' when it was)
}
