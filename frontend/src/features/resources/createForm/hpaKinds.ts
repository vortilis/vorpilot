/**
 * hpaKinds.ts — the HorizontalPodAutoscaler (autoscaling/v2) create page's
 * rules: its target (a Deployment, StatefulSet or ReplicaSet, or another kind
 * with a scale subresource typed by hand), the replica bounds, the metric rows
 * (CPU or memory of the pods or of one container drawn by hand; Pods, Object
 * and External through Other fields), the checks before any call, where a
 * server error lands, the facts read of the target and the warnings they
 * give. Pure.
 *
 * The rules follow the API server and the autoscaler:
 * - maxReplicas is required and at least 1 and minReplicas; minReplicas is at
 *   least 1, or 0 with the HPAScaleToZero gate and an Object or External
 *   metric (the form checks the metric; the server, the gate);
 * - a metric sets exactly one source, the one its type names;
 * - scaleTargetRef's apiVersion names a group (but v1 for a
 *   ReplicationController); its kind and name are path segments;
 * - without metrics the server scales on CPU at 80%;
 * - utilization is computed against requests: every container and sidecar
 *   needs one for the resource (a limit stands in for it: the pod's request
 *   is defaulted from it), unless the pod sets its own;
 * - a target with 0 replicas is not scaled.
 */
import { getAt, type Path } from './objectPath'
import { removeField, writeValue, type FormDoc } from './formDoc'
import { labelNameError } from './objectNames'
import { isBlank, pushTargets } from './fieldPatterns'
import { parseMemValue } from '@/lib/k8sResourceParsers'
import type { Owned } from './schemaView'
import type { DocAnchor, DocTarget } from '../composables/useCreateDoc'

type HpaObject = Record<string, unknown>

const str = (value: unknown): string => (typeof value === 'string' ? value : '')

export const TARGET_PATH: Path = ['spec', 'scaleTargetRef']
export const METRICS_PATH: Path = ['spec', 'metrics']

// ─── the target ──────────────────────────────────────────────────────────────

/** The kinds offered from a list, with their resource types. */
export const SCALE_KINDS = { Deployment: 'deployments', StatefulSet: 'statefulsets', ReplicaSet: 'replicasets' } as const
export type ScaleKind = keyof typeof SCALE_KINDS
export type TargetKind = ScaleKind | 'other'

export const TARGET_KINDS: readonly { value: TargetKind; label: string }[] = [
  { value: 'Deployment', label: 'Deployment' },
  { value: 'StatefulSet', label: 'StatefulSet' },
  { value: 'ReplicaSet', label: 'ReplicaSet' },
  { value: 'other', label: 'Another kind…' },
]

const isScaleKind = (kind: string): kind is ScaleKind => Object.hasOwn(SCALE_KINDS, kind)

/** One of the listed kinds (apps/v1), or another kind typed by hand. */
export function targetKindOf(object: HpaObject): TargetKind {
  const kind = str(getAt(object, [...TARGET_PATH, 'kind']))
  return getAt(object, [...TARGET_PATH, 'apiVersion']) === 'apps/v1' && isScaleKind(kind) ? kind : 'other'
}

/** Switches the target's kind; the name typed stays. */
export function setTargetKind(doc: FormDoc, next: TargetKind): void {
  if (targetKindOf(doc.object) === next) return
  const name = getAt(doc.object, [...TARGET_PATH, 'name'])
  removeField(doc, TARGET_PATH)
  const ref: Record<string, unknown> = next === 'other' ? {} : { apiVersion: 'apps/v1', kind: next }
  if (typeof name === 'string' && name) ref.name = name
  writeValue(doc, TARGET_PATH, ref)
}

/** The target to read, when it is one of the listed kinds and named. */
export function targetRef(object: HpaObject): { resourceType: string; name: string; kind: ScaleKind } | null {
  const kind = targetKindOf(object)
  const name = str(getAt(object, [...TARGET_PATH, 'name'])).trim()
  return kind !== 'other' && name ? { resourceType: SCALE_KINDS[kind], name, kind } : null
}

// ─── the object ──────────────────────────────────────────────────────────────

