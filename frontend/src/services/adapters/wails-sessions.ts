/**
 * wails-sessions.ts — Session, streaming, and query operations for WailsAdapter.
 * Standalone functions delegated from the main WailsAdapter class.
 * Includes: Logs, Exec sessions, Port Forward, API groups, Topology, Permissions.
 */

import { EventsOn } from '../../../wailsjs/runtime/runtime'
import {
  WatchPodLogs,
  WatchControllerLogs,
  StopWatchPodLogs,
  StopWatchControllerLogs,
  StopWatchNamespaceEvents,
  StopWatchResourceEvents,
  GetApiGroups,
  GetTopology,
  CancelTopology,
  GetAllPermissions,
  GetPermissionsSummary,
  CheckCreateAccess,
  SetNamespaceScope,
  GetNamespaceScope,
  // Exec session methods
  CreateExecSession,
  WatchExecOutput,
  SendExecInput,
  CloseExecSession,
  // Port forward methods
  CanPortForward,
  GetExposedPorts,
  ResolveServiceEndpoints,
  CheckLocalPortAvailable,
  CreateLocalPortForward,
  ListActiveSessions,
  ListActiveSessionsWithHealth,
  ListAllActiveSessions,
  ListAllActiveSessionsWithHealth,
  ClosePortForwardSession,
  // Namespace events methods
  WatchNamespaceEvents,
  // Resource events methods
  WatchResourceEvents,
} from '../../../wailsjs/go/backend/ScoutBackend'
import { useSubscriptionLifecycle } from '@/composables/useSubscriptionLifecycle'
import { cancelListenersLater } from './wails-listeners'
import { DESKTOP_CREDENTIALS_REJECTED_MESSAGE, invalidLogRequestMessage, rejectsClusterCredentials } from './logStreamErrors'
import type {
  ApiGroupsResponse,
  CanPortForwardResult,
  ExposedPort,
  ResolvedServiceEndpoints,
  PortForwardCreateResult,
  LocalPortForwardResult,
  PortForwardSessionInfo,
  PortForwardSessionHealth,
  CloseSessionResult,
} from './types-core'
import type {
  PodLogsRequest,
  ControllerLogsRequest,
  LogEntry,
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
  ExecOutput,
  NamespaceEventsRequest,
  ResourceEventsRequest,
  EventEntry,
  EventEntryCallback,
  EventStreamEndCallback,
} from './types-sessions'

// ============================================================
// ObservabilityService - Log Streaming
// ============================================================

/**
 * The ERROR a log stream's failure reports (the Desktop backend's
 * logWatchEndPayload): its code classified like the gRPC-Web adapter's
 * logTransportErrorCode — a FailedPrecondition that names a rejected cluster
 * credential included (logStreamErrors.ts), with the text that says what to do.
 */
export function logWailsErrorEntry(error: { error: string; code?: string }): LogEntry {
  const rejected = error.code === 'FailedPrecondition' && rejectsClusterCredentials(error.error)
  return {
    eventType: 'ERROR', transportError: true, message: '',
    errorMessage: rejected ? DESKTOP_CREDENTIALS_REJECTED_MESSAGE
      : error.code === 'InvalidArgument' ? invalidLogRequestMessage(error.error) : error.error,
    errorCode: rejected ? 'AUTHENTICATION_FAILED' : logWailsErrorCode(error.code),
  }
}

function logWailsErrorCode(code?: string): LogEntry['errorCode'] | undefined {
  if (code === 'Unauthenticated') return 'AUTHENTICATION_FAILED'
  if (code === 'PermissionDenied') return 'PERMISSION_DENIED'
  if (code === 'NotFound') return 'POD_NOT_FOUND'
  if (code === 'InvalidArgument') return 'INVALID_REQUEST'
  return undefined
}

