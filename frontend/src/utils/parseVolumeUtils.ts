/**
 * parseVolumeUtils.ts - Parsing helpers for Volumes, Tolerations, NodeSelector, VCT sections
 *
 * All functions take raw spec objects (Record<string, unknown>) from getManifest().
 * Path resolution via resolveTemplateSpec() covers all EnvSource variants including 'pod'.
 * Unlike TemplateContainersSection (which skips 'pod'), we handle 'pod' because
 * Pods have volumes, tolerations, and nodeSelector at spec level.
 *
 * Also exports volumeTypeChipClass() and resolveVolumeTypeName() for chip styling
 * and volume type correlation in container mount displays.
 */
import type { ParsedResource } from '@/composables/useResourceDetail'
import type { EnvSource } from '@/config/detailDescriptorConfig'

// =============================================================================
// Types
// =============================================================================

/** Single item in expanded volume details popover */
export interface VolumeDetailItem {
  type: string     // e.g. 'serviceAccountToken', 'configMap', 'downwardAPI', 'key'
  label: string    // e.g. 'kube-root-ca.crt', 'token', 'namespace'
  extra?: string   // e.g. 'exp: 3607s', 'key: ca.crt', 'driver: csi.example.com'
}

export interface VolumeEntry {
  name: string
  type: string       // e.g. 'emptyDir', 'configMap', 'secret', 'pvc', 'hostPath', ...
  detail: string     // short summary for inline display
  expandedDetails?: VolumeDetailItem[]  // for popover on complex types (projected, configMap with items, etc.)
}

export interface TolerationEntry {
  key: string        // '' means match all
  operator: string   // 'Exists' | 'Equal'
  value?: string
  effect?: string    // 'NoSchedule' | 'PreferNoSchedule' | 'NoExecute' | ''
  tolerationSeconds?: number
}

export interface NodeSelectorEntry {
  key: string
  value: string
}

/** Parsed nodeAffinity rule (required or preferred) */
export interface NodeAffinityRule {
  kind: 'required' | 'preferred'
  weight?: number            // only for preferred
  key: string
  operator: string           // In, NotIn, Exists, DoesNotExist, Gt, Lt
  values: string[]
}

export interface VolumeClaimTemplateEntry {
  name: string
  storageClass?: string
  accessModes: string[]
  storage?: string  // e.g. '10Gi'
}

// =============================================================================
// Path Resolution
// =============================================================================

/**
 * Resolve the pod-level spec (containers, volumes, tolerations, nodeSelector).
 * Handles 'pod' envSource (returns spec directly) unlike TemplateContainersSection
 * which intentionally skips 'pod' because Pod uses live ContainerCardsSection.
 */
export function resolveTemplateSpec(
  resource: ParsedResource,
  envSource: EnvSource,
): Record<string, unknown> | undefined {
  const spec = resource.spec as Record<string, unknown> | undefined
  if (!spec) return undefined

  if (envSource === 'pod') return spec

  if (envSource === 'podTemplate') {
    const template = spec.template as Record<string, unknown> | undefined
    return template?.spec as Record<string, unknown> | undefined
  }

  if (envSource === 'cronJobTemplate') {
    const jobTemplate = spec.jobTemplate as Record<string, unknown> | undefined
    const jobSpec = jobTemplate?.spec as Record<string, unknown> | undefined
    const template = jobSpec?.template as Record<string, unknown> | undefined
    return template?.spec as Record<string, unknown> | undefined
  }

  return undefined
}

// =============================================================================
// Volumes
// =============================================================================

/** Known volume type keys in order of specificity */
const VOLUME_TYPE_KEYS: Array<[string, string]> = [
  ['emptyDir',       'emptyDir'],
  ['hostPath',       'hostPath'],
  ['configMap',      'configMap'],
  ['secret',         'secret'],
  ['persistentVolumeClaim', 'pvc'],
  ['projected',      'projected'],
  ['downwardAPI',    'downwardAPI'],
  ['nfs',            'nfs'],
  ['csi',            'csi'],
  ['azureDisk',      'azureDisk'],
  ['azureFile',      'azureFile'],
  ['gcePersistentDisk', 'gcePersistentDisk'],
  ['awsElasticBlockStore', 'ebs'],
  ['gitRepo',        'gitRepo'],
  ['iscsi',          'iscsi'],
  ['rbd',            'rbd'],
  ['fc',             'fc'],
]

/** Classify volume by type, format short detail string, and extract expanded details for complex types */
export function parseVolumes(spec: Record<string, unknown>): VolumeEntry[] {
  const raw = spec.volumes
  if (!Array.isArray(raw)) return []

  return (raw as Record<string, unknown>[]).map(v => {
    const name = (v.name as string) ?? ''
    const { type, detail, expandedDetails } = detectVolumeType(v)
    return { name, type, detail, ...(expandedDetails?.length ? { expandedDetails } : {}) }
  })
}

