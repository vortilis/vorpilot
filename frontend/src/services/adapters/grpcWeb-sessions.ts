/**
 * grpcWeb-sessions.ts — Session, streaming, and query operations for GrpcWebAdapter.
 * Standalone functions delegated from the main GrpcWebAdapter class.
 * Includes: Logs, Events, Exec sessions, API groups, Topology, Permissions.
 *
 * Each function receives the relevant gRPC client and activeStreams set as parameters.
 */

import { Code, ConnectError, type Client } from '@connectrpc/connect'
import type { ObservabilityService } from '@/gen/scout/v1/observability_pb.js'
import type { SessionService } from '@/gen/scout/v1/session_pb.js'
import type { DiscoveryService } from '@/gen/scout/v1/discovery_pb.js'
import type { AuthService } from '@/gen/scout/v1/auth_pb.js'

import { timestampDate, timestampFromDate } from '@bufbuild/protobuf/wkt'
import {
  mapLogEntry,
  mapEventEntry,
  mapExecOutput,
  mapTopologyGraph,
  mapTopologyError,
  mapPermissionSet,
  mapNamespaceScope,
} from './grpcWeb-mappers-sessions'
import { useSubscriptionLifecycle } from '@/composables/useSubscriptionLifecycle'
import { SERVER_CREDENTIALS_REJECTED_MESSAGE, invalidLogRequestMessage, rejectsClusterCredentials } from './logStreamErrors'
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
  PermissionSet,
  CreateAccessRequest,
  CreateAccessResponse,
  NamespaceScope,
} from './types-sessions'
import type { ApiGroupsResponse } from './types-core'

/**
 * The text of Scout's NotFound for a cluster the caller cannot reach
 * through Scout: hidden by the visibility policy or a kubeconfig context that
 * is gone. One text for both on purpose, pinned by Scout's
 * TestAccessRefusedError_SameTextAsMissingContext (internal/kubernetes/
 * access_gate.go), so telling it apart from a missing pod reveals nothing.
 */
export const CLUSTER_CONTEXT_NOT_FOUND = 'cluster context not found'
export const CLUSTER_GONE_LOG_MESSAGE = 'This cluster is no longer available.'

function isClusterGone(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.NotFound
    && error.rawMessage.includes(CLUSTER_CONTEXT_NOT_FOUND)
}

/** A direct cluster that rejected Scout's credentials (logStreamErrors.ts). */
function isCredentialRejected(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.FailedPrecondition
    && rejectsClusterCredentials(error.rawMessage)
}

// Classifies by code: Connect-ES maps a plain HTTP 401 to Unauthenticated,
// and "401" in the text can be a port, a duration or a name. The text checks
// are Scout's own phrases — the cluster refusal above and a rejected
// credential — never a status code guess.
export function logTransportErrorCode(
  error: unknown,
): 'AUTHENTICATION_FAILED' | 'PERMISSION_DENIED' | 'POD_NOT_FOUND' | 'CLUSTER_UNAVAILABLE' | 'INVALID_REQUEST' | undefined {
  if (!(error instanceof ConnectError)) return undefined
  if (error.code === Code.Unauthenticated || isCredentialRejected(error)) return 'AUTHENTICATION_FAILED'
  if (error.code === Code.PermissionDenied) return 'PERMISSION_DENIED'
  if (error.code === Code.NotFound) return isClusterGone(error) ? 'CLUSTER_UNAVAILABLE' : 'POD_NOT_FOUND'
  if (error.code === Code.InvalidArgument) return 'INVALID_REQUEST'
  return undefined
}

/**
 * The shown text: the cluster refusal reads as such, not as "pod not found",
 * and a rejected credential says what to do.
 */
export function logTransportErrorMessage(error: unknown): string {
  if (isClusterGone(error)) return CLUSTER_GONE_LOG_MESSAGE
  if (isCredentialRejected(error)) return SERVER_CREDENTIALS_REJECTED_MESSAGE
  if (error instanceof ConnectError && error.code === Code.InvalidArgument) return invalidLogRequestMessage(error.rawMessage)
  return error instanceof Error ? error.message : String(error)
}