export function watchPodLogs(request: PodLogsRequest, callback: LogEntryCallback, onStreamEnd?: LogStreamEndCallback): () => void {
  // Per-call subId minted on adapter side. Per-sub Wails event
  // channel name removes the JS-side key filter that the shared-channel
  // scheme required.
  const lifecycle = useSubscriptionLifecycle()
  const subId = lifecycle.register()
  const channelName = `scout:podlogs:${subId}`
  let stopped = false
  let ended = false
  let cleaned = false

  const cleanup = () => {
    if (cleaned) return
    cleaned = true
    // Deferred: errorHandler ends the stream from inside the :error dispatch
    cancelListenersLater(cancelEvent, cancelError)
    lifecycle.unregister(subId)
  }
  const notifyEnd = (reason: 'error' | 'closed') => {
    if (stopped || ended) return
    ended = true
    cleanup()
    onStreamEnd?.(reason)
  }

  const eventHandler = (data: { entry: LogEntry }) => {
    if (!stopped && !ended) callback(data.entry)  // channel IS the key — no per-event filter
  }
  const errorHandler = (error: { error: string; code?: string; closed?: boolean }) => {
    if (stopped || ended) return // listener cancel still pending
    console.error('[WailsAdapter] Pod logs error:', error.error)
    if (!error.closed) callback(logWailsErrorEntry(error))
    notifyEnd(error.closed ? 'closed' : 'error')
  }

  // IMPORTANT: EventsOn returns cancel function for THIS specific listener
  // Using EventsOff would remove ALL listeners for the event name!
  const cancelEvent = EventsOn(channelName, eventHandler)
  const cancelError = EventsOn(`${channelName}:error`, errorHandler)

  // Start backend stream
  WatchPodLogs({
    clusterId: request.clusterId,
    namespace: request.namespace,
    podName: request.podName,
    containerName: request.containerName ?? '',
    tailLines: request.tailLines ?? 0,  // 0 = all lines
    follow: request.follow ?? true,
    timestamps: request.timestamps ?? false,
    previous: request.previous ?? false,                // legacy — leave as-is
    includePrevious: request.includePrevious ?? false,
    sinceTime: request.sinceTime ?? '',
    // Measured on the cluster's clock, not on this computer's.
    sinceSeconds: request.sinceTime ? 0 : request.sinceSeconds ?? 0,
    timeoutSeconds: request.timeoutSeconds ?? 0,
    subscriptionId: subId,
    clientSessionId: lifecycle.clientSessionId,
  }).catch((err: Error) => {
    console.error('[WailsAdapter] WatchPodLogs error:', err)
    notifyEnd('error')
  })

  // Return unsubscribe function.
  // Explicit Stop is safe — subId is UUID-unique per
  // call, so a Stop cancelling another subscription is structurally
  // impossible (`grep "TestRapidStopWatchCyclesNoEventDrop"` for the regression
  // guard). lifecycle.unregister(subId) removes the id from the active set so
  // the next heartbeat does not report a dead sub.
  return () => {
    stopped = true
    cleanup()
    StopWatchPodLogs(subId).catch(() => {})
  }
}

export function watchControllerLogs(request: ControllerLogsRequest, callback: LogEntryCallback, onStreamEnd?: LogStreamEndCallback): () => void {
  // Mirrors watchPodLogs — see comment above for rationale.
  const lifecycle = useSubscriptionLifecycle()
  const subId = lifecycle.register()
  const channelName = `scout:controllerlogs:${subId}`
  let stopped = false
  let ended = false
  let cleaned = false

  const cleanup = () => {
    if (cleaned) return
    cleaned = true
    // Deferred: errorHandler ends the stream from inside the :error dispatch
    cancelListenersLater(cancelEvent, cancelError)
    lifecycle.unregister(subId)
  }
  const notifyEnd = (reason: 'error' | 'closed') => {
    if (stopped || ended) return
    ended = true
    cleanup()
    onStreamEnd?.(reason)
  }

  const eventHandler = (data: { entry: LogEntry }) => {
    if (!stopped && !ended) callback(data.entry)
  }
  const errorHandler = (error: { error: string; code?: string; closed?: boolean }) => {
    if (stopped || ended) return // listener cancel still pending
    console.error('[WailsAdapter] Controller logs error:', error.error)
    if (!error.closed) callback(logWailsErrorEntry(error))
    notifyEnd(error.closed ? 'closed' : 'error')
  }

  const cancelEvent = EventsOn(channelName, eventHandler)
  const cancelError = EventsOn(`${channelName}:error`, errorHandler)

  // Start backend stream
  WatchControllerLogs({
    clusterId: request.clusterId,
    namespace: request.namespace,
    controllerType: request.controllerType,
    controllerName: request.controllerName,
    tailLines: request.tailLines ?? 0,  // 0 = all lines
    follow: request.follow ?? true,
    timestamps: request.timestamps ?? false,
    podNameFilter: request.podNameFilter ?? '',
    containerFilter: request.containerFilter ?? '',
    includeTerminated: request.includeTerminated ?? false,
    includePrevious: request.includePrevious ?? false,
    sinceTime: request.sinceTime ?? '',
    sinceSeconds: request.sinceTime ? 0 : request.sinceSeconds ?? 0,  // see watchPodLogs
    timeoutSeconds: request.timeoutSeconds ?? 0,
    subscriptionId: subId,
    clientSessionId: lifecycle.clientSessionId,
  }).catch((err: Error) => {
    console.error('[WailsAdapter] WatchControllerLogs error:', err)
    notifyEnd('error')
  })

  return () => {
    stopped = true
    cleanup()
    // Explicit Stop is race-free — see watchPodLogs comment.
    StopWatchControllerLogs(subId).catch(() => {})
  }
}

