/**
 * manifestTemplates.ts - Kubernetes resource template generators.
 *
 * Each function returns a plain object representing a K8s resource.
 * Used by manifestGenerator.ts to compose multi-document manifests.
 *
 * NOTE: Types are defined here to avoid circular dependency with manifestGenerator.ts
 */

// ═══════════════════════════════════════════════════════════════════════════
// Types (exported for use in manifestGenerator.ts and dialog)
// ═══════════════════════════════════════════════════════════════════════════

export type WorkloadType = 'Deployment' | 'StatefulSet' | 'DaemonSet'
export type ServiceType = 'ClusterIP' | 'NodePort' | 'LoadBalancer'

export interface ManifestGeneratorConfig {
  name: string
  namespace: string
  selector: string
  workloadType: WorkloadType
  includeService: boolean
  serviceType: ServiceType
  includeServiceAccount: boolean
  includeRbac: boolean
  includePvc: boolean
}

// ═══════════════════════════════════════════════════════════════════════════
// Constants
// ═══════════════════════════════════════════════════════════════════════════

const CONTAINER_IMAGE = 'ubuntu:22.04'
const CONTAINER_COMMAND = ['sleep', 'infinity']
const CONTAINER_PORT = 8080
const SERVICE_PORT = 80

const RESOURCE_LIMITS = {
  cpu: '100m',
  memory: '128Mi',
}

const RESOURCE_REQUESTS = {
  cpu: '10m',
  memory: '32Mi',
}

// ═══════════════════════════════════════════════════════════════════════════
// Base Resources
// ═══════════════════════════════════════════════════════════════════════════

export function generateNamespace(namespace: string): object {
  return {
    apiVersion: 'v1',
    kind: 'Namespace',
    metadata: { name: namespace },
  }
}

export function generateServiceAccount(config: ManifestGeneratorConfig): object {
  const metadata: Record<string, string> = { name: config.name }
  if (config.namespace) metadata.namespace = config.namespace

  return {
    apiVersion: 'v1',
    kind: 'ServiceAccount',
    metadata,
  }
}

// ═══════════════════════════════════════════════════════════════════════════
// RBAC Resources
// ═══════════════════════════════════════════════════════════════════════════

export function generateRole(config: ManifestGeneratorConfig): object {
  const metadata: Record<string, string> = { name: config.name }
  if (config.namespace) metadata.namespace = config.namespace

  return {
    apiVersion: 'rbac.authorization.k8s.io/v1',
    kind: 'Role',
    metadata,
    rules: [
      {
        apiGroups: [''],
        resources: ['pods', 'services', 'configmaps', 'secrets'],
        verbs: ['get', 'list', 'watch'],
      },
      {
        apiGroups: ['apps'],
        resources: ['deployments', 'statefulsets', 'daemonsets'],
        verbs: ['get', 'list', 'watch'],
      },
    ],
  }
}

export function generateRoleBinding(config: ManifestGeneratorConfig): object {
  const metadata: Record<string, string> = { name: config.name }
  if (config.namespace) metadata.namespace = config.namespace

  const subject: Record<string, string> = {
    kind: 'ServiceAccount',
    name: config.name,
  }
  if (config.namespace) subject.namespace = config.namespace

  return {
    apiVersion: 'rbac.authorization.k8s.io/v1',
    kind: 'RoleBinding',
    metadata,
    roleRef: {
      apiGroup: 'rbac.authorization.k8s.io',
      kind: 'Role',
      name: config.name,
    },
    subjects: [subject],
  }
}

// ═══════════════════════════════════════════════════════════════════════════
// Storage Resources
// ═══════════════════════════════════════════════════════════════════════════

export function generatePvc(config: ManifestGeneratorConfig): object {
  const metadata: Record<string, string> = { name: `${config.name}-data` }
  if (config.namespace) metadata.namespace = config.namespace

  return {
    apiVersion: 'v1',
    kind: 'PersistentVolumeClaim',
    metadata,
    spec: {
      accessModes: ['ReadWriteOnce'],
      resources: {
        requests: { storage: '1Gi' },
      },
    },
  }
}

// ═══════════════════════════════════════════════════════════════════════════
// Workload Resources
// ═══════════════════════════════════════════════════════════════════════════

