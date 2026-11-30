/**
 * detailDescriptorConfig.ts - Per-kind descriptor registry for detail view
 *
 * Defines which sections to render and which live subscriptions to create
 * for each K8s resource kind. Lookup by singular Kind (e.g., 'Pod', 'Deployment').
 *
 * After LiveDetail refactoring: 'pod-containers' subscription type has been removed.
 * Container cards are now rendered based on resource.kind === 'Pod' in GenericDetail.
 *
 * Architecture:
 * - SectionType: which static sections GenericDetail renders
 * - DetailSubscriptionType: which live subscriptions
 * - EnvSource: path to containers[] in manifest for parseContainerEnvs
 * - Fallback descriptor covers CRDs and unknown kinds
 *
 * Pattern: mirrors resourceViewConfig.ts (Record + lookup with fallback)
 */

// =============================================================================
// Types
// =============================================================================

/**
 * Static sections rendered from getManifest() data.
 * Sections rendered based on this list + data availability checks in GenericDetail.
 */
export type SectionType =
  // Always rendered by GenericDetail unconditionally (not checked via hasSection):
  // ResourceInfoBar (age/UID/owners), LabelsSection, AnnotationsSection.
  // 'labels' and 'annotations' are included in descriptors for documentation completeness only.
  | 'labels'        // always rendered (LabelsSection)
  | 'annotations'   // always rendered (AnnotationsSection)
  // Conditional sections — GenericDetail checks hasSection() + data availability
  | 'conditions'    // ConditionsSection — only if status.conditions present
  | 'data'          // DataSection — ConfigMap/Secret only
  | 'deployment-status'     // DeploymentStatusSection — replicas, strategy, selector
  | 'statefulset-status'   // StatefulSetStatusSection
  | 'daemonset-status'     // DaemonSetStatusSection
  | 'replicaset-status'    // ReplicaSetStatusSection
  | 'job-status'           // JobStatusSection
  | 'cronjob-status'       // CronJobStatusSection
  | 'template-containers'  // TemplateContainersSection — pod template container placeholders
  | 'workload-pods'   // EmbeddedPodsSection — embedded pods/jobs table (workload context)
  | 'node-pods'       // EmbeddedPodsSection on Node detail — shows namespace column
  | 'namespace-pods'  // EmbeddedPodsSection on Namespace detail — hides namespace column
  | 'volumes'                  // VolumesSection — parsed spec volumes list
  | 'tolerations'              // TolerationsSection — toleration chips
  | 'node-selector'            // NodeSelectorSection — nodeSelector chips + nodeAffinity note
  | 'volume-claim-templates'   // VolumeClaimTemplatesSection — StatefulSet VCT table
  | 'serviceaccount-status'            // ServiceAccountStatusSection
  | 'priorityclass-status'             // PriorityClassStatusSection
  | 'ingressclass-status'              // IngressClassStatusSection
  | 'storageclass-status'              // StorageClassStatusSection
  | 'replicationcontroller-status'     // ReplicationControllerStatusSection
  | 'csr-status'                       // CsrStatusSection
  | 'endpoints-subsets'                // EndpointsSubsetsSection
  | 'endpointslice-info'              // EndpointSliceSection
  | 'limitrange-limits'               // LimitRangeSection
  | 'resourcequota-usage'             // ResourceQuotaSection
  | 'csinode-drivers'                 // CSINodeSection
  | 'hpa-status'                       // HpaStatusSection — reference, replicas, behavior
  | 'hpa-metrics'                      // HpaMetricsSection — metrics table
  | 'pv-status'                        // PvStatusSection — capacity, access modes, reclaim, phase
  | 'pvc-status'                       // PvcStatusSection — phase, volume, capacity, access modes
  | 'pdb-status'                       // PdbStatusSection — min/max available, selector, status counts
  | 'ingress-tls'                      // IngressTlsSection — default backend + TLS secret/hosts
  | 'ingress-rules'                    // IngressRulesSection — routing rules table
  | 'policy-rules'                     // PolicyRulesSection — RBAC rules table + aggregationRule
  | 'subjects'                         // SubjectsSection — roleRef + subjects table
  | 'networkpolicy-rules'             // NetworkPolicyRulesSection — podSelector, policyTypes, ingress/egress
  | 'vpa-info'                         // VpaSection — target ref, update policy, container policies, recommendations
  // Webhook + Namespace related + Node lease sections
  | 'webhook-status'            // WebhookStatusSection — KPI grid
  | 'webhook-rules'             // WebhookRulesSection — per-webhook table
  | 'namespace-quotas'          // NamespaceQuotaSection — listResources('resourcequotas')
  | 'namespace-limitranges'     // NamespaceLimitRangesSection — listResources('limitranges')
  | 'node-lease'                // NodeLeaseSection — getResource from kube-node-lease
  // Complex filtering / live subscription sections
  | 'service-endpoints'        // ServiceEndpointsSection — live EndpointSlices for Service
  | 'deployment-replicasets'   // ReplicaSetsSection — owned RS with New/Old classification
  | 'pvc-pods'                 // UsingPodsSection — pods mounting this PVC
  // Partial resource KPI/table sections
  | 'pod-status'            // PodStatusSection — phase, QoS, node, IPs, start time
  | 'service-status'        // ServiceStatusSection — type, clusterIP, ports, selector
  | 'node-status'           // NodeStatusSection — addresses, OS, kernel, runtime, kubelet
  | 'node-capacity'         // NodeCapacitySection — capacity vs allocatable table
  | 'node-taints'           // TaintsSection — taints chips table
  | 'namespace-status'      // NamespaceStatusSection — phase (auto-compact)
  | 'secret-status'         // SecretStatusSection — type (auto-compact)
  // Usage over time from the cluster's metrics store (self-hides without one)
  | 'usage-history'         // UsageHistorySection — CPU / memory / disk / claim fill charts
  | 'spec-tree'     // YamlSection(Spec)
  | 'status-tree'   // YamlSection(Status)

