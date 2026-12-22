/**
 * quotaKinds.ts — the ResourceQuota create page's rules: the keys it offers
 * by section, the rows of keys made from a kind, a StorageClass or typed,
 * the scopes (two pairs in spec.scopes, PriorityClass in scopeSelector), the
 * checks before any call, the hints and the warnings. Pure.
 *
 * The checks follow ValidateResourceQuotaSpec: values not negative, whole
 * numbers for the counters (IsIntegerResourceName: the standard counters and
 * every key with a "/" that is not requests.*, count/* among them), and a
 * scope only with the resources it counts — the API checks that for the
 * standard names only. Two rules are the form's own, stricter than the API:
 * at least one resource, and no count/* key (but count/pods) and no
 * per-StorageClass key under a scope: the API takes them, but a pod scope
 * never counts them, so the quota would count nothing there. An extended
 * resource (requests.nvidia.com/gpu) under a pod scope is counted and stays
 * allowed.
 *
 * CrossNamespacePodAffinity and VolumeAttributesClass scopes are left to YAML:
 * the fields they live in are the scopes section's.
 */
import { getAt, type Path } from './objectPath'
import { isNegativeQuantity, isWholeQuantity, toNano } from './quantities'
import type { FormDoc } from './formDoc'
import type { DocTarget } from '../composables/useCreateDoc'

type Obj = Record<string, unknown>

export const HARD_PATH: Path = ['spec', 'hard']
export const SCOPES_PATH: Path = ['spec', 'scopes']
export const SELECTOR_PATH: Path = ['spec', 'scopeSelector', 'matchExpressions']

export function initialQuota(namespace: string): Obj {
  return { apiVersion: 'v1', kind: 'ResourceQuota', metadata: namespace ? { namespace } : {}, spec: {} }
}

// ─── keys ───────────────────────────────────────────────────────────────────

export interface QuotaKey {
  key: string
  label: string
  /** A counter: a whole number. */
  count?: boolean
}

export const QUOTA_SECTIONS: readonly { title: string; hint: string; keys: readonly QuotaKey[] }[] = [
  {
    title: 'CPU and memory',
    hint: 'A requests quota refuses pods whose containers set no request for it; a limits quota, those without a limit.',
    keys: [
      { key: 'requests.cpu', label: 'CPU requests' },
      { key: 'limits.cpu', label: 'CPU limits' },
      { key: 'requests.memory', label: 'Memory requests' },
      { key: 'limits.memory', label: 'Memory limits' },
    ],
  },
  {
    title: 'Ephemeral storage',
    hint: 'Local scratch space of containers: logs, emptyDir, writable layers.',
    keys: [
      { key: 'requests.ephemeral-storage', label: 'Requests' },
      { key: 'limits.ephemeral-storage', label: 'Limits' },
    ],
  },
  {
    title: 'Objects',
    hint: 'How many of each may exist in the namespace.',
    keys: [
      { key: 'pods', label: 'Pods', count: true },
      { key: 'services', label: 'Services', count: true },
      { key: 'services.loadbalancers', label: 'LoadBalancer Services', count: true },
      { key: 'services.nodeports', label: 'NodePorts', count: true },
      { key: 'configmaps', label: 'ConfigMaps', count: true },
      { key: 'secrets', label: 'Secrets', count: true },
    ],
  },
  {
    title: 'Storage',
    hint: 'Across all StorageClasses; per class in the rows below.',
    keys: [
      { key: 'requests.storage', label: 'Storage requested by PVCs' },
      { key: 'persistentvolumeclaims', label: 'PVCs', count: true },
    ],
  },
]

const FIXED_KEYS: readonly string[] = QUOTA_SECTIONS.flatMap(section => section.keys.map(k => k.key))

/** The count/ key of a kind: count/<plural> for core, count/<plural>.<group> otherwise. */
export function countKey(resource: { group: string; name: string }): string {
  return resource.group ? `count/${resource.name}.${resource.group}` : `count/${resource.name}`
}

const CLASS_INFIX = '.storageclass.storage.k8s.io/'
export type ClassResource = 'requests.storage' | 'persistentvolumeclaims'
export const CLASS_RESOURCES: readonly { value: ClassResource; label: string }[] = [
  { value: 'requests.storage', label: 'Storage requested' },
  { value: 'persistentvolumeclaims', label: 'PVCs' },
]

export function classKey(className: string, resource: ClassResource): string {
  return `${className}${CLASS_INFIX}${resource}`
}

/** A row of the page: a key made from a kind, a StorageClass or typed, and its value as typed. */
export type QuotaRow =
  | { id: number; kind: 'count'; target: string; value: string }
  | { id: number; kind: 'class'; className: string; resource: ClassResource; value: string }
  | { id: number; kind: 'other'; key: string; value: string }

