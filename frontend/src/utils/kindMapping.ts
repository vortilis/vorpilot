/**
 * kindMapping.ts — Shared Kind ↔ ResourceType mapping.
 *
 * Converts K8s Kind (singular, PascalCase) to resourceType (plural, lowercase).
 * Used by ResourceInfoBar (owner navigation), TopologyTab, ManifestExportDialog.
 * Single source of truth — no duplicates elsewhere.
 */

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
