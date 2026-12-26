/**
 * grpcWeb-mappers-sessions.ts — Session proto-to-frontend type transformations.
 * Log, Event, Exec, Topology, and Permissions mappers.
 * All functions are stateless — they only transform data between proto and frontend types.
 */

import { timestampDate } from '@bufbuild/protobuf/wkt'

// Proto types
import { EventEntry_StreamEventType, type LogEntry as ProtoLogEntry, type EventEntry as ProtoEventEntry } from '@/gen/scout/v1/observability_pb.js'
import {
  TopologyNodeGroup as ProtoTopologyNodeGroup,
  TopologyNodeStatus as ProtoTopologyNodeStatus,
  TopologyRelation as ProtoTopologyRelation,
  TopologyAccessState as ProtoTopologyAccessState,
  TopologyEdgeStyle as ProtoTopologyEdgeStyle,
  TopologyErrorCode as ProtoTopologyErrorCode,
  type TopologyNode as ProtoTopologyNode,
  type TopologyEdge as ProtoTopologyEdge,
  type TopologyError as ProtoTopologyError,
} from '@/gen/scout/v1/topology_pb.js'
import type { ExecOutput } from '@/gen/scout/v1/session_pb.js'
import {
  NamespaceAccessState as ProtoNamespaceAccessState,
  type NamespaceScope as ProtoNamespaceScope,
  type PermissionSet as ProtoPermissionSet,
  type ResourceRule as ProtoResourceRule,
} from '@/gen/scout/v1/auth_pb.js'

// Frontend types
import type {
  LogEntry,
  LogEventType,
  LogErrorCode,
  ExecOutput as TypesExecOutput,
  ExitReason,
  ExecErrorCode,
  SessionStatus,
  TopologyGraph,
  TopologyNode,
  TopologyEdge,
  TopologyError,
  TopologyNodeGroup,
  TopologyNodeStatus,
  TopologyRelation,
  TopologyAccessState,
  TopologyEdgeStyle,
  TopologyErrorCode,
  PermissionSet,
  ResourceRule,
  NamespaceScope,
  NamespaceAccessState,
} from './types-sessions'

// ============================================================
// Log / Event Mappers
// ============================================================

function logTimestampISO(timestamp: NonNullable<ProtoLogEntry['timestamp']>): string {
  // Date.toISOString() discards sub-millisecond precision. Keep the proto
  // nanoseconds so reconnect cursors can distinguish dense log lines.
  // timestampDate() rounds nanos to milliseconds and can even cross the
  // second boundary, so format the integral seconds separately.
  const iso = new Date(Number(timestamp.seconds) * 1000).toISOString()
  return `${iso.slice(0, -5)}.${String(timestamp.nanos).padStart(9, '0')}Z`
}

export function mapLogEntry(entry: ProtoLogEntry): LogEntry {
  return {
    timestamp: entry.timestamp ? logTimestampISO(entry.timestamp) : undefined,
    message: entry.message,
    containerName: entry.containerName || undefined,
    podName: entry.podName || undefined,
    namespace: entry.namespace || undefined,
    stream: (entry.stream || 'stdout') as 'stdout' | 'stderr',
    eventType: mapLogEventType(entry.eventType),
    nodeName: entry.nodeName || undefined,
    podPhase: mapPodPhase(entry.podPhase),
    streamClosed: entry.streamClosed || undefined,
    fromPrevious: entry.fromPrevious || undefined, // parity with Go mapLogEntry
    errorMessage: entry.errorMessage || undefined,
    errorCode: mapLogErrorCode(entry.errorCode),
    reconnectAttempt: entry.reconnectAttempt || undefined,
    resumed: entry.resumed || undefined,
    linesMissed: entry.linesMissed ? Number(entry.linesMissed) : undefined,
    podLifecycle: entry.podLifecycle ? {
      podName: entry.podLifecycle.podName,
      reason: entry.podLifecycle.reason,
      totalPods: entry.podLifecycle.totalPods,
      timestamp: entry.podLifecycle.timestamp ? timestampDate(entry.podLifecycle.timestamp).toISOString() : undefined,
    } : undefined,
  }
}

