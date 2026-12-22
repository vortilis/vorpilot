/**
 * limitRangeKinds.ts — the LimitRange create page's rules: one item per type
 * (Container, Pod, PersistentVolumeClaim) with the cells each type takes, the
 * values the API fills in for a Container item (SetDefaults_LimitRangeItem),
 * the example of what a container without resources gets, the checks before
 * any call (ValidateLimitRange) and the warnings. Pure.
 *
 * The API fills a Container item before it checks it: a missing default
 * limit takes max, a missing default request takes the default limit, else
 * min. The checks here run on the values as typed: for cpu, memory and
 * ephemeral-storage the filled values break no order the typed ones keep
 * (default ← max, defaultRequest ← default or min), so the result is the
 * same. Rows for hugepages, if ever offered, add a rule of their own
 * (default request equal to default limit).
 *
 * One rule is the form's own, not the API's: at least one value is set (a
 * LimitRange without any limits nothing). Quantities are compared exactly
 * (quantities.ts).
 */
import { getAt, type Path } from './objectPath'
import { compareQuantities, overRatio, ratioAbove, toNano } from './quantities'
import type { FormDoc } from './formDoc'
import type { DocTarget } from '../composables/useCreateDoc'

type Obj = Record<string, unknown>

export const LIMITS_PATH: Path = ['spec', 'limits']

export type LimitType = 'Container' | 'Pod' | 'PersistentVolumeClaim'
export type LimitField = 'defaultRequest' | 'default' | 'min' | 'max' | 'maxLimitRequestRatio'

export interface LimitTypeSpec {
  type: LimitType
  title: string
  resources: readonly string[]
  fields: readonly LimitField[]
}

export const LIMIT_TYPES: readonly LimitTypeSpec[] = [
  {
    type: 'Container', title: 'Each container', resources: ['cpu', 'memory', 'ephemeral-storage'],
    fields: ['defaultRequest', 'default', 'min', 'max', 'maxLimitRequestRatio'],
  },
  { type: 'Pod', title: 'Each pod (its containers together)', resources: ['cpu', 'memory', 'ephemeral-storage'], fields: ['min', 'max', 'maxLimitRequestRatio'] },
  { type: 'PersistentVolumeClaim', title: 'Each PVC', resources: ['storage'], fields: ['min', 'max'] },
]

export const FIELD_TITLES: Record<LimitField, string> = {
  defaultRequest: 'Default request',
  default: 'Default limit',
  min: 'Min',
  max: 'Max',
  maxLimitRequestRatio: 'Max limit/request',
}

export function initialLimitRange(namespace: string): Obj {
  return {
    apiVersion: 'v1', kind: 'LimitRange', metadata: namespace ? { namespace } : {},
    spec: { limits: [{ type: 'Container' }] },
  }
}

export function itemsOf(object: Obj): Obj[] {
  const list = getAt(object, LIMITS_PATH)
  return Array.isArray(list) ? list as Obj[] : []
}

export function typeOf(item: Obj): string {
  return typeof item?.type === 'string' ? item.type : ''
}

function values(item: Obj, field: LimitField): Record<string, string> {
  const map = item?.[field]
  const out: Record<string, string> = {}
  if (typeof map === 'object' && map !== null) {
    for (const [key, value] of Object.entries(map)) if (String(value ?? '').trim()) out[key] = String(value).trim()
  }
  return out
}

// ─── what the API fills in ──────────────────────────────────────────────────

/** A Container item's default limit and request per resource after the API fills them, with where each came from. */
export interface Filled {
  limit: Record<string, { value: string; from: 'default' | 'max' }>
  request: Record<string, { value: string; from: 'defaultRequest' | 'default' | 'max' | 'min' }>
}