// ============================================================
// ObservabilityService - Logs
// ============================================================

export function watchPodLogs(
  client: Client<typeof ObservabilityService>,
  activeStreams: Set<AbortController>,
  request: PodLogsRequest,
  callback: LogEntryCallback,
  onStreamEnd?: LogStreamEndCallback
): () => void {
  // Symmetry with the Wails adapter: register/unregister for the App Nap clock-skew watcher
  // and observability (`useSubscriptionLifecycle.activeSubIds`). The subId is
  // NOT sent on the wire — HTTP/2 owns transport lifecycle on the web side.
  const lifecycle = useSubscriptionLifecycle()
  const subId = lifecycle.register()
  const abortController = new AbortController()
  activeStreams.add(abortController)

  ;(async () => {
    let endReason: 'error' | 'closed' = 'closed'
    try {
      for await (const entry of client.watchPodLogs(
        {
          clusterId: request.clusterId,
          namespace: request.namespace,
          podName: request.podName,
          container: request.containerName ?? '',
          options: {
            tailLines: request.tailLines ?? 0,  // 0 = all lines
            follow: request.follow ?? true,
            timestamps: request.timestamps ?? false,
            previous: request.previous ?? false,                // legacy — leave as-is
            includePrevious: request.includePrevious ?? false,
            sinceSeconds: !request.sinceTime && request.sinceSeconds ? BigInt(request.sinceSeconds) : undefined,
            sinceTime: request.sinceTime ? timestampFromDate(new Date(request.sinceTime)) : undefined,
            timeoutSeconds: request.timeoutSeconds ?? 0,
          },
        },
        { signal: abortController.signal }
      )) {
        callback(mapLogEntry(entry))
      }
    } catch (error) {
      if (!abortController.signal.aborted) {
        endReason = 'error'
        console.error('[GrpcWebAdapter] watchPodLogs error:', error)
        callback({
          eventType: 'ERROR',
          transportError: true,
          message: '',
          podName: request.podName,
          containerName: request.containerName ?? '',
          timestamp: new Date().toISOString(),
          stream: 'stdout',
          errorMessage: logTransportErrorMessage(error),
          errorCode: logTransportErrorCode(error),
        })
      }
    } finally {
      activeStreams.delete(abortController)
      lifecycle.unregister(subId)
      if (!abortController.signal.aborted) onStreamEnd?.(endReason)
    }
  })()

  return () => {
    abortController.abort()
    activeStreams.delete(abortController)
    lifecycle.unregister(subId)
  }
}

export function watchControllerLogs(
  client: Client<typeof ObservabilityService>,
  activeStreams: Set<AbortController>,
  request: ControllerLogsRequest,
  callback: LogEntryCallback,
  onStreamEnd?: LogStreamEndCallback
): () => void {
  // Symmetry with the Wails adapter — see watchPodLogs comment above.
  const lifecycle = useSubscriptionLifecycle()
  const subId = lifecycle.register()
  const abortController = new AbortController()
  activeStreams.add(abortController)

  ;(async () => {
    let endReason: 'error' | 'closed' = 'closed'
    try {
      for await (const entry of client.watchControllerLogs(
        {
          clusterId: request.clusterId,
          namespace: request.namespace,
          controllerType: request.controllerType,
          controllerName: request.controllerName,
          options: {
            tailLines: request.tailLines ?? 0,  // 0 = all lines
            follow: request.follow ?? true,
            timestamps: request.timestamps ?? false,
            includePrevious: request.includePrevious ?? false,  // (no previous-family field here today)
            sinceSeconds: !request.sinceTime && request.sinceSeconds ? BigInt(request.sinceSeconds) : undefined,
            sinceTime: request.sinceTime ? timestampFromDate(new Date(request.sinceTime)) : undefined,
            timeoutSeconds: request.timeoutSeconds ?? 0,
          },
          podNameFilter: request.podNameFilter ?? '',
          containerFilter: request.containerFilter ?? '',
          includeTerminated: request.includeTerminated ?? false,
        },
        { signal: abortController.signal }
      )) {
        callback(mapLogEntry(entry))
      }
    } catch (error) {
      if (!abortController.signal.aborted) {
        endReason = 'error'
        console.error('[GrpcWebAdapter] watchControllerLogs error:', error)
        callback({
          eventType: 'ERROR',
          transportError: true,
          message: '',
          podName: '',
          containerName: '',
          timestamp: new Date().toISOString(),
          stream: 'stdout',
          errorMessage: logTransportErrorMessage(error),
          errorCode: logTransportErrorCode(error),
        })
      }
    } finally {
      activeStreams.delete(abortController)
      lifecycle.unregister(subId)
      if (!abortController.signal.aborted) onStreamEnd?.(endReason)
    }
  })()

  return () => {
    abortController.abort()
    activeStreams.delete(abortController)
    lifecycle.unregister(subId)
  }
}