function detectVolumeType(v: Record<string, unknown>): { type: string; detail: string; expandedDetails?: VolumeDetailItem[] } {
  for (const [key, label] of VOLUME_TYPE_KEYS) {
    if (v[key] !== undefined) {
      const src = v[key] as Record<string, unknown>
      const detail = formatVolumeDetail(label, src)
      const expandedDetails = extractExpandedDetails(label, src)
      return { type: label, detail, expandedDetails }
    }
  }
  // Fallback: first unknown key
  const unknownKey = Object.keys(v).find(k => k !== 'name') ?? 'unknown'
  return { type: unknownKey, detail: '' }
}

/** Extract expanded detail items for complex volume types (popover content) */
function extractExpandedDetails(type: string, src: Record<string, unknown>): VolumeDetailItem[] | undefined {
  switch (type) {
    case 'projected': {
      const sources = src.sources as Record<string, unknown>[] | undefined
      if (!Array.isArray(sources) || sources.length === 0) return undefined
      return sources.map(s => {
        if (s.serviceAccountToken) {
          const sat = s.serviceAccountToken as Record<string, unknown>
          const path = (sat.path as string) ?? ''
          const exp = sat.expirationSeconds as number | undefined
          return { type: 'serviceAccountToken', label: path, extra: exp ? `exp: ${exp}s` : undefined }
        }
        if (s.configMap) {
          const cm = s.configMap as Record<string, unknown>
          const name = (cm.name as string) ?? ''
          const items = cm.items as Record<string, unknown>[] | undefined
          const keys = items?.map(i => (i.key as string) ?? '').join(', ')
          return { type: 'configMap', label: name, extra: keys ? `keys: ${keys}` : undefined }
        }
        if (s.secret) {
          const sec = s.secret as Record<string, unknown>
          const name = (sec.name as string) ?? ''
          const items = sec.items as Record<string, unknown>[] | undefined
          const keys = items?.map(i => (i.key as string) ?? '').join(', ')
          return { type: 'secret', label: name, extra: keys ? `keys: ${keys}` : undefined }
        }
        if (s.downwardAPI) {
          const da = s.downwardAPI as Record<string, unknown>
          const items = da.items as Record<string, unknown>[] | undefined
          const paths = items?.map(i => (i.path as string) ?? '').join(', ')
          return { type: 'downwardAPI', label: paths ?? '', extra: undefined }
        }
        const unknownKey = Object.keys(s)[0] ?? 'unknown'
        return { type: unknownKey, label: '', extra: undefined }
      })
    }
    case 'configMap': {
      const items = src.items as Record<string, unknown>[] | undefined
      if (!items?.length) return undefined
      return items.map(i => ({
        type: 'key',
        label: (i.key as string) ?? '',
        extra: i.path ? `→ ${i.path as string}` : undefined,
      }))
    }
    case 'secret': {
      const items = src.items as Record<string, unknown>[] | undefined
      if (!items?.length) return undefined
      return items.map(i => ({
        type: 'key',
        label: (i.key as string) ?? '',
        extra: i.path ? `→ ${i.path as string}` : undefined,
      }))
    }
    case 'csi': {
      const attrs = src.volumeAttributes as Record<string, string> | undefined
      if (!attrs || Object.keys(attrs).length === 0) return undefined
      return Object.entries(attrs).map(([k, v]) => ({
        type: 'attr',
        label: k,
        extra: v,
      }))
    }
    default:
      return undefined
  }
}

/** Format a short human-readable source string per volume type */
function formatVolumeDetail(type: string, src: Record<string, unknown>): string {
  switch (type) {
    case 'configMap':
      return (src.name as string) ?? ''
    case 'secret':
      return (src.secretName as string) ?? ''
    case 'pvc':
      return (src.claimName as string) ?? ''
    case 'hostPath':
      return (src.path as string) ?? ''
    case 'nfs': {
      const server = (src.server as string) ?? ''
      const path = (src.path as string) ?? ''
      return server ? `${server}:${path}` : path
    }
    case 'emptyDir': {
      const medium = (src.medium as string) ?? ''
      return medium || '(default)'
    }
    case 'projected': {
      const sources = src.sources as unknown[] | undefined
      const count = Array.isArray(sources) ? sources.length : 0
      return `${count} source${count !== 1 ? 's' : ''}`
    }
    case 'downwardAPI':
      return 'fieldRef/resourceFieldRef'
    case 'csi':
      return (src.driver as string) ?? ''
    default:
      return ''
  }
}

/**
 * Map a volume type label to the chip CSS modifier class.
 * pvc -> chip--cm (green), secret -> chip--secret (yellow),
 * configMap -> chip--env (blue), rest -> chip--port (neutral).
 */
