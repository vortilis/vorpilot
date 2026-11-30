/**
 * parseContainerEnvs.ts - Pure utility for parsing container env vars from K8s manifest
 *
 * Extracts environment variables from all container types (init, regular, ephemeral)
 * across all workload types (Pod, Deployment, StatefulSet, DaemonSet, ReplicaSet,
 * Job, CronJob). Path to containers depends on envSource from DetailDescriptor.
 *
 * Covers all K8s env source types:
 * - Inline value
 * - ConfigMapKeyRef (valueFrom.configMapKeyRef)
 * - SecretKeyRef (valueFrom.secretKeyRef) — value NOT resolved
 * - FieldRef (valueFrom.fieldRef) — downward API
 * - ResourceFieldRef (valueFrom.resourceFieldRef) — resource limits/requests
 * - EnvFrom (bulk ConfigMap/Secret import)
 *
 * No side effects. Returns empty array when env is absent.
 */
import type { ParsedResource } from '@/composables/useResourceDetail'
import type { EnvSource } from '@/config/detailDescriptorConfig'

// =============================================================================
// Output types
// =============================================================================

export type EnvVarSource =
  | 'value'
  | 'configMap'
  | 'secret'
  | 'fieldRef'
  | 'resourceFieldRef'
  | 'envFrom-configMap'
  | 'envFrom-secret'

export interface ParsedEnvVar {
  /** Variable name (empty string for envFrom entries) */
  name: string
  /** Display value or source reference */
  displayValue: string
  /** Source type for coloring/icons in EnvSection */
  source: EnvVarSource
}

export type ContainerType = 'init' | 'regular' | 'ephemeral'

export interface ParsedContainerEnvs {
  containerName: string
  containerType: ContainerType
  envVars: ParsedEnvVar[]
}

// =============================================================================
// Internal types (K8s API shapes, cast from unknown)
// =============================================================================

interface K8sEnvVar {
  name: string
  value?: string
  valueFrom?: {
    configMapKeyRef?: { name: string; key: string; optional?: boolean }
    secretKeyRef?: { name: string; key: string; optional?: boolean }
    fieldRef?: { fieldPath: string }
    resourceFieldRef?: { resource: string; containerName?: string }
  }
}

interface K8sEnvFromSource {
  configMapRef?: { name: string; optional?: boolean }
  secretRef?: { name: string; optional?: boolean }
  prefix?: string
}

interface K8sContainer {
  name: string
  env?: K8sEnvVar[]
  envFrom?: K8sEnvFromSource[]
}

// =============================================================================
// Path resolution
// =============================================================================

/**
 * Get containers array path from spec based on envSource.
 * Returns the containers object from spec (or null if path not found).
 */
function resolveContainersRoot(
  spec: Record<string, unknown> | undefined,
  envSource: EnvSource
): Record<string, unknown> | null {
  if (!spec) return null

  switch (envSource) {
    case 'pod':
      // Pod: spec.containers / spec.initContainers / spec.ephemeralContainers
      return spec as Record<string, unknown>

    case 'podTemplate': {
      // Deployment/StatefulSet/etc: spec.template.spec
      const template = spec.template as Record<string, unknown> | undefined
      if (!template) return null
      const templateSpec = template.spec as Record<string, unknown> | undefined
      return templateSpec ?? null
    }

    case 'cronJobTemplate': {
      // CronJob: spec.jobTemplate.spec.template.spec
      const jobTemplate = spec.jobTemplate as Record<string, unknown> | undefined
      if (!jobTemplate) return null
      const jobSpec = jobTemplate.spec as Record<string, unknown> | undefined
      if (!jobSpec) return null
      const template = jobSpec.template as Record<string, unknown> | undefined
      if (!template) return null
      const templateSpec = template.spec as Record<string, unknown> | undefined
      return templateSpec ?? null
    }
  }
}

// =============================================================================
// Env parsing helpers
// =============================================================================

function parseEnvVar(env: K8sEnvVar): ParsedEnvVar {
  // Inline value
  if (env.value !== undefined) {
    const displayValue = env.value === '' ? '(empty)' : String(env.value)
    return { name: env.name, displayValue, source: 'value' }
  }

  // valueFrom sources
  const vf = env.valueFrom
  if (vf) {
    if (vf.configMapKeyRef) {
      return {
        name: env.name,
        displayValue: `${vf.configMapKeyRef.name} → ${vf.configMapKeyRef.key}`,
        source: 'configMap',
      }
    }
    if (vf.secretKeyRef) {
      return {
        name: env.name,
        displayValue: `${vf.secretKeyRef.name} → ${vf.secretKeyRef.key}`,
        source: 'secret',
      }
    }
    if (vf.fieldRef) {
      return {
        name: env.name,
        displayValue: vf.fieldRef.fieldPath,
        source: 'fieldRef',
      }
    }
    if (vf.resourceFieldRef) {
      return {
        name: env.name,
        displayValue: vf.resourceFieldRef.resource,
        source: 'resourceFieldRef',
      }
    }
  }

  // Unknown source — show name only
  return { name: env.name, displayValue: '(unknown source)', source: 'value' }
}

function parseEnvFrom(envFrom: K8sEnvFromSource): ParsedEnvVar | null {
  const prefix = envFrom.prefix ? `[prefix: ${envFrom.prefix}] ` : ''
  if (envFrom.configMapRef) {
    return {
      name: '',
      displayValue: `${prefix}from ConfigMap "${envFrom.configMapRef.name}"`,
      source: 'envFrom-configMap',
    }
  }
  if (envFrom.secretRef) {
    return {
      name: '',
      displayValue: `${prefix}from Secret "${envFrom.secretRef.name}"`,
      source: 'envFrom-secret',
    }
  }
  return null
}

function parseContainer(container: K8sContainer, type: ContainerType): ParsedContainerEnvs | null {
  const envVars: ParsedEnvVar[] = []

  if (container.env) {
    for (const env of container.env) {
      envVars.push(parseEnvVar(env))
    }
  }

  if (container.envFrom) {
    for (const ef of container.envFrom) {
      const parsed = parseEnvFrom(ef)
      if (parsed) envVars.push(parsed)
    }
  }

  // Skip containers with no env at all
  if (envVars.length === 0) return null

  return { containerName: container.name, containerType: type, envVars }
}

// =============================================================================
// Main export
// =============================================================================

/**
 * Parse environment variables from a K8s resource manifest.
 *
 * @param resource - Parsed resource from getManifest()
 * @param envSource - Path variant from DetailDescriptor.envSource
 * @returns Array of containers with their env vars. Empty if no env found.
 */
export function parseContainerEnvs(
  resource: ParsedResource,
  envSource: EnvSource
): ParsedContainerEnvs[] {
  const containersRoot = resolveContainersRoot(resource.spec, envSource)
  if (!containersRoot) return []

  const result: ParsedContainerEnvs[] = []

  // initContainers first
  const initContainers = (containersRoot.initContainers as K8sContainer[] | undefined) ?? []
  for (const c of initContainers) {
    const parsed = parseContainer(c, 'init')
    if (parsed) result.push(parsed)
  }

  // regular containers
  const containers = (containersRoot.containers as K8sContainer[] | undefined) ?? []
  for (const c of containers) {
    const parsed = parseContainer(c, 'regular')
    if (parsed) result.push(parsed)
  }

  // ephemeralContainers
  const ephemeralContainers = (containersRoot.ephemeralContainers as K8sContainer[] | undefined) ?? []
  for (const c of ephemeralContainers) {
    const parsed = parseContainer(c, 'ephemeral')
    if (parsed) result.push(parsed)
  }

  return result
}