// ============================================================
// ObservabilityService - Events
// ============================================================

export function watchResourceEvents(
  client: Client<typeof ObservabilityService>,
  activeStreams: Set<AbortController>,
  request: ResourceEventsRequest,
  callback: EventEntryCallback,
  onStreamEnd?: EventStreamEndCallback
): () => void {
  // Symmetry with the Wails adapter — see watchPodLogs comment above.
  const lifecycle = useSubscriptionLifecycle()
  const subId = lifecycle.register()
  const abortController = new AbortController()
  activeStreams.add(abortController)

  ;(async () => {
    try {
      for await (const entry of client.watchResourceEvents(
        {
          clusterId: request.clusterId,
          namespace: request.namespace,
          kind: request.resourceType,
          name: request.resourceName,
          follow: true,
        },
        { signal: abortController.signal }
      )) {
        callback(mapEventEntry(entry))
      }
      // Stream ended normally (server closed)
      if (!abortController.signal.aborted) {
        onStreamEnd?.('closed')
      }
    } catch (error) {
      if (!abortController.signal.aborted) {
        console.error('[GrpcWebAdapter] watchResourceEvents error:', error)
        onStreamEnd?.('error')
      }
    } finally {
      activeStreams.delete(abortController)
      lifecycle.unregister(subId)
    }
  })()

  return () => {
    abortController.abort()
    activeStreams.delete(abortController)
    lifecycle.unregister(subId)
  }
}

export function watchControllerEvents(
  client: Client<typeof ObservabilityService>,
  activeStreams: Set<AbortController>,
  request: ControllerEventsRequest,
  callback: EventEntryCallback,
  onStreamEnd?: EventStreamEndCallback
): () => void {
  const abortController = new AbortController()
  activeStreams.add(abortController)

  ;(async () => {
    try {
      for await (const entry of client.watchControllerEvents(
        {
          clusterId: request.clusterId,
          namespace: request.namespace,
          controllerKind: request.controllerType,
          controllerName: request.controllerName,
        },
        { signal: abortController.signal }
      )) {
        callback(mapEventEntry(entry))
      }
      // Stream ended normally (server closed)
      if (!abortController.signal.aborted) {
        onStreamEnd?.('closed')
      }
    } catch (error) {
      if (!abortController.signal.aborted) {
        console.error('[GrpcWebAdapter] watchControllerEvents error:', error)
        onStreamEnd?.('error')
      }
    } finally {
      activeStreams.delete(abortController)
    }
  })()

  return () => {
    abortController.abort()
    activeStreams.delete(abortController)
  }
}