const cpuRow = () => ({ type: 'Resource', resource: { name: 'cpu', target: { type: 'Utilization', averageUtilization: 80 } } })

/** A new autoscaler: a Deployment, CPU at 80% (what the server would use anyway, shown). */
export function initialHpa(namespace: string): HpaObject {
  return {
    apiVersion: 'autoscaling/v2', kind: 'HorizontalPodAutoscaler', metadata: namespace ? { namespace } : {},
    spec: { scaleTargetRef: { apiVersion: 'apps/v1', kind: 'Deployment' }, metrics: [cpuRow()] },
  }
}

/** What the hand-made sections own in the spec; behavior is left to Other fields. */
export const HPA_SPEC_OWNED: Owned = { scaleTargetRef: true, minReplicas: true, maxReplicas: true, metrics: true }

// ─── metric rows ─────────────────────────────────────────────────────────────

export type MetricType = 'Resource' | 'ContainerResource' | 'Pods' | 'Object' | 'External'

/** Each type's source key: a metric sets the one its type names, and only that one. */
export const SOURCE_KEYS: Record<MetricType, string> = {
  Resource: 'resource', ContainerResource: 'containerResource', Pods: 'pods', Object: 'object', External: 'external',
}
const ALL_SOURCES = Object.values(SOURCE_KEYS)

/** A row's choice: "Resource:cpu", "ContainerResource:memory", "Pods"… */
export type MetricChoice = string

const isResourceType = (type: string): type is 'Resource' | 'ContainerResource' => type === 'Resource' || type === 'ContainerResource'

function rowAt(object: HpaObject, index: number): Record<string, unknown> {
  const row = getAt(object, [...METRICS_PATH, index])
  return typeof row === 'object' && row !== null ? row as Record<string, unknown> : {}
}

export function metricRows(object: HpaObject): Record<string, unknown>[] {
  const rows = getAt(object, METRICS_PATH)
  return Array.isArray(rows) ? rows.map((_, index) => rowAt(object, index)) : []
}

export function metricTypeOf(row: Record<string, unknown>): string {
  return str(row.type)
}

export function metricChoiceOf(row: Record<string, unknown>): MetricChoice {
  const type = metricTypeOf(row)
  if (!isResourceType(type)) return type
  return `${type}:${str(getAt(row, [SOURCE_KEYS[type], 'name']))}`
}

/** The source key a row sets, by its type ('' for an unknown type). */
export function sourceKeyOf(row: Record<string, unknown>): string {
  const type = metricTypeOf(row)
  return Object.hasOwn(SOURCE_KEYS, type) ? SOURCE_KEYS[type as MetricType] : ''
}

/** Rows drawn by Other fields: their source is the schema's. */
export function isSchemaRow(row: Record<string, unknown>): boolean {
  const type = metricTypeOf(row)
  return type === 'Pods' || type === 'Object' || type === 'External'
}

/**
 * The choices of a row: CPU and memory of the pods; of one container (where
 * the cluster takes it); Pods, Object and External (with the schema, which
 * draws them). The row's own choice is always there.
 */
export function metricChoices(current: MetricChoice, offer: { container: boolean; schema: boolean }): { value: MetricChoice; label: string }[] {
  const all = [
    { value: 'Resource:cpu', label: 'CPU' },
    { value: 'Resource:memory', label: 'Memory' },
    ...(offer.container ? [
      { value: 'ContainerResource:cpu', label: 'CPU of one container' },
      { value: 'ContainerResource:memory', label: 'Memory of one container' },
    ] : []),
    ...(offer.schema ? [
      { value: 'Pods', label: 'Pods: a per-pod metric' },
      { value: 'Object', label: 'Object: a metric of one object' },
      { value: 'External', label: 'External: a metric from outside the cluster' },
    ] : []),
  ]
  return all.some(choice => choice.value === current) || !current ? all : [...all, { value: current, label: current }]
}

/** The target type a schema-drawn source starts with: what the server takes there. */
const SEED_TARGET: Record<string, string> = { Pods: 'AverageValue', Object: 'Value', External: 'Value' }

