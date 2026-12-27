/**
 * grpcWeb-mappers-core.ts — Core proto-to-frontend type transformations.
 * Cluster, Resource, and Discovery mappers.
 * All functions are stateless — they only transform data between proto and frontend types.
 *
 * The WatchClusters stream mapper (mapClusterUpdate) is also the gRPC-Web
 * transport's only filter on that stream, so it may DROP an update.
 * The parity it owes the Wails transport (desktop/backend/clusters.go
 * WatchClusters) is in the resulting cluster state, not in what reaches the
 * store. Wails drops an event without a cluster at its nil-Cluster guard, but
 * forwards an unknown Action that carries one as a numeric string ("5"),
 * which the store's switch has no case for and ignores. Here both are dropped
 * before the callback, as scout's contract on ClusterUpdate.Action
 * (cluster_pb.ts) asks for an unknown Action; the one visible difference is
 * that the forwarded event still resets the store's liveness timer. Turning
 * either into an ADDED of an empty record left a nameless, permanent tile in
 * the cluster switcher.
 */

import { timestampDate, type Timestamp } from '@bufbuild/protobuf/wkt'

// Proto types
import type { ClusterInfo as ProtoClusterInfo } from '@/gen/scout/v1/common_pb.js'
import type {
  ClusterUpdate,
  ValidationProgress as ProtoValidationProgress,
} from '@/gen/scout/v1/cluster_pb.js'
import type { ResourceUpdate } from '@/gen/scout/v1/watch_pb.js'
import type { BatchPodMetrics } from '@/gen/scout/v1/types_pb.js'
import type { ApiDiscoverySnapshot as ProtoApiSnapshot, PrinterColumn } from '@/gen/scout/v1/discovery_pb.js'

// Frontend types
import type {
  TunnelReplicas,
  ClusterInfo,
  ClusterPhase,
  ClusterProvider,
  ClusterStatus,
  ClusterStatusReason,
  ClusterAction,
  ClusterChangeType,
  ClusterEvent,
  ValidationPassKind,
  ValidationProgress,
  ResourceEventType,
  SubscriptionStatusType,
  SubscriptionScopeType,
} from './types-core'

// ============================================================
// Core Mappers (Cluster, Resource)
// ============================================================

// The Wails transport has no mapper of its own: backend/clusters.go
// buildClusterInfo shapes the same record in Go, and every default branch
// below is the one taken there too (parity, pinned by clusters_test.go).
export function mapClusterInfo(proto: ProtoClusterInfo): ClusterInfo {
  return {
    name: proto.name,
    server: proto.server,
    context: proto.context,
    id: proto.id || undefined, // empty from an older scout
    provider: mapClusterProvider(proto.provider),
    phase: mapClusterPhase(proto.phase),
    namespace: proto.namespace || undefined,
    status: mapClusterStatus(proto.status),
    version: proto.version || undefined,
    errorMessage: proto.errorMessage || undefined,
    reason: mapClusterStatusReason(proto.reason),
    lastCheck: optionalTimestampMillis(proto.lastCheck),
    tunnelReplicas: mapTunnelReplicas(proto.tunnelReplicas),
  }
}

/**
 * A partial loss of the serving replicas holding a remote cluster's connection.
 * Absent stays absent: Scout sends the message only for an ACTIVE cluster while
 * it misses some replica. A full set or no expected replica is dropped here
 * too, so the field always means a partial loss whatever Scout sent.
 */
export function mapTunnelReplicas(replicas: { expected: number; connected: number } | undefined): TunnelReplicas | undefined {
  if (!replicas || replicas.expected <= 0 || replicas.connected >= replicas.expected) return undefined
  return { expected: replicas.expected, connected: replicas.connected }
}

/**
 * Unix ms of an optional proto timestamp. Unset and the zero instant both mean
 * "absent" (for lastCheck: never checked), so neither renders as 1970.
 */
export function optionalTimestampMillis(timestamp: Timestamp | undefined): number | undefined {
  if (!timestamp) return undefined
  const ms = timestampDate(timestamp).getTime()
  return ms > 0 ? ms : undefined
}

// 2 → CLUSTER_PROVIDER_REMOTE; 0 (an older scout, whose list held kubeconfig clusters only)
// and any value newer than this client → DIRECT, the proto's compatibility
// value: the record is treated the way an older client treats it.
// Exported for an extension's adapters (the visibility rows).
export function mapClusterProvider(provider: number): ClusterProvider {
  switch (provider) {
    case 2:
      return 'CLUSTER_PROVIDER_REMOTE'
    default:
      return 'CLUSTER_PROVIDER_DIRECT'
  }
}