// ============================================================
// ObservabilityService - Namespace Events Streaming
// ============================================================

export function watchNamespaceEvents(
  request: NamespaceEventsRequest,
  callback: EventEntryCallback,
  onStreamEnd?: EventStreamEndCallback
): () => void {
  // Mirrors watchPodLogs — per-call subId, per-sub channel,
  // explicit Stop on unsubscribe is race-free.
  const lifecycle = useSubscriptionLifecycle()
  const subId = lifecycle.register()
  const channelName = `scout:namespace-events:${subId}`
  let stopped = false

  const eventHandler = (data: { entry: EventEntry }) => {
    if (!stopped) callback(data.entry)  // channel IS the key — no per-event filter
  }
  const errorHandler = (error: { error: string }) => {
    if (stopped) return
    console.error('[WailsAdapter] Namespace events error:', error.error)
    onStreamEnd?.('error')   // notify consumer
  }

  const cancelEvent = EventsOn(channelName, eventHandler)
  const cancelError = EventsOn(`${channelName}:error`, errorHandler)

  // Start backend stream
  WatchNamespaceEvents({
    clusterId: request.clusterId,
    namespace: request.namespace,
    types: request.types ?? [],
    sinceMinutes: request.sinceMinutes ?? 0,
    subscriptionId: subId,
    clientSessionId: lifecycle.clientSessionId,
  }).catch((err: Error) => {
    console.error('[WailsAdapter] WatchNamespaceEvents error:', err)
    onStreamEnd?.('error')   // startup failure
  })

  return () => {
    if (stopped) return
    stopped = true
    // Deferred: a consumer may unsubscribe from onStreamEnd, inside the :error dispatch
    cancelListenersLater(cancelEvent, cancelError)
    // Explicit Stop is race-free — see watchPodLogs comment.
    StopWatchNamespaceEvents(subId).catch(() => {})
    lifecycle.unregister(subId)
  }
}

// ============================================================
// ObservabilityService - Resource Events Streaming
// ============================================================

export function watchResourceEvents(
  request: ResourceEventsRequest,
  callback: EventEntryCallback,
  onStreamEnd?: EventStreamEndCallback
): () => void {
  // Per-call subId mirrors watchPodLogs.
  const lifecycle = useSubscriptionLifecycle()
  const subId = lifecycle.register()
  const channelName = `scout:resource-events:${subId}`
  let stopped = false

  const eventHandler = (data: { entry: EventEntry }) => {
    if (!stopped) callback(data.entry)
  }
  const errorHandler = (error: { error: string }) => {
    if (stopped) return
    console.error('[WailsAdapter] Resource events error:', error.error)
    onStreamEnd?.('error')   // notify consumer
  }

  const cancelEvent = EventsOn(channelName, eventHandler)
  const cancelError = EventsOn(`${channelName}:error`, errorHandler)

  // Start backend stream.
  // resourceType maps to proto field "kind" (server-side field selector filter).
  // resourceName maps to proto field "name".
  WatchResourceEvents({
    clusterId: request.clusterId,
    namespace: request.namespace,
    kind: request.resourceType,
    name: request.resourceName,
    subscriptionId: subId,
    clientSessionId: lifecycle.clientSessionId,
  }).catch((err: Error) => {
    console.error('[WailsAdapter] WatchResourceEvents error:', err)
    onStreamEnd?.('error')   // startup failure
  })

  return () => {
    if (stopped) return
    stopped = true
    // Deferred: a consumer may unsubscribe from onStreamEnd, inside the :error dispatch
    cancelListenersLater(cancelEvent, cancelError)
    // Explicit Stop is race-free — see watchPodLogs comment.
    StopWatchResourceEvents(subId).catch(() => {})
    lifecycle.unregister(subId)
  }
}

