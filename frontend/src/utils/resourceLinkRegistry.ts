/**
 * resourceLinkRegistry.ts -- Registry-based resource link resolution for detail pages.
 *
 * Three registries map known patterns to target resource kinds:
 * - KPI_REF_MAP: (resourceType, label) -> kind + parse strategy
 * - VOLUME_REF_KIND: volume type -> kind
 * - ENV_REF_KIND: env source -> kind
 *
 * Convention fallback: if KPI label matches a key in KIND_TO_RESOURCE, auto-link.
 * CLUSTER_SCOPED_KINDS: ensures cluster-scoped targets omit namespace from navigation.
 * Pure functions, no Vue dependency.
 */
import { KIND_TO_RESOURCE } from './kindMapping'

// =============================================================================
// Types
// =============================================================================

/** Resolved navigation target for a resource reference */
export interface ResourceLink {
  kind: string
  name: string
  namespace?: string
}

/** KPI registry entry: how to resolve a KPI value to a target resource */
interface KpiRefEntry {
  /** Target Kind (fixed). If absent, 'parse' determines it dynamically. */
  kind?: string
  /** Parse strategy for extracting name/kind from value string */
  parse?: 'ns/name' | 'kind/name'
  /** When true, value is a comma-separated list of names (chips mode) */
  chips?: boolean
}

// =============================================================================
// Cluster-scoped resources (no namespace in navigation)
// =============================================================================

/**
 * Kinds that are cluster-scoped (not namespaced).
 * When navigating to these, namespace must be omitted from the route query.
 * Used by all resolvers to strip namespace before returning ResourceLink.
 */
const CLUSTER_SCOPED_KINDS = new Set([
  'Node', 'Namespace', 'PersistentVolume', 'StorageClass',
  'ClusterRole', 'ClusterRoleBinding', 'IngressClass',
  'PriorityClass', 'ValidatingWebhookConfiguration', 'MutatingWebhookConfiguration',
])

/** Strip namespace for cluster-scoped kinds */
function scopedNamespace(kind: string, namespace?: string): string | undefined {
  return CLUSTER_SCOPED_KINDS.has(kind) ? undefined : namespace
}

// =============================================================================
// Registries
// =============================================================================

/**
 * KPI reference map: { resourceType: { kpiLabel: KpiRefEntry } }
 * Only entries where label != Kind need to be registered.
 * Convention fallback handles label=Kind automatically.
 */
const KPI_REF_MAP: Record<string, Record<string, KpiRefEntry>> = {
  pods:                     { 'Node': { kind: 'Node' } },
  statefulsets:             { 'Service': { kind: 'Service' } },
  persistentvolumes: {
    'Claim': { kind: 'PersistentVolumeClaim', parse: 'ns/name' },
    'StorageClass': { kind: 'StorageClass' },
  },
  persistentvolumeclaims: {
    'Volume': { kind: 'PersistentVolume' },
    'StorageClass': { kind: 'StorageClass' },
  },
  horizontalpodautoscalers: { 'Target': { parse: 'kind/name' } },
  serviceaccounts:          { 'Pull Secret Names': { kind: 'Secret', chips: true } },
}

/** Volume type -> target Kind (fixed mapping) */
const VOLUME_REF_KIND: Record<string, string> = {
  configMap: 'ConfigMap',
  secret: 'Secret',
  pvc: 'PersistentVolumeClaim',
}

/** Env source -> target Kind (fixed mapping) */
const ENV_REF_KIND: Record<string, string> = {
  configMap: 'ConfigMap',
  secret: 'Secret',
  'envFrom-configMap': 'ConfigMap',
  'envFrom-secret': 'Secret',
}

// =============================================================================
// Resolvers
// =============================================================================

/**
 * Resolve a KPI value to a navigation link.
 *
 * Lookup order:
 * 1. Exact match in KPI_REF_MAP[resourceType][label]
 * 2. Convention fallback: label matches a key in KIND_TO_RESOURCE
 *
 * Returns null if no link can be resolved or value is empty/dash.
 * Automatically strips namespace for cluster-scoped target kinds.
 */
export function resolveKpiRef(
  resourceType: string,
  label: string,
  value: string,
  namespace?: string,
): ResourceLink | null {
  if (!value || value === '—' || value === '\u2014') return null

  // 1. Exact registry match
  const entry = KPI_REF_MAP[resourceType]?.[label]
  if (entry) {
    return parseKpiEntry(entry, value, namespace)
  }

  // 2. Convention fallback: label matches Kind in KIND_TO_RESOURCE
  if (label in KIND_TO_RESOURCE) {
    return { kind: label, name: value, namespace: scopedNamespace(label, namespace) }
  }

  return null
}

/**
 * Parse a KPI registry entry into a ResourceLink.
 * Handles different parse strategies: plain, ns/name, kind/name.
 * Applies scopedNamespace to strip namespace for cluster-scoped targets.
 */