// Unknown → UNSPECIFIED, which is also what every direct cluster carries.
// Exported for an extension's adapters (its registration view).
export function mapClusterPhase(phase: number): ClusterPhase {
  switch (phase) {
    case 1:
      return 'CLUSTER_PHASE_PENDING'
    case 2:
      return 'CLUSTER_PHASE_ACTIVE'
    case 3:
      return 'CLUSTER_PHASE_REVOKED'
    case 4:
      return 'CLUSTER_PHASE_ERROR'
    default:
      return 'CLUSTER_PHASE_UNSPECIFIED'
  }
}

// Mirror of mapClusterStatus. 1 → NEEDS_AUTH, 2..8 → the remote clusters'
// health reasons; 0/other → UNSPECIFIED. The default branch is the
// auto-clear base: re-heal sets reason=UNSPECIFIED Scout-side, any
// unknown number normalises to UNSPECIFIED ⇒ needsAuth false.
const REMOTE_HEALTH_REASONS: readonly ClusterStatusReason[] = [
  'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE',   // 2
  'CLUSTER_STATUS_REASON_GATEWAY_UNAVAILABLE',  // 3
  'CLUSTER_STATUS_REASON_API_UNAVAILABLE',      // 4
  'CLUSTER_STATUS_REASON_AUTH_REJECTED',        // 5
  'CLUSTER_STATUS_REASON_RBAC_MISSING',         // 6
  'CLUSTER_STATUS_REASON_ACCESS_REVOKED',       // 7
  'CLUSTER_STATUS_REASON_ACCESS_UNAVAILABLE',   // 8
]

function mapClusterStatusReason(reason: number): ClusterStatusReason {
  if (reason === 1) return 'CLUSTER_STATUS_REASON_NEEDS_AUTH'
  return REMOTE_HEALTH_REASONS[reason - 2] ?? 'CLUSTER_STATUS_REASON_UNSPECIFIED'
}

// Unknown → UNKNOWN; Go's clusterStatusString does the same on the
// Wails transport. Exported for an extension's adapters (its
// ProbeCluster result).
export function mapClusterStatus(status: number): ClusterStatus {
  switch (status) {
    case 1:
      return 'CLUSTER_STATUS_HEALTHY'
    case 2:
      return 'CLUSTER_STATUS_UNHEALTHY'
    case 3:
      // CLUSTER_STATUS_UNVERIFIED — exec-auth cluster, probe deferred on Desktop
      // Server builds never emit this value (Scout's
      // compile-time DeferExecAuthProbe flag is OFF) so this case is unreachable
      // on those deployments — universal frontend code, gating happens Scout-side.
      return 'CLUSTER_STATUS_UNVERIFIED'
    case 4:
      // Remote cluster, recoverable failure.
      return 'CLUSTER_STATUS_DEGRADED'
    default:
      return 'CLUSTER_STATUS_UNKNOWN'
  }
}

/**
 * Placeholder `cluster` for the Actions that carry none (HEARTBEAT,
 * VALIDATION_PROGRESS) — ClusterEvent.cluster is not optional, and the Wails
 * transport hands the store Go's zero-value ClusterInfo in the same spot.
 *
 * One shared frozen instance is safe because of where it can end up: the
 * store's HEARTBEAT and VALIDATION_PROGRESS branches return before any write
 * to state, so this object is never stored and never mutated. The only read
 * of it is the DEV debug report (`event.cluster?.context`), which sees ''.
 * Handing it to an ADDED/MODIFIED/REMOVED event would recreate a phantom nameless tile; those
 * are dropped instead when their cluster is missing.
 */
const EMPTY_CLUSTER: Readonly<ClusterInfo> = Object.freeze({
  name: '',
  server: '',
  context: '',
  status: 'CLUSTER_STATUS_UNKNOWN',
})

/**
 * Map one WatchClusters update, or return null when the update must not reach
 * the store. Null is returned for:
 *   - an Action this client does not know (see mapClusterAction);
 *   - ADDED / MODIFIED / REMOVED without `cluster` — mirror of the nil-Cluster
 *     guard in backend/clusters.go; an empty record would become a phantom
 *     cluster keyed by context '';
 *   - VALIDATION_PROGRESS without `progress` — a scout-side contract break,
 *     dropped like the defensive branch in backend/clusters.go rather than
 *     forwarded as zeroes that would read as a real, empty pass.
 *
 * `changeType` is set only on cluster-bearing events, as on the Wails
 * transport, where Go omits it for HEARTBEAT and VALIDATION_PROGRESS.
 */