export type QuotaRowKind = QuotaRow['kind']

/** The hard key a row makes ('' while it is incomplete). */
export function rowKey(row: QuotaRow): string {
  if (row.kind === 'count') return row.target
  if (row.kind === 'class') return row.className.trim() ? classKey(row.className.trim(), row.resource) : ''
  return row.key.trim()
}

/** Where a row's errors are kept until it has a key (a key's errors are on its hard path). */
export const rowErrorKey = (row: QuotaRow): string => `quotaRow.${row.id}`

/** The hard path of a key, as the page keeps errors (the server's spec.hard[key], see quotaCauseAlias). */
export const hardErrorKey = (key: string): string => `spec.hard.${key}`

/** The server names a hard key in brackets: spec.hard[requests.cpu] → spec.hard.requests.cpu. */
export function quotaCauseAlias(causePath: string): string {
  return causePath.replace(/^spec\.hard\[([^\]]*)\]/, 'spec.hard.$1')
}

/** Writes the rows' keys into spec.hard, beside the section fields' keys (which stay). */
export function hardWithRows(hard: Obj | undefined, rows: readonly QuotaRow[]): Obj {
  const out: Obj = {}
  for (const [key, value] of Object.entries(hard ?? {})) if (FIXED_KEYS.includes(key)) out[key] = value
  // A row never writes a section field's key: that field owns it (the check says so).
  for (const row of rows) {
    const key = rowKey(row)
    const value = row.value.trim()
    if (key && value && toNano(value) !== null && !FIXED_KEYS.includes(key) && !(key in out)) out[key] = value
  }
  return out
}

// ─── scopes ─────────────────────────────────────────────────────────────────

/** A pair's choice: 'any' (neither scope) or one of the pair's two scopes. */
export type PairChoice = string

export const TERMINATING_CHOICES = [
  { value: 'any', label: 'Any pod' },
  { value: 'Terminating', label: 'Pods with a deadline (Terminating)' },
  { value: 'NotTerminating', label: 'Pods without a deadline (NotTerminating)' },
] as const

export const BEST_EFFORT_CHOICES = [
  { value: 'any', label: 'Any pod' },
  { value: 'BestEffort', label: 'Pods without requests or limits (BestEffort)' },
  { value: 'NotBestEffort', label: 'Pods with requests or limits (NotBestEffort)' },
] as const

export type PriorityChoice = 'any' | 'In' | 'NotIn'
export const PRIORITY_CHOICES: readonly { value: PriorityChoice; label: string }[] = [
  { value: 'any', label: 'Any priority' },
  { value: 'In', label: 'Only these priority classes' },
  { value: 'NotIn', label: 'All but these priority classes' },
]

const PAIRS = { terminating: ['Terminating', 'NotTerminating'], bestEffort: ['BestEffort', 'NotBestEffort'] } as const
export type ScopePair = keyof typeof PAIRS

export function scopesOf(object: Obj): string[] {
  const list = getAt(object, SCOPES_PATH)
  return Array.isArray(list) ? list.filter((s): s is string => typeof s === 'string') : []
}

export function pairChoice(object: Obj, pair: ScopePair): PairChoice {
  return scopesOf(object).find(scope => (PAIRS[pair] as readonly string[]).includes(scope)) ?? 'any'
}

/** The scopes with one pair's choice replaced (the other pair and other scopes stay). */
export function scopesWithPair(object: Obj, pair: ScopePair, choice: PairChoice): string[] | undefined {
  const kept = scopesOf(object).filter(scope => !(PAIRS[pair] as readonly string[]).includes(scope))
  const next = choice === 'any' ? kept : [...kept, choice]
  return next.length > 0 ? next : undefined
}

interface Expression { scopeName?: unknown; operator?: unknown; values?: unknown }

function expressions(object: Obj): Expression[] {
  const list = getAt(object, SELECTOR_PATH)
  return Array.isArray(list) ? list as Expression[] : []
}

/** The index of the PriorityClass expression, or -1. */
export function priorityIndex(object: Obj): number {
  return expressions(object).findIndex(e => e?.scopeName === 'PriorityClass')
}

export function priorityChoice(object: Obj): PriorityChoice {
  const found = expressions(object)[priorityIndex(object)]
  return found?.operator === 'In' || found?.operator === 'NotIn' ? found.operator : 'any'
}