export function filledDefaults(item: Obj): Filled {
  const out: Filled = { limit: {}, request: {} }
  const def = values(item, 'default')
  const max = values(item, 'max')
  const min = values(item, 'min')
  const req = values(item, 'defaultRequest')
  for (const [k, v] of Object.entries(def)) out.limit[k] = { value: v, from: 'default' }
  for (const [k, v] of Object.entries(max)) out.limit[k] ??= { value: v, from: 'max' }
  for (const [k, v] of Object.entries(req)) out.request[k] = { value: v, from: 'defaultRequest' }
  for (const [k, v] of Object.entries(out.limit)) out.request[k] ??= { value: v.value, from: v.from === 'max' ? 'max' : 'default' }
  for (const [k, v] of Object.entries(min)) out.request[k] ??= { value: v, from: 'min' }
  return out
}

const NICE: Record<string, string> = { cpu: 'CPU', memory: 'memory', 'ephemeral-storage': 'ephemeral storage' }
const nice = (key: string) => NICE[key] ?? key

const list = (map: Record<string, { value: string }>) => Object.entries(map).map(([k, v]) => `${nice(k)} ${v.value}`).join(', ')

/** "A container without resources gets requests of CPU 100m and limits of CPU 500m." or null. */
export function containerExample(item: Obj): string | null {
  const filled = filledDefaults(item)
  const parts: string[] = []
  if (Object.keys(filled.request).length > 0) parts.push(`requests of ${list(filled.request)}`)
  if (Object.keys(filled.limit).length > 0) parts.push(`limits of ${list(filled.limit)}`)
  return parts.length > 0 ? `A container without resources gets ${parts.join(' and ')}.` : null
}

// ─── checks ─────────────────────────────────────────────────────────────────

const cell = (index: number, field: LimitField | '', key = '') =>
  `spec.limits[${index}]${field ? `.${field}` : ''}${key ? `.${key}` : ''}`

/** The server names a resource in brackets: spec.limits[0].max[cpu] → spec.limits[0].max.cpu. */
export function limitCauseAlias(causePath: string): string {
  return causePath.replace(/^(spec\.limits\[\d+\]\.\w+)\[([^\]]*)\]/, '$1.$2')
}

/** The checks before any call (ValidateLimitRange), by field path; the error lands where the API puts it. */
export function limitRangeChecks(doc: FormDoc): Record<string, string> {
  const errors: Record<string, string> = {}
  const seen = new Set<string>()
  const items = itemsOf(doc.object)
  // The form's own rule, not the API's: a LimitRange with no value limits nothing.
  const fieldNames: LimitField[] = ['min', 'max', 'default', 'defaultRequest', 'maxLimitRequestRatio']
  if (!items.some(item => fieldNames.some(field => Object.keys(values(item, field)).length > 0))) {
    errors['spec.limits'] = 'Set at least one limit'
  }
  items.forEach((item, index) => {
    const type = typeOf(item)
    if (seen.has(type)) errors[cell(index, '')] = `${type} is in the list already`
    seen.add(type)
    const set = (field: LimitField, key: string, text: string) => { errors[cell(index, field, key)] ??= text }
    const fields = Object.fromEntries(fieldNames.map(field => [field, values(item, field)])) as Record<LimitField, Record<string, string>>
    for (const [field, map] of Object.entries(fields) as [LimitField, Record<string, string>][]) {
      for (const [key, value] of Object.entries(map)) if (toNano(value) === null) set(field, key, 'Must be a quantity, like 500m or 1Gi')
    }
    const keys = new Set(Object.values(fields).flatMap(map => Object.keys(map)))
    const cmp = (a: string | undefined, b: string | undefined) => (a && b ? compareQuantities(a, b) ?? 0 : 0)
    for (const key of keys) {
      const { min, max, default: def, defaultRequest: req, maxLimitRequestRatio: ratio } = Object.fromEntries(
        Object.entries(fields).map(([field, map]) => [field, map[key]])) as Record<LimitField, string | undefined>
      if (cmp(min, max) > 0) set('min', key, `Above the max ${max}`)
      if (cmp(min, req) > 0) set('defaultRequest', key, `Below the min ${min}`)
      if (cmp(req, max) > 0) set('defaultRequest', key, `Above the max ${max}`)
      if (cmp(req, def) > 0) set('defaultRequest', key, `Above the default limit ${def}`)
      if (cmp(min, def) > 0) set('default', key, `Below the min ${min}`)
      if (cmp(def, max) > 0) set('default', key, `Above the max ${max}`)
      if (ratio && toNano(ratio) !== null && cmp(ratio, '1') < 0) set('maxLimitRequestRatio', key, 'Must be at least 1')
      if (ratio && min && max && ratioAbove(ratio, min, max)) set('maxLimitRequestRatio', key, `Above max/min (${max} / ${min})`)
    }
    if (type === 'PersistentVolumeClaim' && !fields.min.storage && !fields.max.storage) {
      errors[cell(index, '')] ??= 'Set the min or the max storage'
    }
  })
  return errors
}