export function mapClusterUpdate(update: ClusterUpdate): ClusterEvent | null {
  const action = mapClusterAction(update.action)
  switch (action) {
    case null:
      return null
    case 'HEARTBEAT':
      return { action, cluster: EMPTY_CLUSTER }
    case 'VALIDATION_PROGRESS':
      if (!update.progress) return null
      return {
        action,
        cluster: EMPTY_CLUSTER,
        progress: mapValidationProgress(update.progress),
      }
    case 'ADDED':
    case 'MODIFIED':
    case 'REMOVED':
      if (!update.cluster) return null
      return {
        action,
        cluster: mapClusterInfoFromUpdate(update.cluster),
        changeType: mapClusterChangeType(update.changeType),
      }
  }
}

/**
 * Field-by-field on purpose, like buildValidationProgress on the Wails
 * transport: a new proto field reaches the store only once it is added here
 * (a field missing on one side is enough).
 */
function mapValidationProgress(p: ProtoValidationProgress): ValidationProgress {
  return {
    done: p.done,
    total: p.total,
    kind: mapValidationPassKind(p.kind),
    finished: p.finished,
    skipped: p.skipped,
  }
}

// The full proto value name, as `p.GetKind().String()` yields on the Wails
// transport and as the store's kind filter compares. The generated TS enum
// keeps only the short member names (INITIAL…), hence the explicit switch.
// An unknown kind becomes UNSPECIFIED: the store then treats it like PERIODIC
// (skip count taken, no spinner), which is the same outcome Go's "7" gets.
function mapValidationPassKind(kind: number): ValidationPassKind {
  switch (kind) {
    case 1:
      return 'VALIDATION_PASS_KIND_INITIAL'
    case 2:
      return 'VALIDATION_PASS_KIND_PERIODIC'
    case 3:
      return 'VALIDATION_PASS_KIND_FORCED'
    default:
      return 'VALIDATION_PASS_KIND_UNSPECIFIED'
  }
}

function mapClusterInfoFromUpdate(cluster: {
  name?: string
  server?: string
  context?: string
  id?: string
  provider?: number
  phase?: number
  namespace?: string
  status?: number
  version?: string
  errorMessage?: string
  reason?: number
  lastCheck?: Timestamp
  tunnelReplicas?: { expected: number; connected: number }
}): ClusterInfo {
  return {
    name: cluster.name ?? '',
    server: cluster.server ?? '',
    context: cluster.context ?? '',
    id: cluster.id || undefined,
    provider: mapClusterProvider(cluster.provider ?? 0),
    phase: mapClusterPhase(cluster.phase ?? 0),
    namespace: cluster.namespace || undefined,
    status: mapClusterStatus(cluster.status ?? 0),
    version: cluster.version || undefined,
    errorMessage: cluster.errorMessage || undefined,
    reason: mapClusterStatusReason(cluster.reason ?? 0),
    lastCheck: optionalTimestampMillis(cluster.lastCheck),
    tunnelReplicas: mapTunnelReplicas(cluster.tunnelReplicas),
  }
}

// null for any value past the known enum: scout adds Actions additively
// (VALIDATION_PROGRESS arrived this way), and a client older than scout has to
// ignore what it cannot interpret. Defaulting to ADDED would create a nameless phantom tile.
function mapClusterAction(action: number): ClusterAction | null {
  switch (action) {
    case 0:
      return 'ADDED'
    case 1:
      return 'MODIFIED'
    case 2:
      return 'REMOVED'
    case 3:
      return 'HEARTBEAT'
    case 4:
      return 'VALIDATION_PROGRESS'
    default:
      return null
  }
}

function mapClusterChangeType(changeType: number): ClusterChangeType {
  switch (changeType) {
    case 1:
      return 'STATUS_ONLY'
    case 2:
      return 'METADATA'
    case 3:
      return 'CONFIGURATION'
    default:
      return 'UNSPECIFIED'
  }
}

