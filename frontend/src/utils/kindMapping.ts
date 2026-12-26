/**
 * kindMapping.ts — Shared Kind ↔ ResourceType mapping.
 *
 * Converts K8s Kind (singular, PascalCase) to resourceType (plural, lowercase).
 * Used by ResourceInfoBar (owner navigation), TopologyTab, ManifestExportDialog.
 * Single source of truth — no duplicates elsewhere.
 */

export const GATEWAY_API_GROUP = 'gateway.networking.k8s.io'

export const KIND_TO_RESOURCE: Record<string, string> = {
  // Core resources
  Pod: 'pods',
  Service: 'services',
  ConfigMap: 'configmaps',
  Secret: 'secrets',
  ServiceAccount: 'serviceaccounts',
  PersistentVolumeClaim: 'persistentvolumeclaims',
  PersistentVolume: 'persistentvolumes',
  Namespace: 'namespaces',
  Node: 'nodes',
  // Apps resources
  Deployment: 'deployments',
  ReplicaSet: 'replicasets',
  StatefulSet: 'statefulsets',
  DaemonSet: 'daemonsets',
  // Batch resources
  Job: 'jobs',
  CronJob: 'cronjobs',
  // Networking resources
  Ingress: 'ingresses',
  IngressClass: 'ingressclasses',
  NetworkPolicy: 'networkpolicies',
  EndpointSlice: 'endpointslices',
  // Gateway API: by the full key, Istio has a "gateways" too
  GatewayClass: `${GATEWAY_API_GROUP}.gatewayclasses`,
  Gateway: `${GATEWAY_API_GROUP}.gateways`,
  ListenerSet: `${GATEWAY_API_GROUP}.listenersets`,
  HTTPRoute: `${GATEWAY_API_GROUP}.httproutes`,
  GRPCRoute: `${GATEWAY_API_GROUP}.grpcroutes`,
  TLSRoute: `${GATEWAY_API_GROUP}.tlsroutes`,
  TCPRoute: `${GATEWAY_API_GROUP}.tcproutes`,
  UDPRoute: `${GATEWAY_API_GROUP}.udproutes`,
  // RBAC resources
  Role: 'roles',
  ClusterRole: 'clusterroles',
  RoleBinding: 'rolebindings',
  ClusterRoleBinding: 'clusterrolebindings',
  // Admission resources
  ValidatingWebhookConfiguration: 'validatingwebhookconfigurations',
  MutatingWebhookConfiguration: 'mutatingwebhookconfigurations',
  // Storage resources
  StorageClass: 'storageclasses',
  // Autoscaling resources
  HorizontalPodAutoscaler: 'horizontalpodautoscalers',
  // Policy resources
  PodDisruptionBudget: 'poddisruptionbudgets',
}

/**
 * Convert K8s Kind to resourceType for routing.
 * Falls back to lowercase+s for unknown kinds.
 */
export function kindToResourceType(kind: string): string {
  return KIND_TO_RESOURCE[kind] ?? kind.toLowerCase() + 's'
}