function mapLogEventType(eventType: number): LogEventType {
  // Proto enum: EVENT_TYPE_LOG=0, ERROR=1, RECONNECTED=2, CLOSED=3, POD_ADDED=4, POD_REMOVED=5, CONTROLLER_DELETED=6, GAP=7
  const types: LogEventType[] = ['LOG', 'ERROR', 'RECONNECTED', 'CLOSED', 'POD_ADDED', 'POD_REMOVED', 'CONTROLLER_DELETED', 'GAP']
  return types[eventType] ?? 'LOG'
}

function mapPodPhase(phase: number): string | undefined {
  if (!phase) return undefined
  const phases = ['Unknown', 'Pending', 'Running', 'Succeeded', 'Failed', 'Unknown']
  return phases[phase] ?? 'Unknown'
}

function mapLogErrorCode(code: number): LogErrorCode | undefined {
  if (!code) return undefined
  const codes: (LogErrorCode | undefined)[] = [
    undefined,                    // 0 = UNSPECIFIED
    'METRICS_UNAVAILABLE',        // 1
    'METRICS_API_ERROR',          // 2
    'CLUSTER_UNAVAILABLE',        // 3
    'AUTHENTICATION_FAILED',      // 4
    'PERMISSION_DENIED',          // 5
    'POD_NOT_FOUND',              // 6
    'POD_DELETED',                // 7
    'CONTAINER_NOT_FOUND',        // 8
    'CONTAINER_TERMINATED',       // 9
    'CONTAINER_WAITING',          // 10
    'STREAM_INTERRUPTED',         // 11
    'TIMEOUT',                    // 12
    'WATCH_CLOSED',               // 13
    'RESOURCE_VERSION_TOO_OLD',   // 14
    'API_ERROR',                  // 15
  ]
  return codes[code]
}

export function mapEventEntry(entry: ProtoEventEntry): {
  streamEventType: 'EVENT' | 'ERROR' | 'RECONNECTED' | 'UNSPECIFIED'
  uid?: string
  name?: string
  type: string
  reason: string
  message: string
  eventTime?: string
  firstTimestamp?: string
  lastTimestamp?: string
  count: number
  source?: string
  involvedObjectKind?: string
  involvedObjectName?: string
  involvedObjectNamespace?: string
} {
  return {
    streamEventType: entry.streamEventType === EventEntry_StreamEventType.EVENT ? 'EVENT'
      : entry.streamEventType === EventEntry_StreamEventType.ERROR ? 'ERROR'
      : entry.streamEventType === EventEntry_StreamEventType.RECONNECTED ? 'RECONNECTED'
      : 'UNSPECIFIED',
    uid: entry.uid || undefined,                                                            // Empty string coerced to undefined — single point of normalization for dedup
    name: entry.name || undefined,
    type: entry.type,
    reason: entry.reason,
    message: entry.message,
    eventTime: entry.eventTime ? timestampDate(entry.eventTime).toISOString() : undefined,
    firstTimestamp: entry.firstTimestamp ? timestampDate(entry.firstTimestamp).toISOString() : undefined,
    lastTimestamp: entry.lastTimestamp ? timestampDate(entry.lastTimestamp).toISOString() : undefined,
    count: entry.count,
    source: entry.source?.component || undefined,
    involvedObjectKind: entry.involvedObject?.kind || undefined,
    involvedObjectName: entry.involvedObject?.name || undefined,
    involvedObjectNamespace: entry.involvedObject?.namespace || undefined,
  }
}

// ============================================================
// Exec / Session Mappers
// ============================================================

/**
 * Map proto ExecOutput to TypeScript ExecOutput
 * Handles all oneof variants: stdout, stderr, exit, error, state
 */