/**
 * Live subscriptions created by useDetailSubscriptions.
 */
export type DetailSubscriptionType =
  | 'events'          // WatchResourceEvents for this resource

/**
 * Determines the path to containers[] in manifest for parseContainerEnvs.
 * - 'pod'             → spec.containers
 * - 'podTemplate'     → spec.template.spec.containers
 * - 'cronJobTemplate' → spec.jobTemplate.spec.template.spec.containers
 */
export type EnvSource = 'pod' | 'podTemplate' | 'cronJobTemplate'

/**
 * K8s condition from status.conditions (standard K8s API shape).
 * Used by ConditionsSection and GenericDetail for conditions rendering.
 */
export interface K8sCondition {
  type: string
  status: 'True' | 'False' | 'Unknown' | string
  lastTransitionTime?: string
  reason?: string
  message?: string
}

/**
 * Descriptor for a resource kind: which sections to show and which subscriptions to create.
 */
export interface DetailDescriptor {
  /** Static sections to render (labels/annotations always rendered separately) */
  sections: SectionType[]
  /** Live subscriptions of the detail view (GenericDetail reads 'events') */
  subscriptions: DetailSubscriptionType[]
  /** Path to containers in manifest for EnvSection. undefined = no env section */
  envSource?: EnvSource
}

// =============================================================================
// Registry
// =============================================================================

/**
 * Per-kind descriptor registry.
 * Key: singular Kind from resource.kind (e.g., 'Pod', 'Deployment').
 */