export function limitRangeTargets<Tab extends string>(object: Obj, tab: Tab): DocTarget<Tab>[] {
  const out: DocTarget<Tab>[] = [{ path: 'spec', tab }, { path: 'spec.limits', tab }]
  itemsOf(object).forEach((item, index) => {
    out.push({ path: cell(index, ''), tab })
    const spec = LIMIT_TYPES.find(t => t.type === typeOf(item))
    for (const field of spec?.fields ?? []) for (const key of spec!.resources) out.push({ path: cell(index, field, key), tab })
  })
  return out
}

/** The path of a cell. */
export const cellPath = (index: number, field: LimitField, key: string): Path => ['spec', 'limits', index, field, key]

// ─── warnings ───────────────────────────────────────────────────────────────

/** What the page warns about: values filled from max or min, ratios no container without resources can meet, Pod limits with no Container default. */
export function limitRangeWarnings(object: Obj): string[] {
  const out: string[] = []
  const items = itemsOf(object)
  const container = items.find(item => typeOf(item) === 'Container')
  const filled = container ? filledDefaults(container) : { limit: {}, request: {} } as Filled
  if (container) {
    const fromBounds = [
      ...Object.entries(filled.limit).filter(([, v]) => v.from === 'max').map(([k, v]) => `a ${nice(k)} limit of ${v.value} (the max)`),
      ...Object.entries(filled.request).filter(([, v]) => v.from === 'min' || v.from === 'max').map(([k, v]) => `a ${nice(k)} request of ${v.value} (the ${v.from})`),
    ]
    if (fromBounds.length > 0) out.push(`Containers without resources will get ${fromBounds.join(', ')}.`)
    for (const [key, ratio] of Object.entries(values(container, 'maxLimitRequestRatio'))) {
      const limit = filled.limit[key]?.value
      const request = filled.request[key]?.value
      if (!limit) out.push(`Every container without a ${nice(key)} limit will be refused: the ratio needs a limit, and nothing here gives a default.`)
      else if (request && overRatio(limit, request, ratio)) {
        out.push(`Containers without resources will be refused: their ${nice(key)} limit ${limit} is more than ${ratio} times the request ${request}.`)
      }
    }
  }
  // The Pod row checks the sums of what the containers set (a container's
  // limit also stands for its missing request): a pod is refused only when
  // none of its containers gives the value, and no Container default fills it.
  const pod = items.find(item => typeOf(item) === 'Pod')
  if (pod) {
    const limitKeys = new Set([...Object.keys(values(pod, 'max')), ...Object.keys(values(pod, 'maxLimitRequestRatio'))])
    for (const key of limitKeys) {
      if (!filled.limit[key]) out.push(`Pods in which no container sets a ${nice(key)} limit will be refused: the Pod limits need one, and no Container default gives it.`)
    }
    for (const key of Object.keys(values(pod, 'min'))) {
      if (!filled.request[key]) out.push(`Pods in which no container sets a ${nice(key)} request or limit will be refused: the Pod min needs one, and no Container default gives it.`)
    }
  }
  return out
}