export function mapExecOutput(output: ExecOutput): TypesExecOutput {
  const result: TypesExecOutput = {}

  // Handle oneof output
  switch (output.output.case) {
    case 'stdout':
      result.stdout = output.output.value as Uint8Array
      break
    case 'stderr':
      result.stderr = output.output.value as Uint8Array
      break
    case 'exit': {
      const exit = output.output.value
      result.exit = {
        exitCode: exit.exitCode,
        signal: exit.signal || undefined,
        reason: mapExitReason(exit.reason),
        message: exit.message || undefined,
      }
      break
    }
    case 'error': {
      const err = output.output.value
      result.error = {
        errorCode: mapExecErrorCode(err.errorCode),
        message: err.message,
        recoverable: err.recoverable,
      }
      break
    }
    case 'state': {
      const state = output.output.value
      result.state = {
        status: mapSessionStatus(state.status),
        message: state.message || undefined,
      }
      break
    }
  }

  // Add timestamp if present
  if (output.timestamp) {
    result.timestamp = timestampDate(output.timestamp).toISOString()
  }

  return result
}

/** Map proto ExitReason enum to string */
function mapExitReason(reason: number): ExitReason {
  const map: Record<number, ExitReason> = {
    1: 'NORMAL',           // EXIT_REASON_NORMAL
    2: 'SIGNAL',           // EXIT_REASON_SIGNAL
    3: 'OOM',              // EXIT_REASON_OOM
    4: 'CONTAINER_CRASHED', // EXIT_REASON_CONTAINER_CRASHED
    5: 'POD_DELETED',      // EXIT_REASON_POD_DELETED
    6: 'CONNECTION_LOST',  // EXIT_REASON_CONNECTION_LOST
    7: 'SESSION_CLOSED',   // EXIT_REASON_SESSION_CLOSED
  }
  return map[reason] ?? 'NORMAL'
}

/** Map proto ErrorCode enum to string */
function mapExecErrorCode(code: number): ExecErrorCode {
  const map: Record<number, ExecErrorCode> = {
    3: 'CLUSTER_UNAVAILABLE',    // ERROR_CODE_CLUSTER_UNAVAILABLE
    4: 'AUTHENTICATION_FAILED',  // ERROR_CODE_AUTHENTICATION_FAILED
    5: 'PERMISSION_DENIED',      // ERROR_CODE_PERMISSION_DENIED
    6: 'POD_NOT_FOUND',          // ERROR_CODE_POD_NOT_FOUND
    7: 'POD_DELETED',            // ERROR_CODE_POD_DELETED
    8: 'CONTAINER_NOT_FOUND',    // ERROR_CODE_CONTAINER_NOT_FOUND
    9: 'CONTAINER_TERMINATED',   // ERROR_CODE_CONTAINER_TERMINATED
    10: 'CONTAINER_WAITING',     // ERROR_CODE_CONTAINER_WAITING
    11: 'STREAM_INTERRUPTED',    // ERROR_CODE_STREAM_INTERRUPTED
    12: 'TIMEOUT',               // ERROR_CODE_TIMEOUT
    15: 'API_ERROR',             // ERROR_CODE_API_ERROR
  }
  return map[code] ?? 'API_ERROR'
}

/** Map proto SessionStatus enum to string */
function mapSessionStatus(status: number): SessionStatus {
  const map: Record<number, SessionStatus> = {
    1: 'STARTING',    // SESSION_STATUS_STARTING
    2: 'RUNNING',     // SESSION_STATUS_RUNNING
    3: 'TERMINATED',  // SESSION_STATUS_TERMINATED
    4: 'LOST',        // SESSION_STATUS_LOST
  }
  return map[status] ?? 'RUNNING'
}

// ============================================================
// Topology Mappers
// ============================================================

export function mapTopologyGraph(
  proto: { rootId: string; nodes: ProtoTopologyNode[]; edges: ProtoTopologyEdge[]; truncated: boolean },
): TopologyGraph {
  return {
    rootId: proto.rootId,
    nodes: proto.nodes.map(n => mapTopologyNode(n)),
    edges: proto.edges.map(e => mapTopologyEdge(e)),
    truncated: proto.truncated,
  }
}