/**
 * Switches a row: every other source goes and type is written (the server
 * takes one source, the one type names). A CPU or memory row keeps a
 * container's name and a utilization across a switch (an average value only
 * for the same resource: its units are the resource's); a schema-drawn
 * source starts from seed (its required fields) with a target type set.
 */
export function setMetricChoice(
  doc: FormDoc, index: number, next: MetricChoice, seed: (sourceKey: string) => Record<string, unknown>,
): void {
  const path = [...METRICS_PATH, index]
  const row = rowAt(doc.object, index)
  if (metricChoiceOf(row) === next) return
  const [type, resource] = next.split(':')
  const oldKey = sourceKeyOf(row)
  const kept = isResourceType(metricTypeOf(row)) ? getAt(row, [oldKey]) as Record<string, unknown> | undefined : undefined
  for (const key of ALL_SOURCES) removeField(doc, [...path, key])
  writeValue(doc, [...path, 'type'], type)
  const key = SOURCE_KEYS[type as MetricType]
  if (!key) return
  if (isResourceType(type)) {
    // A percent means the same for CPU and memory; an average value is in the old resource's units.
    const keptTarget = kept?.target as Record<string, unknown> | undefined
    const target = !keptTarget
      ? { type: 'Utilization', averageUtilization: 80 }
      : keptTarget.type === 'AverageValue' && kept?.name !== resource ? { type: 'AverageValue' } : keptTarget
    const source: Record<string, unknown> = { name: resource, target }
    if (type === 'ContainerResource' && typeof kept?.container === 'string') source.container = kept.container
    writeValue(doc, [...path, key], source)
    return
  }
  const seeded = seed(key)
  const target = typeof seeded.target === 'object' && seeded.target !== null ? seeded.target as Record<string, unknown> : {}
  writeValue(doc, [...path, key], { ...seeded, target: { ...target, type: SEED_TARGET[type] } })
}

/** A new row: CPU at 80%, or memory when CPU is there already. */
export function newMetricRow(object: HpaObject): Record<string, unknown> {
  const cpu = metricRows(object).some(row => metricChoiceOf(row) === 'Resource:cpu')
  const row = cpuRow()
  if (cpu) row.resource.name = 'memory'
  return row
}

export type ResourceTargetType = 'Utilization' | 'AverageValue'

export const RESOURCE_TARGET_TYPES: readonly { value: ResourceTargetType; label: string }[] = [
  { value: 'Utilization', label: 'Utilization: % of requests' },
  { value: 'AverageValue', label: 'Average value per pod' },
]

export function resourceTargetTypeOf(doc: FormDoc, target: Path): ResourceTargetType {
  return getAt(doc.object, [...target, 'type']) === 'AverageValue' ? 'AverageValue' : 'Utilization'
}

/** Switches a CPU or memory target between utilization and an average value: the other value goes. */
export function setResourceTargetType(doc: FormDoc, target: Path, type: ResourceTargetType): void {
  if (resourceTargetTypeOf(doc, target) === type && getAt(doc.object, [...target, 'type']) !== undefined) return
  for (const field of ['averageUtilization', 'averageValue', 'value']) removeField(doc, [...target, field])
  writeValue(doc, [...target, 'type'], type)
}

// ─── checks ──────────────────────────────────────────────────────────────────

/** A name or kind as a path segment (the server's check): no "/", no "%", not "." or "..". */
function segmentError(value: string): string | null {
  if (value === '.' || value === '..') return 'May not be "." or ".."'
  return /[/%]/.test(value) ? 'May not contain "/" or "%"' : null
}

function apiVersionError(apiVersion: string, kind: string): string | null {
  if (apiVersion === 'v1' && kind === 'ReplicationController') return null
  if (!/^[^/\s]+\/[^/\s]+$/.test(apiVersion)) return 'Must name the API group: group/version, like apps/v1'
  return null
}

const num = (value: unknown): number | undefined => (typeof value === 'number' ? value : undefined)

/**
 * The checks before any call, by field path: the target, the replica bounds
 * (0 needs an Object or External metric), each CPU and memory row's target
 * and container.
 */