function parseKpiEntry(
  entry: KpiRefEntry,
  value: string,
  namespace?: string,
): ResourceLink | null {
  if (entry.parse === 'ns/name') {
    // Format: "namespace/name" (e.g., PV claimRef "default/my-pvc")
    const slashIdx = value.indexOf('/')
    if (slashIdx === -1) {
      return { kind: entry.kind!, name: value, namespace: scopedNamespace(entry.kind!, namespace) }
    }
    return {
      kind: entry.kind!,
      name: value.slice(slashIdx + 1),
      namespace: value.slice(0, slashIdx),  // ns/name format provides its own namespace
    }
  }

  if (entry.parse === 'kind/name') {
    // Format: "Kind/name" (e.g., HPA target "Deployment/my-app")
    const slashIdx = value.indexOf('/')
    if (slashIdx === -1) return null
    const kind = value.slice(0, slashIdx)
    return {
      kind,
      name: value.slice(slashIdx + 1),
      namespace: scopedNamespace(kind, namespace),
    }
  }

  // Plain: fixed kind, value is the name
  if (entry.kind) {
    return { kind: entry.kind, name: value, namespace: scopedNamespace(entry.kind, namespace) }
  }

  return null
}

/**
 * Resolve KPI chips (multiple values) to navigation links.
 * Used when KpiItem.chips contains resource names (e.g., imagePullSecrets).
 * Returns a Map of chipValue -> ResourceLink for efficient lookup.
 */
export function resolveKpiChipRefs(
  resourceType: string,
  label: string,
  chips: string[],
  namespace?: string,
): Map<string, ResourceLink> {
  const result = new Map<string, ResourceLink>()
  const entry = KPI_REF_MAP[resourceType]?.[label]
  if (!entry?.chips || !entry.kind) return result

  const ns = scopedNamespace(entry.kind, namespace)
  for (const chip of chips) {
    if (chip && chip !== '—') {
      result.set(chip, { kind: entry.kind, name: chip, namespace: ns })
    }
  }
  return result
}

/**
 * Resolve a volume source to a navigation link.
 *
 * @param volumeType - The volume type key from VolumeEntry (e.g., 'configMap', 'secret', 'pvc')
 * @param detail - The detail string (resource name, e.g., 'my-config', 'my-secret', 'my-pvc')
 * @param namespace - Current resource namespace
 */
export function resolveVolumeRef(
  volumeType: string,
  detail: string,
  namespace?: string,
): ResourceLink | null {
  if (!detail || detail === '—') return null
  const kind = VOLUME_REF_KIND[volumeType]
  if (!kind) return null
  return { kind, name: detail, namespace: scopedNamespace(kind, namespace) }
}

/**
 * Resolve an env var source reference to a navigation link.
 *
 * @param source - The EnvVarSource type (e.g., 'configMap', 'secret', 'envFrom-configMap')
 * @param displayValue - The display value string containing the resource name
 * @param namespace - Current resource namespace
 */
export function resolveEnvRef(
  source: string,
  displayValue: string,
  namespace?: string,
): ResourceLink | null {
  if (!displayValue || displayValue === '—') return null
  const kind = ENV_REF_KIND[source]
  if (!kind) return null

  // Extract resource name from display value.
  // Actual formats from parseContainerEnvs.ts:
  //   configMapKeyRef: "configMapName -> keyName"  (arrow separator)
  //   secretKeyRef:    "secretName -> keyName"      (arrow separator)
  //   envFrom-configMap: 'from ConfigMap "myConfigMap"'       (quoted name)
  //   envFrom-configMap: '[prefix: X] from ConfigMap "myConfigMap"' (with prefix)
  //   envFrom-secret:    'from Secret "mySecretName"'          (quoted name)
  const name = extractRefName(displayValue)
  if (!name) return null

  return { kind, name, namespace: scopedNamespace(kind, namespace) }
}

/**
 * Extract the resource name from an env var display value.
 * Handles formats produced by parseContainerEnvs.ts:
 * - "resourceName -> keyName" (valueFrom.configMapKeyRef/secretKeyRef)
 * - '[prefix: X] from ConfigMap "resourceName"' (envFrom with optional prefix)
 * - 'from Secret "resourceName"' (envFrom)
 */
function extractRefName(displayValue: string): string | null {
  // envFrom format: optional prefix + 'from ConfigMap "X"' or 'from Secret "X"'
  const envFromMatch = displayValue.match(/from (?:ConfigMap|Secret) "(.+)"/)
  if (envFromMatch) return envFromMatch[1]

  // valueFrom format: "resourceName -> keyName" (arrow separator)
  const arrowIdx = displayValue.indexOf(' \u2192 ')
  if (arrowIdx > 0) return displayValue.slice(0, arrowIdx)

  // Fallback: whole value is the name (single word, no separators)
  return displayValue.trim() || null
}