/** The scope selector with the PriorityClass expression set or removed (values kept across In/NotIn). */
export function selectorWithPriority(object: Obj, choice: PriorityChoice): Obj | undefined {
  const all = expressions(object)
  const at = priorityIndex(object)
  const values = at >= 0 && Array.isArray(all[at].values) ? all[at].values : []
  const others = all.filter((_, index) => index !== at)
  const next = choice === 'any' ? others : [...others, { scopeName: 'PriorityClass', operator: choice, values }]
  return next.length > 0 ? { matchExpressions: next } : undefined
}

/** The pod scopes the quota has: from scopes and from the selector. */
export function podScopes(object: Obj): string[] {
  const fromSelector = expressions(object).map(e => e?.scopeName).filter((s): s is string => typeof s === 'string')
  return [...new Set([...scopesOf(object), ...fromSelector])]
}

// ─── checks ─────────────────────────────────────────────────────────────────

const STANDARD = new Set([
  'cpu', 'memory', 'ephemeral-storage', 'requests.cpu', 'requests.memory', 'requests.storage', 'requests.ephemeral-storage',
  'limits.cpu', 'limits.memory', 'limits.ephemeral-storage', 'pods', 'resourcequotas', 'services', 'replicationcontrollers',
  'secrets', 'persistentvolumeclaims', 'configmaps', 'services.nodeports', 'services.loadbalancers',
])
const INTEGER = new Set([
  'pods', 'resourcequotas', 'services', 'replicationcontrollers', 'secrets', 'configmaps', 'persistentvolumeclaims',
  'services.nodeports', 'services.loadbalancers', 'pid',
])
const POD_COMPUTE = new Set(['cpu', 'memory', 'requests.cpu', 'requests.memory', 'limits.cpu', 'limits.memory'])

/** IsStandardQuotaResourceName. */
function isStandard(key: string): boolean {
  return STANDARD.has(key) || key.startsWith('hugepages-') || key.startsWith('requests.hugepages-')
}

/** IsIntegerResourceName: the counters, and an extended resource name (a "/" outside kubernetes.io, not requests.*). */
export function isIntegerKey(key: string): boolean {
  if (INTEGER.has(key)) return true
  const native = !key.includes('/') || key.includes('kubernetes.io/')
  return !native && !key.startsWith('requests.')
}

/** IsResourceQuotaScopeValidForResource, for the pod scopes the page offers. */
function scopeCounts(scope: string, key: string): boolean {
  if (scope === 'BestEffort') return key === 'pods'
  return key === 'pods' || POD_COMPUTE.has(key)
}

/** Why a key is never counted under the scopes, or null. */
export function scopeConflict(key: string, scopes: readonly string[]): string | null {
  if (scopes.length === 0) return null
  if (isStandard(key)) {
    const scope = scopes.find(s => !scopeCounts(s, key))
    return scope ? `Not counted with the scope ${scope}` : null
  }
  // The form's own rule (see the header): the API takes these, a pod scope never counts them.
  if ((key.startsWith('count/') && key !== 'count/pods') || key.includes(CLASS_INFIX)) return 'Never counted with a scope'
  return null
}

/** What is wrong with a value of a key, or null (ValidateResourceQuantityValue). */
export function valueError(key: string, value: string): string | null {
  if (toNano(value) === null) return 'Must be a quantity, like 500m or 1Gi'
  if (isNegativeQuantity(value)) return 'Must not be negative'
  if (isIntegerKey(key) && !isWholeQuantity(value)) return 'Must be a whole number'
  return null
}

function hardOf(object: Obj): Record<string, string> {
  const hard = getAt(object, HARD_PATH)
  const out: Record<string, string> = {}
  if (typeof hard === 'object' && hard !== null) for (const [k, v] of Object.entries(hard)) out[k] = String(v ?? '')
  return out
}

/** The checks before any call, by error key. */
export function quotaChecks(doc: FormDoc, rows: readonly QuotaRow[]): Record<string, string> {
  const errors: Record<string, string> = {}
  const scopes = podScopes(doc.object)
  const hard = hardOf(doc.object)
  const seen = new Set<string>()
  for (const row of rows) {
    const key = rowKey(row)
    if (!key) {
      if (row.value.trim()) errors[rowErrorKey(row)] = row.kind === 'class' ? 'Pick a StorageClass' : row.kind === 'count' ? 'Pick a kind' : 'Type the resource'
      continue
    }
    if (FIXED_KEYS.includes(key)) {
      errors[rowErrorKey(row)] = `${key} has its own field`
      continue
    }
    if (seen.has(key)) {
      errors[rowErrorKey(row)] = `${key} is in another row`
      continue
    }
    seen.add(key)
    if (!row.value.trim()) errors[rowErrorKey(row)] = 'Required'
    else {
      const error = valueError(key, row.value.trim())
      if (error) errors[rowErrorKey(row)] = error
    }
  }
  for (const [key, value] of Object.entries(hard)) {
    const error = valueError(key, value) ?? scopeConflict(key, scopes)
    if (error) errors[hardErrorKey(key)] = error
  }
  // The form's own rule: a quota with nothing in it limits nothing.
  if (Object.keys(hard).length === 0 && !rows.some(row => rowKey(row) && row.value.trim())) {
    errors['spec.hard'] = 'Set at least one resource'
  }
  const at = priorityIndex(doc.object)
  if (at >= 0) {
    const values = expressions(doc.object)[at].values
    if (!Array.isArray(values) || values.length === 0) errors[`spec.scopeSelector.matchExpressions[${at}].values`] = 'Pick at least one priority class'
  }
  return errors
}