/** Build container spec (shared by all workloads) */
function buildContainerSpec(config: ManifestGeneratorConfig): object {
  const container: Record<string, unknown> = {
    name: config.name,
    image: CONTAINER_IMAGE,
    command: CONTAINER_COMMAND,
    ports: [{ containerPort: CONTAINER_PORT }],
    resources: {
      limits: RESOURCE_LIMITS,
      requests: RESOURCE_REQUESTS,
    },
  }

  // Add volume mount if PVC enabled (for Deployment/DaemonSet)
  if (config.includePvc && config.workloadType !== 'StatefulSet') {
    container.volumeMounts = [{ name: 'data', mountPath: '/data' }]
  }

  return container
}

/** Build pod spec (shared by all workloads) */
function buildPodSpec(config: ManifestGeneratorConfig): object {
  const spec: Record<string, unknown> = {
    containers: [buildContainerSpec(config)],
  }

  // Add ServiceAccount if needed
  if (config.includeServiceAccount || config.includeRbac) {
    spec.serviceAccountName = config.name
  }

  // Add volume for PVC (Deployment/DaemonSet only)
  if (config.includePvc && config.workloadType !== 'StatefulSet') {
    spec.volumes = [
      {
        name: 'data',
        persistentVolumeClaim: { claimName: `${config.name}-data` },
      },
    ]
  }

  return spec
}

export function generateDeployment(config: ManifestGeneratorConfig): object {
  const metadata: Record<string, string> = { name: config.name }
  if (config.namespace) metadata.namespace = config.namespace

  return {
    apiVersion: 'apps/v1',
    kind: 'Deployment',
    metadata,
    spec: {
      replicas: 1,
      selector: { matchLabels: { app: config.selector } },
      template: {
        metadata: { labels: { app: config.selector } },
        spec: buildPodSpec(config),
      },
    },
  }
}

export function generateStatefulSet(config: ManifestGeneratorConfig): object {
  // Build base pod spec, then override containers if PVC needed
  // (StatefulSet volumeMounts reference volumeClaimTemplates by name)
  const basePodSpec = buildPodSpec(config)
  const podSpec = config.includePvc
    ? {
        ...basePodSpec,
        containers: [
          {
            ...buildContainerSpec(config),
            volumeMounts: [{ name: 'data', mountPath: '/data' }],
          },
        ],
      }
    : basePodSpec

  const spec: Record<string, unknown> = {
    serviceName: config.name,
    replicas: 1,
    selector: { matchLabels: { app: config.selector } },
    template: {
      metadata: { labels: { app: config.selector } },
      spec: podSpec,
    },
  }

  // StatefulSet: PVC as volumeClaimTemplates
  if (config.includePvc) {
    spec.volumeClaimTemplates = [
      {
        metadata: { name: 'data' },
        spec: {
          accessModes: ['ReadWriteOnce'],
          resources: { requests: { storage: '1Gi' } },
        },
      },
    ]
  }

  const metadata: Record<string, string> = { name: config.name }
  if (config.namespace) metadata.namespace = config.namespace

  return {
    apiVersion: 'apps/v1',
    kind: 'StatefulSet',
    metadata,
    spec,
  }
}

export function generateDaemonSet(config: ManifestGeneratorConfig): object {
  const metadata: Record<string, string> = { name: config.name }
  if (config.namespace) metadata.namespace = config.namespace

  return {
    apiVersion: 'apps/v1',
    kind: 'DaemonSet',
    metadata,
    spec: {
      selector: { matchLabels: { app: config.selector } },
      template: {
        metadata: { labels: { app: config.selector } },
        spec: buildPodSpec(config),
      },
    },
  }
}

// ═══════════════════════════════════════════════════════════════════════════
// Networking Resources
// ═══════════════════════════════════════════════════════════════════════════

export function generateService(config: ManifestGeneratorConfig): object {
  const metadata: Record<string, string> = { name: config.name }
  if (config.namespace) metadata.namespace = config.namespace

  return {
    apiVersion: 'v1',
    kind: 'Service',
    metadata,
    spec: {
      type: config.serviceType,
      selector: { app: config.selector },
      ports: [
        {
          port: SERVICE_PORT,
          targetPort: CONTAINER_PORT,
        },
      ],
    },
  }
}