// ============================================================
// DiscoveryService - API groups
// ============================================================

export async function getApiGroups(clusterId: string): Promise<ApiGroupsResponse> {
  const resp = await GetApiGroups(clusterId)
  return {
    groups: (resp.groups ?? []).map(g => ({ name: g.name, version: g.version, resourceCount: g.resourceCount })),
    updatedAt: resp.updatedAt || undefined,
  }
}

// ============================================================
// DiscoveryService - Topology
// ============================================================

export async function getTopology(request: GetTopologyRequest, signal?: AbortSignal): Promise<GetTopologyResponse> {
  console.log('[WailsAdapter] getTopology:', request.resourceType, request.namespace, request.name)

  const requestId = crypto.randomUUID()
  const cancel = () => { void CancelTopology(requestId) }
  signal?.addEventListener('abort', cancel, { once: true })

  // Use type assertion - Wails generates classes with convertValues,
  // but we pass plain objects that work the same way

  const resp = await GetTopology({
    requestId,
    clusterId: request.clusterId,
    namespace: request.namespace,
    resourceType: request.resourceType,
    name: request.name,
    options: request.options ? {
      maxDepth: request.options.maxDepth ?? 2,
      includePods: request.options.includePods ?? false,
      includeRbac: request.options.includeRbac ?? true,
      includeNetwork: request.options.includeNetwork ?? true,
      includeStorage: request.options.includeStorage ?? true,
      includeConfig: request.options.includeConfig ?? true,
      includeScaling: request.options.includeScaling ?? true,
      checkNetworkPolicies: request.options.checkNetworkPolicies ?? false,
      timeoutSeconds: request.options.timeoutSeconds ?? 30,
      maxNodes: request.options.maxNodes ?? 100,
    } : undefined,
    // eslint-disable-next-line @typescript-eslint/no-explicit-any -- Wails-generated types expect class instances
  } as any).finally(() => signal?.removeEventListener('abort', cancel))

  console.log('[WailsAdapter] getTopology result: nodes=%d, edges=%d, errors=%d',
    resp.graph?.nodes?.length ?? 0,
    resp.graph?.edges?.length ?? 0,
    resp.errors?.length ?? 0
  )

  // Cast response - Go backend returns strings that match frontend literal types
  // (e.g., group: "WORKLOAD" matches TopologyNodeGroup)
  return {
    graph: resp.graph as GetTopologyResponse['graph'],
    errors: (resp.errors ?? []) as GetTopologyResponse['errors'],
    policyCheck: resp.policyCheck,
  }
}

// ============================================================
// Permissions Report
// ============================================================

export async function getAllPermissions(clusterId: string, namespaces: string[] = []): Promise<AllPermissionsResponse> {
  return await GetAllPermissions(clusterId, namespaces)
}

export async function getPermissionsSummary(clusterId: string): Promise<PermissionsSummaryResponse> {
  return await GetPermissionsSummary(clusterId)
}

// One SelfSubjectAccessReview for the create form.
export async function checkCreateAccess(request: CreateAccessRequest): Promise<CreateAccessResponse> {
  const result = await CheckCreateAccess(request.clusterId, request.group, request.resource, request.namespace)
  return { allowed: result.allowed, reason: result.reason ?? '' }
}

// ============================================================
// Namespace Scope (Desktop)
// ============================================================

// The Go DTO's state is a plain string; Scout only ever sends the four values.
export async function setNamespaceScope(clusterId: string, namespaces: string[]): Promise<NamespaceScope> {
  return (await SetNamespaceScope(clusterId, namespaces)) as NamespaceScope
}