function mapTopologyNode(proto: ProtoTopologyNode): TopologyNode {
  return {
    id: proto.id,
    kind: proto.kind,
    name: proto.name,
    namespace: proto.namespace,
    apiGroup: proto.apiGroup,
    apiVersion: proto.apiVersion,
    group: mapTopologyNodeGroup(proto.group),
    status: mapTopologyNodeStatus(proto.status),
    // Connect-ES v2 map<string,string> is already a plain object
    summary: proto.summary ?? {},
  }
}

function mapTopologyEdge(proto: ProtoTopologyEdge): TopologyEdge {
  return {
    id: proto.id,
    source: proto.source,
    target: proto.target,
    relation: mapTopologyRelation(proto.relation),
    style: mapTopologyEdgeStyle(proto.style),
    isBlocked: proto.isBlocked,
    access: proto.access && {
      state: mapTopologyAccessState(proto.access.state),
      ports: proto.access.ports.map(p => ({
        port: p.port, state: mapTopologyAccessState(p.state), allowedFrom: p.allowedFrom,
      })),
      varies: proto.access.varies,
      policies: proto.access.policies,
    },
  }
}

function mapTopologyAccessState(state: ProtoTopologyAccessState): TopologyAccessState {
  if (state === ProtoTopologyAccessState.CLOSED) return 'CLOSED'
  if (state === ProtoTopologyAccessState.NO_PORT) return 'NO_PORT'
  return state === ProtoTopologyAccessState.LIMITED ? 'LIMITED' : 'OPEN'
}

export function mapTopologyError(proto: ProtoTopologyError): TopologyError {
  return {
    resourceId: proto.resourceId,
    message: proto.message,
    code: mapTopologyErrorCode(proto.code),
  }
}

function mapTopologyNodeGroup(group: ProtoTopologyNodeGroup): TopologyNodeGroup {
  const map: Record<ProtoTopologyNodeGroup, TopologyNodeGroup> = {
    [ProtoTopologyNodeGroup.UNSPECIFIED]: 'UNSPECIFIED',
    [ProtoTopologyNodeGroup.WORKLOAD]: 'WORKLOAD',
    [ProtoTopologyNodeGroup.NETWORK]: 'NETWORK',
    [ProtoTopologyNodeGroup.CONFIG]: 'CONFIG',
    [ProtoTopologyNodeGroup.STORAGE]: 'STORAGE',
    [ProtoTopologyNodeGroup.IDENTITY]: 'IDENTITY',
    [ProtoTopologyNodeGroup.SCALING]: 'SCALING',
    [ProtoTopologyNodeGroup.EXTERNAL]: 'EXTERNAL',
    [ProtoTopologyNodeGroup.EXTERNAL_MANUAL]: 'EXTERNAL_MANUAL',
  }
  return map[group] ?? 'UNSPECIFIED'
}

function mapTopologyNodeStatus(status: ProtoTopologyNodeStatus): TopologyNodeStatus {
  const map: Record<ProtoTopologyNodeStatus, TopologyNodeStatus> = {
    [ProtoTopologyNodeStatus.UNSPECIFIED]: 'UNSPECIFIED',
    [ProtoTopologyNodeStatus.HEALTHY]: 'HEALTHY',
    [ProtoTopologyNodeStatus.WARNING]: 'WARNING',
    [ProtoTopologyNodeStatus.ERROR]: 'ERROR',
    [ProtoTopologyNodeStatus.UNKNOWN]: 'UNKNOWN',
  }
  return map[status] ?? 'UNSPECIFIED'
}