export function watchNamespaceEvents(
  client: Client<typeof ObservabilityService>,
  activeStreams: Set<AbortController>,
  request: NamespaceEventsRequest,
  callback: EventEntryCallback,
  onStreamEnd?: EventStreamEndCallback
): () => void {
  // Symmetry with the Wails adapter — see watchPodLogs comment above.
  const lifecycle = useSubscriptionLifecycle()
  const subId = lifecycle.register()
  const abortController = new AbortController()
  activeStreams.add(abortController)

  ;(async () => {
    try {
      const since = request.sinceMinutes
        ? timestampFromDate(new Date(Date.now() - request.sinceMinutes * 60_000))
        : undefined

      for await (const entry of client.watchNamespaceEvents(
        {
          clusterId: request.clusterId,
          namespace: request.namespace,
          filter: request.types?.[0] ? { type: request.types[0] } : undefined,
          since,
          follow: true,
          allNamespaces: !request.namespace,
        },
        { signal: abortController.signal }
      )) {
        callback(mapEventEntry(entry))
      }
      // Stream ended normally (server closed)
      if (!abortController.signal.aborted) {
        onStreamEnd?.('closed')
      }
    } catch (error) {
      if (!abortController.signal.aborted) {
        console.error('[GrpcWebAdapter] watchNamespaceEvents error:', error)
        onStreamEnd?.('error')
      }
    } finally {
      activeStreams.delete(abortController)
      lifecycle.unregister(subId)
    }
  })()

  return () => {
    abortController.abort()
    activeStreams.delete(abortController)
    lifecycle.unregister(subId)
  }
}

// ============================================================
// SessionService - Exec
// ============================================================

export async function createExecSession(
  client: Client<typeof SessionService>,
  request: ExecSessionRequest,
): Promise<ExecSessionResponse> {
  const response = await client.createExecSession({
    clusterName: request.clusterId,
    namespace: request.namespace,
    podName: request.podName,
    container: request.container ?? '',  // renamed from containerName
    command: request.command,
    tty: request.tty ?? true,  // default: true for interactive terminal
    initialSize: request.initialSize ? {
      rows: request.initialSize.rows,
      cols: request.initialSize.cols,
    } : undefined,
  })
  return {
    sessionId: response.sessionId,
    status: response.status as 'READY' | 'ERROR',
    message: response.message || undefined,
  }
}

export async function sendExecInput(
  client: Client<typeof SessionService>,
  request: SendExecInputRequest,
  signal?: AbortSignal,
): Promise<{ success: boolean; error?: string }> {
  // Build input oneof - only one field should be set
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  let input: any

  if (request.data && request.data.length > 0) {
    input = { case: 'data', value: request.data }  // Uint8Array
  } else if (request.resize) {
    input = { case: 'resize', value: { rows: request.resize.rows, cols: request.resize.cols } }
  } else if (request.signal) {
    // Map signal string to proto enum value
    const signalMap: Record<string, number> = { SIGINT: 0, SIGTERM: 1, SIGKILL: 2 }
    input = { case: 'signal', value: { signal: signalMap[request.signal] ?? 0 } }
  } else if (request.closeStdin) {
    input = { case: 'closeStdin', value: {} }
  } else {
    return { success: false, error: 'No input provided' }
  }

  const response = await client.sendExecInput({
    sessionId: request.sessionId,
    input,
  }, { signal })
  return { success: response.success, error: response.error || undefined }
}

export function watchExecOutput(
  client: Client<typeof SessionService>,
  activeStreams: Set<AbortController>,
  sessionId: string,
  callback: ExecOutputCallback,
): () => void {
  const abortController = new AbortController()
  activeStreams.add(abortController)

  ;(async () => {
    // Scout ends the stream right after its terminal ExitEvent or ErrorEvent
    // Through Envoy that end can surface as a transport error
    // ("network error"); after a terminal event it is the normal end, not a
    // new failure, and must not turn a clean exit into an error.
    let sawTerminal = false
    try {
      for await (const output of client.watchExecOutput(
        { sessionId },
        { signal: abortController.signal }
      )) {
        const mapped = mapExecOutput(output)
        if (mapped.exit || mapped.error) sawTerminal = true
        await callback(mapped)
      }
      // Stream ended normally
      await callback({ state: { status: 'TERMINATED', message: 'Stream ended' } })
    } catch (error) {
      if (!abortController.signal.aborted && !sawTerminal) {
        console.error('[GrpcWebAdapter] watchExecOutput error:', error)
      }
      if (!abortController.signal.aborted && !sawTerminal) {
        await callback({
          error: {
            errorCode: 'STREAM_INTERRUPTED',
            message: error instanceof Error ? error.message : 'Unknown error',
            recoverable: false,
          },
        })
      }
    } finally {
      activeStreams.delete(abortController)
    }
  })()

  return () => {
    abortController.abort()
    activeStreams.delete(abortController)
  }
}