export function hpaChecks(object: HpaObject): Record<string, string> {
  const errors: Record<string, string> = {}
  const ref = (field: string) => str(getAt(object, [...TARGET_PATH, field])).trim()
  const name = ref('name')
  const nameBad = name ? segmentError(name) : 'Required'
  if (nameBad) errors['spec.scaleTargetRef.name'] = nameBad
  if (targetKindOf(object) === 'other') {
    const kind = ref('kind')
    const kindBad = kind ? segmentError(kind) : 'Required'
    if (kindBad) errors['spec.scaleTargetRef.kind'] = kindBad
    const apiVersion = ref('apiVersion')
    const versionBad = apiVersion ? apiVersionError(apiVersion, kind) : 'Required'
    if (versionBad) errors['spec.scaleTargetRef.apiVersion'] = versionBad
  }
  const min = num(getAt(object, ['spec', 'minReplicas']))
  const max = num(getAt(object, ['spec', 'maxReplicas']))
  if (max === undefined) errors['spec.maxReplicas'] = 'Required'
  else if (min !== undefined && max < min) errors['spec.maxReplicas'] = `Must be at least the minimum, ${min}`
  const rows = metricRows(object)
  if (min === 0 && !rows.some(row => row.type === 'Object' || row.type === 'External')) {
    errors['spec.minReplicas'] = 'Scaling to 0 needs an Object or External metric'
  }
  rows.forEach((row, index) => {
    const type = metricTypeOf(row)
    if (!isResourceType(type)) return
    const at = `spec.metrics[${index}].${SOURCE_KEYS[type]}`
    const source = (row[SOURCE_KEYS[type]] ?? {}) as Record<string, unknown>
    if (type === 'ContainerResource') {
      const container = str(source.container).trim()
      const bad = container ? labelNameError(container) : 'Required'
      if (bad) errors[`${at}.container`] = bad
    }
    const target = (source.target ?? {}) as Record<string, unknown>
    if (target.type === 'AverageValue') {
      const value = str(target.averageValue).trim()
      const bytes = value ? parseMemValue(value) : null
      if (!value) errors[`${at}.target.averageValue`] = 'Required'
      else if (bytes !== null && bytes <= 0) errors[`${at}.target.averageValue`] = 'Must be more than 0'
    } else if (isBlank(target.averageUtilization)) {
      errors[`${at}.target.averageUtilization`] = 'Required'
    }
  })
  return errors
}

// ─── where a server error lands ──────────────────────────────────────────────

const SPEC_FIELDS = [
  '', 'scaleTargetRef', 'scaleTargetRef.apiVersion', 'scaleTargetRef.kind', 'scaleTargetRef.name', 'minReplicas', 'maxReplicas',
  'metrics', 'metrics.*', 'metrics.*.type',
]
// The resource's name is the row's choice: an error on it shows on the source.
const RESOURCE_FIELDS = ['', 'container', 'target', 'target.type', 'target.averageUtilization', 'target.averageValue', 'target.value']

/**
 * Every field the page draws: the spec (the anchor of Other fields), the
 * target, the bounds, each row and its type; a CPU or memory row's fields; a
 * schema-drawn row's source (its anchor: what it lacks lands there).
 */
export function hpaTargets<Tab extends string>(object: HpaObject, tab: Tab): DocTarget<Tab>[] {
  const out: DocTarget<Tab>[] = []
  pushTargets(out, object, ['spec'], SPEC_FIELDS, tab)
  metricRows(object).forEach((row, index) => {
    const key = sourceKeyOf(row)
    if (!key) return
    const base = [...METRICS_PATH, index, key]
    pushTargets(out, object, base, isResourceType(metricTypeOf(row)) ? RESOURCE_FIELDS : [''], tab)
  })
  return out
}

/** Other fields: the spec (behavior), and each Pods, Object or External row's source. */
export function hpaAnchors<Tab extends string>(object: HpaObject, tab: Tab): DocAnchor<Tab>[] {
  const anchors: DocAnchor<Tab>[] = [{ path: ['spec'], owned: HPA_SPEC_OWNED, tab }]
  metricRows(object).forEach((row, index) => {
    if (isSchemaRow(row)) anchors.push({ path: [...METRICS_PATH, index, sourceKeyOf(row)], tab })
  })
  return anchors
}

// ─── the target's facts ──────────────────────────────────────────────────────