export function mapResourceEvent(
  clusterId: string,
  resourceType: string,
  event: ResourceUpdate
): {
  clusterId: string
  eventType: ResourceEventType
  resourceType: string
  object?: Record<string, unknown>
  resourceUid?: string
  resourceName?: string
  resourceNamespace?: string
  cells?: string[]
  tableDefinition?: { columns: { name: string; type: string; format: string; description: string; priority: number }[] }
  errorInfo?: { code: string; message: string; isRetryable: boolean }
  metrics?: { cpuUsage?: string; memoryUsage?: string; containers?: { name: string; cpu?: string; memory?: string }[] }
  structuredData?: Record<string, unknown>
  creationTimestamp?: string
  subscriptionStatus?: SubscriptionStatusType
  subscriptionScope?: SubscriptionScopeType
  scopeNamespaces?: string[]
  scopeTruncated?: boolean
} {
  const eventType = mapResourceEventType(event.eventType)
  const subscriptionScope = mapSubscriptionScope(event.metadata?.scope)

  return {
    clusterId,
    eventType,
    resourceType,
    object: event.object ? (event.object as Record<string, unknown>) : undefined,
    resourceUid: event.resourceUid || undefined,
    resourceName: event.resourceName || undefined,
    resourceNamespace: event.resourceNamespace || undefined,
    cells: event.cells.length > 0 ? [...event.cells] : undefined,
    tableDefinition: event.tableDefinition
      ? {
          columns: event.tableDefinition.columns.map((c: PrinterColumn) => ({
            name: c.name,
            type: c.type,
            format: c.format,
            description: c.description,
            priority: c.priority,
          })),
        }
      : undefined,
    // Map errorInfo for ERROR events from Scout
    errorInfo: event.errorInfo
      ? {
          code: mapErrorCode(event.errorInfo.code),
          message: event.errorInfo.message || 'Unknown error',
          isRetryable: event.errorInfo.isRetryable ?? false,
        }
      : undefined,
    // Map usageMetrics for METRICS_UPDATE events
    metrics: event.usageMetrics
      ? {
          cpuUsage: event.usageMetrics.cpuTotal || undefined,
          memoryUsage: event.usageMetrics.memoryTotal || undefined,
          containers: event.usageMetrics.containers.length > 0
            ? event.usageMetrics.containers.map(c => ({
                name: c.name,
                cpu: c.cpu || undefined,
                memory: c.memory || undefined,
              }))
            : undefined,
        }
      : undefined,
    // Structured Data Extension (table-only mode)
    // Uses JSON bytes when preferJsonEncoding=true (avoids Envoy Struct issues)
    structuredData: parseStructuredData(event),
    creationTimestamp: event.creationTimestamp
      ? timestampDate(event.creationTimestamp).toISOString()
      : undefined,
    // Subscription metadata (STATE_UPDATE events)
    subscriptionStatus: event.metadata?.status !== undefined
      ? mapSubscriptionStatus(event.metadata.status)
      : undefined,
    // Source of an all-namespaces subscription
    subscriptionScope,
    scopeNamespaces: subscriptionScope === 'NAMESPACES' ? [...(event.metadata?.scopeNamespaces ?? [])] : undefined,
    scopeTruncated: subscriptionScope === 'NAMESPACES' ? (event.metadata?.scopeTruncated ?? false) : undefined,
  }
}

/**
 * Parse structured data from gRPC-Web response.
 * Prefers JSON bytes (field 29) when available, falls back to Struct (field 27).
 */
function parseStructuredData(event: ResourceUpdate): Record<string, unknown> | undefined {
  // Prefer JSON bytes (gRPC-Web path with preferJsonEncoding=true)
  if (event.structuredDataJson && event.structuredDataJson.length > 0) {
    try {
      return JSON.parse(new TextDecoder().decode(event.structuredDataJson))
    } catch (e) {
      console.error('[GrpcWebAdapter] Failed to parse structuredDataJson:', e)
    }
  }
  // Fallback to Struct (default path)
  return event.structuredData as Record<string, unknown> | undefined
}

/**
 * mapResourceEvents expands a single ResourceUpdate into one or more frontend events.
 * When batch_metrics is populated, returns N events (one per pod).
 * Otherwise delegates to mapResourceEvent for legacy single-event path.
 */