export function volumeTypeChipClass(type: string): string {
  switch (type) {
    case 'pvc':       return 'chip--cm'      // green — storage
    case 'secret':    return 'chip--secret'   // yellow — sensitive
    case 'configMap': return 'chip--env'      // blue — config
    default:          return 'chip--port'     // neutral
  }
}

/**
 * Resolve a volume type label string from a raw spec volume object.
 * Thin wrapper around internal detectVolumeType for cross-module use.
 * Used by parseContainerStatus and TemplateContainersSection for mount correlation.
 */
export function resolveVolumeTypeName(v: Record<string, unknown>): string {
  return detectVolumeType(v).type
}

// =============================================================================
// Tolerations
// =============================================================================

export function parseTolerations(spec: Record<string, unknown>): TolerationEntry[] {
  const raw = spec.tolerations
  if (!Array.isArray(raw)) return []
  return (raw as Record<string, unknown>[]).map(t => ({
    key: (t.key as string) ?? '',
    operator: (t.operator as string) ?? 'Equal',
    value: t.value as string | undefined,
    effect: t.effect as string | undefined,
    tolerationSeconds: t.tolerationSeconds as number | undefined,
  }))
}

// =============================================================================
// Node Selector
// =============================================================================

export function parseNodeSelector(spec: Record<string, unknown>): NodeSelectorEntry[] {
  const raw = spec.nodeSelector
  if (!raw || typeof raw !== 'object') return []
  return Object.entries(raw as Record<string, string>).map(([key, value]) => ({ key, value }))
}

/**
 * Parse nodeAffinity rules into a flat list of required/preferred expressions.
 * Required rules come from requiredDuringSchedulingIgnoredDuringExecution.nodeSelectorTerms[].matchExpressions.
 * Preferred rules come from preferredDuringSchedulingIgnoredDuringExecution[].preference.matchExpressions.
 */
export function parseNodeAffinity(spec: Record<string, unknown>): NodeAffinityRule[] {
  const affinity = spec.affinity as Record<string, unknown> | undefined
  const nodeAffinity = affinity?.nodeAffinity as Record<string, unknown> | undefined
  if (!nodeAffinity) return []

  const rules: NodeAffinityRule[] = []

  // Required
  const required = nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution as Record<string, unknown> | undefined
  const terms = required?.nodeSelectorTerms as Record<string, unknown>[] | undefined
  if (Array.isArray(terms)) {
    for (const term of terms) {
      const exprs = term.matchExpressions as Record<string, unknown>[] | undefined
      if (!Array.isArray(exprs)) continue
      for (const expr of exprs) {
        rules.push({
          kind: 'required',
          key: (expr.key as string) ?? '',
          operator: (expr.operator as string) ?? '',
          values: (expr.values as string[]) ?? [],
        })
      }
    }
  }

  // Preferred
  const preferred = nodeAffinity.preferredDuringSchedulingIgnoredDuringExecution as Record<string, unknown>[] | undefined
  if (Array.isArray(preferred)) {
    for (const item of preferred) {
      const weight = (item.weight as number) ?? 1
      const pref = item.preference as Record<string, unknown> | undefined
      const exprs = pref?.matchExpressions as Record<string, unknown>[] | undefined
      if (!Array.isArray(exprs)) continue
      for (const expr of exprs) {
        rules.push({
          kind: 'preferred',
          weight,
          key: (expr.key as string) ?? '',
          operator: (expr.operator as string) ?? '',
          values: (expr.values as string[]) ?? [],
        })
      }
    }
  }

  return rules
}

// =============================================================================
// Volume Claim Templates
// =============================================================================

/**
 * Parse volumeClaimTemplates from a resource's top-level spec.
 * Takes resource.spec (NOT the resolved template spec from resolveTemplateSpec).
 * VolumeClaimTemplates live at spec.volumeClaimTemplates, not inside the pod template.
 */
export function parseVolumeClaimTemplates(topLevelSpec: Record<string, unknown>): VolumeClaimTemplateEntry[] {
  const raw = topLevelSpec.volumeClaimTemplates
  if (!Array.isArray(raw)) return []
  return (raw as Record<string, unknown>[]).map(vct => {
    const meta = vct.metadata as Record<string, unknown> | undefined
    const vctSpec = vct.spec as Record<string, unknown> | undefined
    const resources = vctSpec?.resources as Record<string, unknown> | undefined
    const requests = resources?.requests as Record<string, string> | undefined
    return {
      name: (meta?.name as string) ?? '',
      storageClass: vctSpec?.storageClassName as string | undefined,
      accessModes: (vctSpec?.accessModes as string[]) ?? [],
      storage: requests?.storage,
    }
  })
}
