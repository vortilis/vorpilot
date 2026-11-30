/**
 * Unary port-forward calls of the open proto for the browser transport:
 * whether a target can be forwarded, its ports, the sessions and Close.
 * Creating a session is not here: in a browser only remote port-forward
 * exists, and an extension that brings it adds createPortForward
 * (adapterParts).
 */
import type { Client } from '@connectrpc/connect'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import type { SessionService } from '@/gen/scout/v1/session_pb.js'
import type {
  CanPortForwardResult,
  CloseSessionResult,
  ExposedPort,
  PortForwardSessionInfo,
  ResolvedServiceEndpoints,
} from './types-core'

function target(targetType: string, targetName: string) {
  return targetType === 'pod'
    ? { case: 'podName' as const, value: targetName }
    : { case: 'serviceName' as const, value: targetName }
}

export async function canPortForward(
  client: Client<typeof SessionService>,
  clusterId: string,
  namespace: string,
  targetType: string,
  targetName: string,
): Promise<CanPortForwardResult> {
  const response = await client.canPortForward({
    clusterName: clusterId,
    namespace,
    target: target(targetType, targetName),
  })
  return {
    canForward: response.canForward,
    reason: response.reason || undefined,
    availablePods: response.availablePods.map((pod) => ({
      podName: pod.podName,
      podIP: pod.podIp,
      isReady: pod.isReady,
    })),
  }
}

export async function getExposedPorts(
  client: Client<typeof SessionService>,
  clusterId: string,
  namespace: string,
  targetType: string,
  targetName: string,
): Promise<ExposedPort[]> {
  const response = await client.listExposedPorts({
    clusterName: clusterId,
    namespace,
    target: target(targetType, targetName),
  })
  return response.ports.map((port) => ({
    port: port.port,
    protocol: port.protocol,
    name: port.name || undefined,
    containerName: port.containerName || undefined,
    targetPort: port.targetPort || undefined,
  }))
}

export async function resolveServiceEndpoints(
  client: Client<typeof SessionService>,
  clusterId: string,
  namespace: string,
  serviceName: string,
): Promise<ResolvedServiceEndpoints> {
  const response = await client.resolveServiceEndpoints({
    clusterName: clusterId,
    namespace,
    serviceName,
  })
  return {
    endpoints: response.endpoints.map((endpoint) => ({
      podName: endpoint.podName,
      podIP: endpoint.podIp,
      isReady: endpoint.isReady,
      nodeName: endpoint.nodeName || undefined,
      ports: endpoint.ports,
    })),
    serviceType: response.serviceType,
    clusterIP: response.clusterIp || undefined,
    externalIP: response.externalIp || undefined,
  }
}

export async function listPortForwardSessions(
  client: Client<typeof SessionService>,
  clusterId = '',
  namespace = '',
): Promise<PortForwardSessionInfo[]> {
  const response = await client.listPortForwardSessions({ clusterName: clusterId, namespace })
  return response.sessions.map((session) => ({
    sessionId: session.sessionId,
    clusterName: session.clusterName,
    namespace: session.namespace,
    targetType: session.targetType,
    targetName: session.targetName,
    localPort: session.localPort,
    podPort: session.podPort,
    mode: session.mode,
    remoteState: session.remoteState as PortForwardSessionInfo['remoteState'] || undefined,
    createdAt: session.createdAt ? timestampDate(session.createdAt) : undefined,
    healthStatus: session.healthStatus,
    lastHealthCheck: session.lastHealthCheck ? timestampDate(session.lastHealthCheck) : undefined,
    lastHealthy: session.lastHealthy ? timestampDate(session.lastHealthy) : undefined,
    healthError: session.healthError || undefined,
  }))
}

export async function closePortForwardSession(
  client: Client<typeof SessionService>,
  sessionId: string,
): Promise<CloseSessionResult> {
  const response = await client.closeSession({ sessionId })
  return { success: response.success, message: response.message || undefined }
}