export async function closeExecSession(
  client: Client<typeof SessionService>,
  sessionId: string,
  signal?: AbortSignal,
): Promise<{ success: boolean; message?: string }> {
  const response = await client.closeExecSession({ sessionId }, { signal })
  return { success: response.success, message: response.message || undefined }
}

// ============================================================
// DiscoveryService - API groups
// ============================================================

export async function getApiGroups(
  client: Client<typeof DiscoveryService>,
  clusterId: string
): Promise<ApiGroupsResponse> {
  const response = await client.getApiGroups({ clusterId })
  return {
    groups: response.groups.map(g => ({ name: g.name, version: g.version, resourceCount: g.resourceCount })),
    updatedAt: response.updatedAt ? timestampDate(response.updatedAt).toISOString() : undefined,
  }
}

// ============================================================
// DiscoveryService - Topology
// ============================================================

export async function getTopology(
  client: Client<typeof DiscoveryService>,
  request: GetTopologyRequest,
  signal?: AbortSignal,
): Promise<GetTopologyResponse> {
  const grpcRequest = {
    resource: {
      clusterId: request.clusterId,
      namespace: request.namespace,
      resourceType: request.resourceType,
      name: request.name,
    },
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
  }

  console.log('[grpcWeb] getTopology request:', JSON.stringify(grpcRequest, null, 2))

  const response = await client.getTopology(grpcRequest, { signal })

  console.log('[grpcWeb] getTopology response: nodes=%d, edges=%d, errors=%d',
    response.graph?.nodes.length ?? 0,
    response.graph?.edges.length ?? 0,
    response.errors.length
  )

  return {
    graph: response.graph ? mapTopologyGraph(response.graph) : null,
    errors: response.errors.map(e => mapTopologyError(e)),
    policyCheck: response.policyCheck && {
      failures: response.policyCheck.failures, ignored: response.policyCheck.ignored,
    },
  }
}

// ============================================================
// AuthService - Permissions Report
// ============================================================

export async function getAllPermissions(
  client: Client<typeof AuthService>,
  clusterId: string,
  namespacesOnly: string[] = [],
): Promise<AllPermissionsResponse> {
  const response = await client.getAllPermissions({ clusterId, namespaces: namespacesOnly })

  const namespaces: Record<string, PermissionSet> = {}
  for (const [ns, ps] of Object.entries(response.namespaces)) {
    namespaces[ns] = mapPermissionSet(ps)
  }

  return {
    clusterScope: mapPermissionSet(response.clusterScope),
    namespaces,
    namespaceCount: response.namespaceCount,
    uncheckedNamespaces: [...response.uncheckedNamespaces],
    namespacesLimited: response.namespacesLimited,
    namespacesTruncated: response.namespacesTruncated,
    namespacesProblem: response.namespacesProblem,
  }
}

export async function getPermissionsSummary(
  client: Client<typeof AuthService>,
  clusterId: string
): Promise<PermissionsSummaryResponse> {
  const response = await client.getPermissionsSummary({ clusterId })
  return { clusterScope: mapPermissionSet(response.clusterScope) }
}

// One SelfSubjectAccessReview for the create form.
export async function checkCreateAccess(
  client: Client<typeof AuthService>,
  request: CreateAccessRequest
): Promise<CreateAccessResponse> {
  const response = await client.checkCreateAccess(request)
  return { allowed: response.allowed, reason: response.reason }
}

// Namespace scope: Desktop only — Scout answers FAILED_PRECONDITION
// on Server, and the frontend never calls these in a browser. Kept for
// adapter parity.
export async function setNamespaceScope(
  client: Client<typeof AuthService>,
  clusterId: string,
  namespaces: string[]
): Promise<NamespaceScope> {
  return mapNamespaceScope(await client.setNamespaceScope({ clusterId, namespaces }))
}

export async function getNamespaceScope(
  client: Client<typeof AuthService>,
  clusterId: string,
  refresh: boolean
): Promise<NamespaceScope> {
  return mapNamespaceScope(await client.getNamespaceScope({ clusterId, refresh }))
}
