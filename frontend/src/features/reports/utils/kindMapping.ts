/**
 * Topology-specific Kind mapping utilities.
 *
 * Core kindToResourceType + KIND_TO_RESOURCE re-exported from shared util.
 * Topology-specific sets (TOPOLOGY_ALLOWED_KINDS, virtual nodes) defined here.
 */

import { parseResourceKey } from '@/stores/discoveryStore'

// Re-export shared kind mapping (single source of truth)
export { KIND_TO_RESOURCE, kindToResourceType } from '@/utils/kindMapping'
import { KIND_TO_RESOURCE } from '@/utils/kindMapping'

/**
 * Allowed entry points for topology graph.
 * Must match scout's allowedEntryPoints in builder.go
 */
export const TOPOLOGY_ALLOWED_KINDS = new Set([
  // Workloads
  'Deployment',
  'StatefulSet',
  'DaemonSet',
  'ReplicaSet',
  'CronJob',
  'Job',
  'Pod',
  // Network
  'Service',
  'Ingress',
  'IngressClass',
  'NetworkPolicy',
  'EndpointSlice',
  'GatewayClass',
  'Gateway',
  'ListenerSet',
  'HTTPRoute',
  'GRPCRoute',
  'TLSRoute',
  'TCPRoute',
  'UDPRoute',
  // Config
  'ConfigMap',
  'Secret',
  // Storage
  'PersistentVolumeClaim',
  'PersistentVolume',
  'StorageClass',
  // Identity/RBAC
  'ServiceAccount',
  'Role',
  'ClusterRole',
  'RoleBinding',
  'ClusterRoleBinding',
  // Admission
  'ValidatingWebhookConfiguration',
  'MutatingWebhookConfiguration',
  // Scaling
  'HorizontalPodAutoscaler',
  'PodDisruptionBudget',
])

/**
 * Allowed resource types (plural) for topology.
 * Derived from TOPOLOGY_ALLOWED_KINDS.
 */
export const TOPOLOGY_ALLOWED_RESOURCE_TYPES = new Set(
  [...TOPOLOGY_ALLOWED_KINDS].map(kind => KIND_TO_RESOURCE[kind] ?? kind.toLowerCase() + 's')
)

/**
 * Check if a resource type supports topology visualization
 * @param resourceType - Plural resource type or full key (e.g., "deployments", "apps.deployments")
 * @returns true if topology is available for this resource type
 */
export function isTopologyAvailable(resourceType: string): boolean {
  // Extract simple name from full key (e.g., 'apps.deployments' → 'deployments');
  // the Gateway API's types are listed by the full key
  const { name } = parseResourceKey(resourceType)
  return TOPOLOGY_ALLOWED_RESOURCE_TYPES.has(name) || TOPOLOGY_ALLOWED_RESOURCE_TYPES.has(resourceType)
}

/**
 * Virtual node kinds that don't correspond to real K8s resources.
 * These nodes are created by Scout for visualization purposes.
 */
export const VIRTUAL_NODE_KINDS = new Set([
  'External', // External endpoints (LB IPs, manual endpoints)
])

/**
 * Check if a kind represents a virtual node (not a real K8s resource)
 * @param kind - K8s Kind or virtual kind
 * @returns true if this is a virtual node that cannot be navigated to
 */
export function isVirtualNode(kind: string): boolean {
  return VIRTUAL_NODE_KINDS.has(kind)
}