const DETAIL_DESCRIPTORS: Record<string, DetailDescriptor> = {
  // --------------------------------------------------------------------------
  // Pod — full set (container cards driven by resource.kind check in GenericDetail)
  // --------------------------------------------------------------------------
  Pod: {
    sections: ['labels', 'annotations',
               'pod-status',
               'usage-history',
               'conditions',
               'volumes', 'tolerations', 'node-selector',
               'spec-tree', 'status-tree'],
    subscriptions: ['events'],
    envSource: 'pod',
  },

  // --------------------------------------------------------------------------
  // Workloads — events + template containers
  // --------------------------------------------------------------------------
  Deployment: {
    sections: ['labels', 'annotations', 'deployment-status',
               'deployment-replicasets',
               'usage-history',
               'template-containers', 'workload-pods', 'conditions',
               'volumes', 'tolerations', 'node-selector',
               'spec-tree', 'status-tree'],
    subscriptions: ['events'],
    envSource: 'podTemplate',
  },
  StatefulSet: {
    sections: ['labels', 'annotations', 'statefulset-status', 'usage-history', 'template-containers', 'workload-pods', 'conditions',
               'volumes', 'tolerations', 'node-selector',
               'volume-claim-templates',
               'spec-tree', 'status-tree'],
    subscriptions: ['events'],
    envSource: 'podTemplate',
  },
  DaemonSet: {
    sections: ['labels', 'annotations', 'daemonset-status', 'usage-history', 'template-containers', 'workload-pods', 'conditions',
               'volumes', 'tolerations', 'node-selector',
               'spec-tree', 'status-tree'],
    subscriptions: ['events'],
    envSource: 'podTemplate',
  },
  ReplicaSet: {
    sections: ['labels', 'annotations', 'replicaset-status', 'usage-history', 'template-containers', 'workload-pods', 'conditions',
               'volumes', 'tolerations', 'node-selector',
               'spec-tree', 'status-tree'],
    subscriptions: ['events'],
    envSource: 'podTemplate',
  },
  Job: {
    sections: ['labels', 'annotations', 'job-status', 'usage-history', 'template-containers', 'workload-pods', 'conditions',
               'volumes', 'tolerations', 'node-selector',
               'spec-tree', 'status-tree'],
    subscriptions: ['events'],
    envSource: 'podTemplate',
  },

  // --------------------------------------------------------------------------
  // CronJob — deep jobTemplate path for template containers
  // --------------------------------------------------------------------------
  CronJob: {
    sections: ['labels', 'annotations', 'cronjob-status', 'usage-history', 'template-containers', 'workload-pods', 'conditions',
               'volumes', 'tolerations', 'node-selector',
               'spec-tree', 'status-tree'],
    subscriptions: ['events'],
    envSource: 'cronJobTemplate',
  },

  // --------------------------------------------------------------------------
  // ConfigMap / Secret — data section, no conditions, no spec/status
  // --------------------------------------------------------------------------
  ConfigMap: {
    sections: ['labels', 'annotations', 'data'],
    subscriptions: [],
  },
  Secret: {
    sections: ['labels', 'annotations',
               'secret-status',
               'data'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // Service — no conditions, no env, events only
  // --------------------------------------------------------------------------
  Service: {
    sections: ['labels', 'annotations',
               'service-status',
               'service-endpoints',
               'workload-pods', 'spec-tree', 'status-tree'],
    subscriptions: ['events'],
  },

  // --------------------------------------------------------------------------
  // Node — conditions yes, no env, events only
  // --------------------------------------------------------------------------
  Node: {
    sections: ['labels', 'annotations',
               'node-status',
               'node-capacity',
               'usage-history',
               'node-taints',
               'node-lease',
               'node-pods', 'conditions', 'spec-tree', 'status-tree'],
    subscriptions: ['events'],
  },

  // --------------------------------------------------------------------------
  // Namespace — embedded pods table, conditions, events
  // --------------------------------------------------------------------------
  Namespace: {
    sections: ['labels', 'annotations',
               'namespace-status',
               'usage-history',
               'namespace-pods',
               'namespace-quotas',
               'namespace-limitranges',
               'conditions', 'spec-tree', 'status-tree'],
    subscriptions: ['events'],
  },

  // --------------------------------------------------------------------------
  // ServiceAccount — image pull secrets, mountable secrets
  // --------------------------------------------------------------------------
  ServiceAccount: {
    sections: ['labels', 'annotations', 'serviceaccount-status', 'spec-tree'],
    subscriptions: ['events'],
  },

  // --------------------------------------------------------------------------
  // ReplicationController — legacy workload, dedicated compute for flat spec.selector
  // --------------------------------------------------------------------------
  ReplicationController: {
    sections: ['labels', 'annotations', 'replicationcontroller-status', 'conditions',
               'spec-tree', 'status-tree'],
    subscriptions: ['events'],
  },

  // --------------------------------------------------------------------------
  // PriorityClass — scheduling priority
  // --------------------------------------------------------------------------
  PriorityClass: {
    sections: ['labels', 'annotations', 'priorityclass-status', 'spec-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // IngressClass — ingress controller binding
  // --------------------------------------------------------------------------
  IngressClass: {
    sections: ['labels', 'annotations', 'ingressclass-status', 'spec-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // StorageClass — provisioner and volume parameters
  // --------------------------------------------------------------------------
  StorageClass: {
    sections: ['labels', 'annotations', 'storageclass-status', 'spec-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // CertificateSigningRequest — signer, requestor, approval status, usages
  // --------------------------------------------------------------------------
  CertificateSigningRequest: {
    sections: ['labels', 'annotations', 'csr-status', 'conditions',
               'spec-tree', 'status-tree'],
    subscriptions: ['events'],
  },

  // --------------------------------------------------------------------------
  // Endpoints — subsets with addresses and ports
  // --------------------------------------------------------------------------
  Endpoints: {
    sections: ['labels', 'annotations', 'endpoints-subsets'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // EndpointSlice — typed endpoints with conditions
  // --------------------------------------------------------------------------
  EndpointSlice: {
    sections: ['labels', 'annotations', 'endpointslice-info'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // LimitRange — per-type resource limits table
  // --------------------------------------------------------------------------
  LimitRange: {
    sections: ['labels', 'annotations', 'limitrange-limits', 'spec-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // ResourceQuota — scopes + resource used/hard
  // --------------------------------------------------------------------------
  ResourceQuota: {
    sections: ['labels', 'annotations', 'resourcequota-usage', 'spec-tree', 'status-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // CSINode — per-driver registration info
  // --------------------------------------------------------------------------
  CSINode: {
    sections: ['labels', 'annotations', 'csinode-drivers', 'spec-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // HorizontalPodAutoscaler — autoscaling/v2 (and v1 fallback)
  // --------------------------------------------------------------------------
  HorizontalPodAutoscaler: {
    sections: ['labels', 'annotations', 'hpa-status', 'hpa-metrics',
               'conditions', 'spec-tree', 'status-tree'],
    subscriptions: ['events'],
  },

  // --------------------------------------------------------------------------
  // PersistentVolume — capacity, access modes, source, claim ref
  // --------------------------------------------------------------------------
  PersistentVolume: {
    sections: ['labels', 'annotations', 'pv-status', 'conditions',
               'spec-tree', 'status-tree'],
    subscriptions: ['events'],
  },

  // --------------------------------------------------------------------------
  // PersistentVolumeClaim — phase, volume, capacity, access modes
  // --------------------------------------------------------------------------
  PersistentVolumeClaim: {
    sections: ['labels', 'annotations', 'pvc-status',
               'usage-history',
               'pvc-pods',
               'conditions', 'spec-tree', 'status-tree'],
    subscriptions: ['events'],
  },

  // --------------------------------------------------------------------------
  // PodDisruptionBudget — min/max available, status counts
  // --------------------------------------------------------------------------
  PodDisruptionBudget: {
    sections: ['labels', 'annotations', 'pdb-status', 'conditions',
               'spec-tree', 'status-tree'],
    subscriptions: ['events'],
  },

  // --------------------------------------------------------------------------
  // Ingress — TLS + routing rules as separate sections
  // --------------------------------------------------------------------------
  Ingress: {
    sections: ['labels', 'annotations', 'ingress-tls', 'ingress-rules',
               'spec-tree', 'status-tree'],
    subscriptions: ['events'],
  },

  // --------------------------------------------------------------------------
  // Role — RBAC policy rules
  // --------------------------------------------------------------------------
  Role: {
    sections: ['labels', 'annotations', 'policy-rules', 'spec-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // ClusterRole — RBAC policy rules + aggregation
  // --------------------------------------------------------------------------
  ClusterRole: {
    sections: ['labels', 'annotations', 'policy-rules', 'spec-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // RoleBinding — roleRef + subjects
  // --------------------------------------------------------------------------
  RoleBinding: {
    sections: ['labels', 'annotations', 'subjects', 'spec-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // ClusterRoleBinding — roleRef + subjects (no namespace on subjects, same component)
  // --------------------------------------------------------------------------
  ClusterRoleBinding: {
    sections: ['labels', 'annotations', 'subjects', 'spec-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // NetworkPolicy — podSelector, policyTypes, ingress/egress rules
  // --------------------------------------------------------------------------
  NetworkPolicy: {
    sections: ['labels', 'annotations', 'networkpolicy-rules', 'spec-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // VerticalPodAutoscaler — CRD, no standard conditions, spec/status tree for debugging
  // --------------------------------------------------------------------------
  VerticalPodAutoscaler: {
    sections: ['labels', 'annotations', 'vpa-info', 'spec-tree', 'status-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // ValidatingWebhookConfiguration — webhook KPI + rules table
  // --------------------------------------------------------------------------
  ValidatingWebhookConfiguration: {
    sections: ['labels', 'annotations', 'webhook-status', 'webhook-rules', 'spec-tree'],
    subscriptions: [],
  },

  // --------------------------------------------------------------------------
  // MutatingWebhookConfiguration — webhook KPI + rules table (with reinvocationPolicy)
  // --------------------------------------------------------------------------
  MutatingWebhookConfiguration: {
    sections: ['labels', 'annotations', 'webhook-status', 'webhook-rules', 'spec-tree'],
    subscriptions: [],
  },
}

// =============================================================================
// Fallback descriptor
// =============================================================================

/**
 * Fallback descriptor for unknown kinds (CRDs, etc).
 * Shows conditions if present in status.conditions, plus spec/status trees.
 */
const DEFAULT_DESCRIPTOR: DetailDescriptor = {
  sections: ['labels', 'annotations', 'conditions', 'spec-tree', 'status-tree'],
  subscriptions: ['events'],
}

// =============================================================================
// Lookup
// =============================================================================

/**
 * Get detail descriptor for a resource kind.
 * Falls back to DEFAULT_DESCRIPTOR for unknown kinds.
 *
 * @param kind - Singular Kind from resource.kind (e.g., 'Pod', 'Deployment')
 */
export function getDetailDescriptor(kind: string): DetailDescriptor {
  return DETAIL_DESCRIPTORS[kind] ?? DEFAULT_DESCRIPTOR
}