function mapTopologyRelation(relation: ProtoTopologyRelation): TopologyRelation {
  const map: Record<ProtoTopologyRelation, TopologyRelation> = {
    [ProtoTopologyRelation.UNSPECIFIED]: 'UNSPECIFIED',
    [ProtoTopologyRelation.OWNS]: 'OWNS',
    [ProtoTopologyRelation.SELECTS]: 'SELECTS',
    [ProtoTopologyRelation.USES_CONFIG]: 'USES_CONFIG',
    [ProtoTopologyRelation.USES_STORAGE]: 'USES_STORAGE',
    [ProtoTopologyRelation.USES_IDENTITY]: 'USES_IDENTITY',
    [ProtoTopologyRelation.BINDS]: 'BINDS',
    [ProtoTopologyRelation.ROUTES]: 'ROUTES',
    [ProtoTopologyRelation.SCALES]: 'SCALES',
    [ProtoTopologyRelation.PROTECTS]: 'PROTECTS',
    [ProtoTopologyRelation.ISOLATES]: 'ISOLATES',
    [ProtoTopologyRelation.GRANTS]: 'GRANTS',
    [ProtoTopologyRelation.ALLOWED]: 'ALLOWED',
  }
  return map[relation] ?? 'UNSPECIFIED'
}

function mapTopologyEdgeStyle(style: ProtoTopologyEdgeStyle): TopologyEdgeStyle {
  const map: Record<ProtoTopologyEdgeStyle, TopologyEdgeStyle> = {
    [ProtoTopologyEdgeStyle.UNSPECIFIED]: 'UNSPECIFIED',
    [ProtoTopologyEdgeStyle.SOLID]: 'SOLID',
    [ProtoTopologyEdgeStyle.DASHED]: 'DASHED',
    [ProtoTopologyEdgeStyle.BLOCKED]: 'BLOCKED',
  }
  return map[style] ?? 'UNSPECIFIED'
}

function mapTopologyErrorCode(code: ProtoTopologyErrorCode): TopologyErrorCode {
  const map: Record<ProtoTopologyErrorCode, TopologyErrorCode> = {
    [ProtoTopologyErrorCode.UNSPECIFIED]: 'UNSPECIFIED',
    [ProtoTopologyErrorCode.NOT_FOUND]: 'NOT_FOUND',
    [ProtoTopologyErrorCode.FORBIDDEN]: 'FORBIDDEN',
    [ProtoTopologyErrorCode.TIMEOUT]: 'TIMEOUT',
    [ProtoTopologyErrorCode.API_ERROR]: 'API_ERROR',
  }
  return map[code] ?? 'UNSPECIFIED'
}

// ============================================================
// Permissions Mappers
// ============================================================

export function mapPermissionSet(proto: ProtoPermissionSet | undefined): PermissionSet {
  if (!proto) {
    return { resourceRules: [], incomplete: false }
  }
  return {
    resourceRules: proto.resourceRules.map(r => mapResourceRule(r)),
    incomplete: proto.incomplete,
  }
}

function mapResourceRule(proto: ProtoResourceRule): ResourceRule {
  return {
    verbs: [...proto.verbs],
    apiGroups: [...proto.apiGroups],
    resources: [...proto.resources],
    resourceNames: proto.resourceNames.length > 0 ? [...proto.resourceNames] : undefined,
  }
}

// ============================================================
// Namespace Scope Mappers
// ============================================================

export function mapNamespaceScope(proto: ProtoNamespaceScope): NamespaceScope {
  return {
    limited: proto.limited,
    contextNamespace: proto.contextNamespace,
    truncated: proto.truncated,
    unlistedNoAccess: proto.unlistedNoAccess,
    problem: proto.problem,
    namespaces: proto.namespaces.map(ns => ({
      name: ns.name,
      state: mapNamespaceAccessState(ns.state),
      fromContext: ns.fromContext,
      hinted: ns.hinted,
    })),
  }
}

function mapNamespaceAccessState(state: ProtoNamespaceAccessState): NamespaceAccessState {
  switch (state) {
    case ProtoNamespaceAccessState.ACCESSIBLE:
      return 'ACCESSIBLE'
    case ProtoNamespaceAccessState.NO_ACCESS:
      return 'NO_ACCESS'
    case ProtoNamespaceAccessState.NOT_FOUND:
      return 'NOT_FOUND'
    default:
      return 'UNKNOWN'
  }
}