export interface ScaleTargetFacts {
  replicas: number
  /** Containers and sidecars, with the resources each requests (a limit counts: the pod's request comes from it). */
  containers: { name: string; requests: string[] }[]
  /** Resources the pod requests as a whole (spec.resources). */
  podRequests: string[]
  /** The target's controller, when it has one (a Deployment's ReplicaSet). */
  owner: { kind: string; name: string } | null
}

function requested(resources: unknown): string[] {
  const keys = (field: string) => {
    const map = getAt(resources, [field])
    return typeof map === 'object' && map !== null ? Object.keys(map) : []
  }
  return [...new Set([...keys('requests'), ...keys('limits')])]
}

/** What the autoscaler needs of its target: replicas, requests per container, its owner. */
export function scaleTargetFacts(object: Record<string, unknown>): ScaleTargetFacts {
  const pod = (getAt(object, ['spec', 'template', 'spec']) ?? {}) as Record<string, unknown>
  const list = (value: unknown) => (Array.isArray(value) ? value as Record<string, unknown>[] : [])
  const containers = [...list(pod.containers), ...list(pod.initContainers).filter(c => c?.restartPolicy === 'Always')]
  const refs = list((object.metadata as { ownerReferences?: unknown } | undefined)?.ownerReferences)
  const owner = refs.find(ref => ref?.controller === true)
  const replicas = getAt(object, ['spec', 'replicas'])
  return {
    replicas: typeof replicas === 'number' ? replicas : 1,
    containers: containers.map(container => ({ name: str(container?.name), requests: requested(container?.resources) })),
    podRequests: requested(pod.resources),
    owner: owner && typeof owner.kind === 'string' && typeof owner.name === 'string' ? { kind: owner.kind, name: owner.name } : null,
  }
}

/** What may go wrong with the target: a ReplicaSet a Deployment owns, no replicas, another autoscaler on it. */
export function targetWarnings(
  facts: ScaleTargetFacts | null, kind: string, name: string, autoscalerTargets: Readonly<Record<string, string>>,
): string[] {
  const out: string[] = []
  if (facts?.owner?.kind === 'Deployment') {
    out.push(`This ReplicaSet belongs to Deployment ${facts.owner.name}: the Deployment replaces it on each rollout. Scale the Deployment instead.`)
  }
  if (facts?.replicas === 0) out.push('The target has 0 replicas: the autoscaler does not scale it until it has at least one.')
  const other = Object.entries(autoscalerTargets).find(([, target]) => target === `${kind}/${name}`)
  if (other) out.push(`HorizontalPodAutoscaler ${other[0]} already scales this ${kind}: two autoscalers on one target fight.`)
  return out
}

const LIMIT_RANGE = 'The autoscaler cannot compute utilization unless a LimitRange here sets a default request.'

/** What may go wrong with a CPU or memory row: no metrics API, a request missing, no such container. */
export function metricWarnings(row: Record<string, unknown>, facts: ScaleTargetFacts | null, metricsApi: boolean): string[] {
  const type = metricTypeOf(row)
  if (!isResourceType(type)) return []
  const source = (row[SOURCE_KEYS[type]] ?? {}) as Record<string, unknown>
  const resource = str(source.name)
  const out: string[] = []
  if (!metricsApi) out.push('This cluster serves no metrics API (metrics-server): CPU and memory targets will not work.')
  if (!facts) return out
  const utilization = getAt(source, ['target', 'type']) !== 'AverageValue'
  if (type === 'ContainerResource') {
    const name = str(source.container).trim()
    if (!name) return out
    const container = facts.containers.find(c => c.name === name)
    if (!container) out.push(`The target has no container named ${name} (an init container that does not keep running does not count).`)
    else if (utilization && !container.requests.includes(resource)) out.push(`Container ${name} has no ${resource} request. ${LIMIT_RANGE}`)
    return out
  }
  if (utilization && !facts.podRequests.includes(resource)) {
    const without = facts.containers.filter(c => !c.requests.includes(resource)).map(c => c.name)
    if (without.length > 0) out.push(`Containers without a ${resource} request: ${without.join(', ')}. ${LIMIT_RANGE}`)
  }
  return out
}