export function mapResourceEvents(
  clusterId: string,
  resourceType: string,
  event: ResourceUpdate
): ReturnType<typeof mapResourceEvent>[] {
  // Fast path: batch metrics present
  if (event.batchMetrics && event.batchMetrics.length > 0) {
    return event.batchMetrics.map((bm: BatchPodMetrics) => ({
      clusterId,
      eventType: mapResourceEventType(event.eventType) as ResourceEventType,
      resourceType,
      resourceUid: bm.resourceUid || undefined,
      resourceName: bm.resourceName || undefined,
      resourceNamespace: bm.resourceNamespace || undefined,
      metrics: bm.usageMetrics
        ? {
            cpuUsage: bm.usageMetrics.cpuTotal || undefined,
            memoryUsage: bm.usageMetrics.memoryTotal || undefined,
            containers: bm.usageMetrics.containers.length > 0
              ? bm.usageMetrics.containers.map(c => ({
                  name: c.name,
                  cpu: c.cpu || undefined,
                  memory: c.memory || undefined,
                }))
              : undefined,
          }
        : undefined,
      // Subscription metadata (same for all events in batch)
      subscriptionStatus: event.metadata?.status !== undefined
        ? mapSubscriptionStatus(event.metadata.status)
        : undefined,
    }))
  }

  // Legacy path: single event with usage_metrics (field 20)
  return [mapResourceEvent(clusterId, resourceType, event)]
}

export function mapResourceEventType(eventType: number): ResourceEventType {
  // Proto enum: scout.v1.ResourceUpdate.EventType
  const types: ResourceEventType[] = [
    'ADDED',              // 0
    'MODIFIED',           // 1
    'DELETED',            // 2
    'BULK_SYNC_START',    // 3
    'BULK_SYNC_END',      // 4
    'STATE_UPDATE',       // 5
    'HEARTBEAT',          // 6
    'ERROR',              // 7
    'SUBSCRIPTION_CLOSED', // 8
    'METRICS_UPDATE',     // 9
    'METRICS_DEGRADED',   // 10
    'METRICS_RESTORED',   // 11
    'RECONNECTED',        // 12
    'TABLE_DEFINITION',   // 13
  ]
  return types[eventType] ?? 'ERROR'
}

function mapSubscriptionStatus(status: number): SubscriptionStatusType {
  // Proto enum: scout.v1.SubscriptionStatus
  const statuses: SubscriptionStatusType[] = [
    'SUBSCRIPTION_INITIALIZING',   // 0
    'SUBSCRIPTION_SYNCHRONIZING',  // 1
    'SUBSCRIPTION_LIVE',           // 2
    'SUBSCRIPTION_DISCONNECTED',   // 3
  ]
  return statuses[status] ?? 'SUBSCRIPTION_INITIALIZING'
}

/**
 * Proto enum scout.v1.SubscriptionScope → frontend name;
 * undefined for UNSPECIFIED (a namespaced request) and unknown values.
 */
export function mapSubscriptionScope(scope: number | undefined): SubscriptionScopeType | undefined {
  if (scope === 1) return 'CLUSTER'
  if (scope === 2) return 'NAMESPACES'
  return undefined
}

function mapErrorCode(code: number): string {
  // Proto enum: scout.v1.ErrorInfo.ErrorCode
  const codes = [
    'UNKNOWN',              // 0
    'CLUSTER_UNREACHABLE',  // 1
    'AUTHENTICATION_FAILED', // 2
    'PERMISSION_DENIED',    // 3
    'RESOURCE_NOT_FOUND',   // 4
    'WATCH_EXPIRED',        // 5
    'API_SERVER_ERROR',     // 6
    'RATE_LIMITED',         // 7
  ]
  return codes[code] ?? 'UNKNOWN'
}

// ============================================================
// Discovery Mappers
// ============================================================

export function mapApiDiscoverySnapshot(snapshot: ProtoApiSnapshot): {
  clusterId: string
  resources: {
    group: string
    version: string
    kind: string
    name: string
    namespaced: boolean
    verbs: string[]
    shortNames?: string[]
    categories?: string[]
  }[]
  updatedAt?: string
  resourceCount: number
  isHeartbeat?: boolean
} {
  return {
    clusterId: snapshot.clusterId,
    resources: snapshot.resources.map((r) => ({
      group: r.group,
      version: r.version,
      kind: r.kind,
      name: r.name,
      namespaced: r.namespaced,
      verbs: [...r.verbs],
      shortNames: r.shortNames.length > 0 ? [...r.shortNames] : undefined,
      categories: r.categories.length > 0 ? [...r.categories] : undefined,
    })),
    updatedAt: snapshot.updatedAt ? timestampDate(snapshot.updatedAt).toISOString() : undefined,
    resourceCount: snapshot.resourceCount,
    isHeartbeat: snapshot.isHeartbeat || undefined,
  }
}