export async function getNamespaceScope(clusterId: string, refresh: boolean): Promise<NamespaceScope> {
  return (await GetNamespaceScope(clusterId, refresh)) as NamespaceScope
}

// ============================================================
// SessionService - Exec (container exec via Scout Session API)
// ============================================================

export async function createExecSession(request: ExecSessionRequest): Promise<ExecSessionResponse> {
  const resp = await CreateExecSession({
    clusterId: request.clusterId,
    namespace: request.namespace,
    podName: request.podName,
    container: request.container ?? '',
    command: request.command,
    tty: request.tty ?? true,
    initialRows: request.initialSize?.rows ?? 24,
    initialCols: request.initialSize?.cols ?? 80,
  })
  return {
    sessionId: resp.sessionId,
    status: resp.status as 'READY' | 'ERROR',
    message: resp.message,
  }
}

export async function sendExecInput(request: SendExecInputRequest): Promise<{ success: boolean; error?: string }> {
  const resp = await SendExecInput({
    sessionId: request.sessionId,
    data: request.data ? Array.from(request.data) : undefined,
    rows: request.resize?.rows,
    cols: request.resize?.cols,
    signal: request.signal,
    closeStdin: request.closeStdin,
  })
  return { success: resp.success, error: resp.error }
}

export function watchExecOutput(sessionId: string, callback: ExecOutputCallback): () => void {
  // Set on cleanup; the shared channels' listeners go one microtask later
  // (a session closed from its own exit output would otherwise stay listening
  // on scout:exec:output for good — wails-listeners.ts)
  let stopped = false

  // Set up event listeners for this session
  const outputHandler = (data: { sessionId: string; output: ExecOutput }) => {
    if (!stopped && data.sessionId === sessionId) {
      // Convert []int back to Uint8Array for stdout/stderr
      const output: ExecOutput = {
        ...data.output,
        stdout: data.output.stdout ? new Uint8Array(data.output.stdout as unknown as number[]) : undefined,
        stderr: data.output.stderr ? new Uint8Array(data.output.stderr as unknown as number[]) : undefined,
      }
      callback(output)
    }
  }

  const errorHandler = (error: { sessionId: string; error: string }) => {
    if (!stopped && error.sessionId === sessionId) {
      callback({
        error: {
          errorCode: 'STREAM_INTERRUPTED',
          message: error.error,
          recoverable: false,
        },
      })
    }
  }

  // Subscribe to events - get cancel functions
  const cancelOutput = EventsOn('scout:exec:output', outputHandler)
  const cancelError = EventsOn('scout:exec:error', errorHandler)

  // Start backend stream
  WatchExecOutput(sessionId).catch(err => {
    console.error('[WailsAdapter] WatchExecOutput error:', err)
  })

  // Return cleanup function.
  // Backend WatchExecOutput routes through the
  // unified subscription registry under subId "exec:" + sessionId. We do NOT
  // call StopWatchExecOutput from this cleanup closure — exec terminals own
  // their session lifecycle via closeExecSession (which already calls
  // StopWatchExecOutput → registry CancelBySubID). Calling it from here would
  // be a redundant idempotent no-op; keeping it out preserves the contract
  // that watchExecOutput's returned cleanup is "stop receiving events" and
  // closeExecSession closes the backend session before stopping its stream.
  return () => {
    if (stopped) return
    stopped = true
    cancelListenersLater(cancelOutput, cancelError)
  }
}

export async function closeExecSession(sessionId: string): Promise<{ success: boolean; message?: string }> {
  const resp = await CloseExecSession(sessionId)
  return { success: resp.success, message: resp.message }
}

// ============================================================
// SessionService - Port Forward
// ============================================================

export async function canPortForward(
  clusterId: string,
  namespace: string,
  targetType: string,
  targetName: string
): Promise<CanPortForwardResult> {
  return CanPortForward(clusterId, namespace, targetType, targetName)
}

export async function getExposedPorts(
  clusterId: string,
  namespace: string,
  targetType: string,
  targetName: string
): Promise<ExposedPort[]> {
  return GetExposedPorts(clusterId, namespace, targetType, targetName)
}