/** Every field the page draws (with its error key). */
export function quotaTargets<Tab extends string>(object: Obj, tab: Tab): DocTarget<Tab>[] {
  const out: DocTarget<Tab>[] = ['spec', 'spec.hard', 'spec.scopes', 'spec.scopeSelector'].map(path => ({ path, tab }))
  for (const key of Object.keys(hardOf(object))) out.push({ path: hardErrorKey(key), tab })
  for (const key of FIXED_KEYS) out.push({ path: hardErrorKey(key), tab })
  // A cause on the PriorityClass expression shows at its values (the only part the page draws).
  const at = priorityIndex(object)
  if (at >= 0) out.push({ path: `spec.scopeSelector.matchExpressions[${at}].values`, tab })
  return out
}

// ─── what the namespace holds ───────────────────────────────────────────────

/** A LimitRange of the namespace, as the quota page keeps it: which defaults its Container row gives. */
export interface LimitRangeDefaults {
  name: string
  /** Resource names with a default request (defaultRequest). */
  requests: string[]
  /** Resource names with a default limit (default). */
  limits: string[]
}

export function limitRangeDefaults(item: Obj): LimitRangeDefaults | null {
  const name = (item.metadata as { name?: unknown } | undefined)?.name
  if (typeof name !== 'string') return null
  // The stored object is filled by the API already: a max alone shows as a default here.
  const limits = getAt(item, ['spec', 'limits'])
  const container = Array.isArray(limits) ? limits.find(l => (l as Obj)?.type === 'Container') as Obj | undefined : undefined
  const keys = (field: string) => Object.keys((container?.[field] as Obj | undefined) ?? {})
  return { name, requests: keys('defaultRequest'), limits: keys('default') }
}

/**
 * Pods refused for lack of a default: a requests.cpu (or cpu) quota needs a
 * request on every container, which a container that sets neither request
 * nor limit gets only from a LimitRange's defaultRequest (a limit alone
 * stands for the request); a limits.cpu quota needs a limit, from a default
 * limit. Same for memory. With a scope only the pods the quota counts are
 * checked. Nothing is said when the LimitRanges could not be read in full
 * (null).
 */
export function missingDefaults(
  hardKeys: readonly string[], limitRanges: readonly LimitRangeDefaults[] | null, scoped = false,
): string[] {
  if (!limitRanges) return []
  const has = (field: 'requests' | 'limits', resource: string) => limitRanges.some(lr => lr[field].includes(resource))
  const pods = scoped ? 'Pods this quota counts' : 'Pods'
  const out: string[] = []
  for (const resource of ['cpu', 'memory']) {
    const name = resource === 'cpu' ? 'CPU' : 'memory'
    if ((hardKeys.includes(`requests.${resource}`) || hardKeys.includes(resource)) && !has('requests', resource)) {
      out.push(`${pods} with a container that sets neither a ${name} request nor a limit will be refused: no LimitRange here gives a default request.`)
    }
    if (hardKeys.includes(`limits.${resource}`) && !has('limits', resource)) {
      out.push(`${pods} with a container that sets no ${name} limit will be refused: no LimitRange here gives a default limit.`)
    }
  }
  return out
}

/** Said once under those warnings: the order of the two objects does not matter. */
export const LIMIT_RANGE_NOTE =
  'A LimitRange with defaults in this namespace avoids it, created before or after this quota: defaults apply when pods are created.'

/** What each scope means, said under the scopes. */
export const SCOPE_HINTS = {
  terminating: 'Terminating: pods that set activeDeadlineSeconds themselves.',
  bestEffort: 'BestEffort pods set no requests or limits; such a quota can only count pods.',
  priority: 'Only pods of the matching priority classes are counted.',
  yaml: 'CrossNamespacePodAffinity and VolumeAttributesClass scopes can be set in YAML.',
}