export async function resolveServiceEndpoints(
  clusterId: string,
  namespace: string,
  serviceName: string
): Promise<ResolvedServiceEndpoints> {
  return ResolveServiceEndpoints(clusterId, namespace, serviceName)
}

export async function checkLocalPortAvailable(port: number): Promise<boolean> {
  return CheckLocalPortAvailable(port)
}

export async function createLocalPortForward(
  clusterId: string,
  namespace: string,
  targetType: string,
  targetName: string,
  targetPort: number,
  localPort: number
): Promise<LocalPortForwardResult> {
  return CreateLocalPortForward(clusterId, namespace, targetType, targetName, targetPort, localPort)
}

export async function createPortForward(
  clusterId: string,
  namespace: string,
  targetType: string,
  targetName: string,
  targetPort: number,
  localPort: number
): Promise<PortForwardCreateResult> {
  const result = await createLocalPortForward(
    clusterId, namespace, targetType, targetName, targetPort, localPort,
  )
  return { ...result, mode: 'embedded' }
}

// Desktop's Scout runs embedded sessions only: the binding carries no mode.
export async function listActiveSessions(clusterId: string): Promise<PortForwardSessionInfo[]> {
  const sessions = await ListActiveSessions(clusterId)
  // Convert Go time strings to Date objects
  return sessions.map(s => ({
    ...s,
    mode: 'embedded',
    createdAt: s.createdAt ? new Date(s.createdAt) : undefined,
    lastHealthCheck: s.lastHealthCheck ? new Date(s.lastHealthCheck) : undefined,
    lastHealthy: s.lastHealthy ? new Date(s.lastHealthy) : undefined,
  }))
}

export async function listActiveSessionsWithHealth(clusterId: string): Promise<PortForwardSessionHealth[]> {
  const results = await ListActiveSessionsWithHealth(clusterId)
  // Convert Go time strings to Date objects in sessionInfo
  return results.map(r => ({
    ...r,
    sessionInfo: {
      ...r.sessionInfo,
      mode: 'embedded',
      createdAt: r.sessionInfo.createdAt ? new Date(r.sessionInfo.createdAt) : undefined,
      lastHealthCheck: r.sessionInfo.lastHealthCheck ? new Date(r.sessionInfo.lastHealthCheck) : undefined,
      lastHealthy: r.sessionInfo.lastHealthy ? new Date(r.sessionInfo.lastHealthy) : undefined,
    },
  }))
}

export async function closePortForwardSession(sessionId: string): Promise<CloseSessionResult> {
  return ClosePortForwardSession(sessionId)
}

export async function listAllActiveSessions(): Promise<PortForwardSessionInfo[]> {
  const sessions = await ListAllActiveSessions()
  // Convert Go time strings to Date objects
  return sessions.map(s => ({
    ...s,
    mode: 'embedded',
    createdAt: s.createdAt ? new Date(s.createdAt) : undefined,
    lastHealthCheck: s.lastHealthCheck ? new Date(s.lastHealthCheck) : undefined,
    lastHealthy: s.lastHealthy ? new Date(s.lastHealthy) : undefined,
  }))
}

export async function listPortForwardSessions(
  clusterId = '',
  namespace = '',
): Promise<PortForwardSessionInfo[]> {
  const sessions = await listActiveSessions(clusterId)
  return namespace ? sessions.filter((session) => session.namespace === namespace) : sessions
}

export async function listAllActiveSessionsWithHealth(): Promise<PortForwardSessionHealth[]> {
  const results = await ListAllActiveSessionsWithHealth()
  // Convert Go time strings to Date objects in sessionInfo
  return results.map(r => ({
    ...r,
    sessionInfo: {
      ...r.sessionInfo,
      mode: 'embedded',
      createdAt: r.sessionInfo.createdAt ? new Date(r.sessionInfo.createdAt) : undefined,
      lastHealthCheck: r.sessionInfo.lastHealthCheck ? new Date(r.sessionInfo.lastHealthCheck) : undefined,
      lastHealthy: r.sessionInfo.lastHealthy ? new Date(r.sessionInfo.lastHealthy) : undefined,
    },
  }))
}
