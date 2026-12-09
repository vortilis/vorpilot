/**
 * affinityModel.ts — the Affinity dialog's form and its round trip with a
 * workload's pod spec: nodeSelector, node affinity (required terms — OR of
 * groups, AND of conditions — and preferred weighted terms), tolerations, and
 * pod affinity / anti-affinity rules.
 *
 * What the form does not edit is kept, not dropped: a node term's
 * matchFields, a pod term's namespaces, namespaceSelector, matchLabelKeys and
 * mismatchLabelKeys travel in `kept` and come back unchanged; `keptNotes`
 * names them for the dialog ("kept as is, edit in YAML"). Values as read stay
 * as read — an empty label value is a real value — and only what the user
 * typed is cleaned of spaces and empty entries.
 *
 * The pod spec sits at spec.template.spec (Deployment, StatefulSet,
 * DaemonSet) or spec.jobTemplate.spec.template.spec (CronJob).
 */
import { extractSimpleName } from '@/lib/resourceUtils'

export type NodeOperator = 'In' | 'NotIn' | 'Exists' | 'DoesNotExist' | 'Gt' | 'Lt'
export type PodOperator = 'In' | 'NotIn' | 'Exists' | 'DoesNotExist'
export type TaintEffect = '' | 'NoSchedule' | 'PreferNoSchedule' | 'NoExecute'
/** Equal / Exists, or an operator the form does not know (kept as read). */
export type TolerationOperator = 'Equal' | 'Exists' | (string & {})

export interface Expression<Op extends string = NodeOperator> {
  key: string
  operator: Op
  values: string[]
  /** The values were typed in the form: spaces and empty entries are dropped. */
  typed?: boolean
}

export interface NodeTerm {
  expressions: Expression[]
  /** Fields of the term the form does not edit (matchFields). */
  kept: Record<string, unknown>
}

export interface PreferredNodeTerm extends NodeTerm {
  weight: number
}

export interface Toleration {
  key: string
  operator: TolerationOperator
  value: string
  effect: TaintEffect
  tolerationSeconds?: number
}

export interface PodRule {
  kind: 'affinity' | 'anti-affinity'
  mode: 'required' | 'preferred'
  weight: number
  topologyKey: string
  matchLabels: { key: string; value: string }[]
  expressions: Expression<PodOperator>[]
  /**
   * Fields of the term the form does not edit (namespaces, namespaceSelector,
   * …), and an empty labelSelector as read: it matches every pod, while no
   * selector matches none, so it must survive the round trip.
   */
  kept: Record<string, unknown>
}

export interface AffinityForm {
  nodeSelector: { key: string; value: string }[]
  required: NodeTerm[]
  preferred: PreferredNodeTerm[]
  tolerations: Toleration[]
  podRules: PodRule[]
}

/** Kinds the action edits, with where their pod spec sits. */
const POD_SPEC_PATHS: Record<string, string[]> = {
  deployments: ['spec', 'template', 'spec'],
  statefulsets: ['spec', 'template', 'spec'],
  daemonsets: ['spec', 'template', 'spec'],
  cronjobs: ['spec', 'jobTemplate', 'spec', 'template', 'spec'],
}

/** Where the pod spec sits for a resource type ('deployments' or 'apps.deployments'). */
export function podSpecPath(resourceType: string): string[] | undefined {
  return POD_SPEC_PATHS[extractSimpleName(resourceType)]
}

export type Obj = Record<string, unknown>

/** The value as a plain object, or undefined (arrays and scalars are not). */
export function obj(value: unknown): Obj | undefined {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Obj : undefined
}

function list(value: unknown): unknown[] {
  return Array.isArray(value) ? value : []
}

function str(value: unknown): string {
  return typeof value === 'string' ? value : value === undefined || value === null ? '' : String(value)
}

function omit(source: Obj, keys: string[]): Obj {
  return Object.fromEntries(Object.entries(source).filter(([key]) => !keys.includes(key)))
}

/** The object at `path` under `root`, or undefined. */
export function objectAt(root: unknown, path: readonly string[]): Obj | undefined {
  let node: Obj | undefined = obj(root)
  for (const key of path) node = obj(node?.[key])
  return node
}

/** The pod spec of a workload object, or undefined for a kind the action does not edit. */
export function podSpecOf(resource: unknown, resourceType: string): Obj | undefined {
  const path = podSpecPath(resourceType)
  return path ? objectAt(resource, path) : undefined
}

function expressionsOf<Op extends string>(value: unknown): Expression<Op>[] {
  return list(value).map(raw => {
    const e = obj(raw) ?? {}
    return { key: str(e.key), operator: str(e.operator) as Op, values: list(e.values).map(str) }
  })
}

function nodeTermOf(raw: unknown): NodeTerm {
  const term = obj(raw) ?? {}
  return { expressions: expressionsOf(term.matchExpressions), kept: omit(term, ['matchExpressions']) }
}

function podRulesOf(value: unknown, kind: PodRule['kind']): PodRule[] {
  const section = obj(value)
  if (!section) return []
  const rule = (raw: unknown, mode: PodRule['mode'], weight: number): PodRule => {
    const term = obj(raw) ?? {}
    const selector = obj(term.labelSelector)
    const kept = omit(term, ['topologyKey', 'labelSelector'])
    if (selector && selector.matchLabels === undefined && selector.matchExpressions === undefined) kept.labelSelector = selector
    return {
      kind, mode, weight,
      topologyKey: str(term.topologyKey),
      matchLabels: Object.entries(obj(selector?.matchLabels) ?? {}).map(([key, v]) => ({ key, value: str(v) })),
      expressions: expressionsOf<PodOperator>(selector?.matchExpressions),
      kept,
    }
  }
  return [
    ...list(section.requiredDuringSchedulingIgnoredDuringExecution).map(t => rule(t, 'required', 100)),
    ...list(section.preferredDuringSchedulingIgnoredDuringExecution).map(raw => {
      const p = obj(raw) ?? {}
      return rule(p.podAffinityTerm, 'preferred', Number(p.weight) || 1)
    }),
  ]
}

/** The form of a pod spec (an absent spec gives an empty form). */
export function formFromPodSpec(spec: unknown): AffinityForm {
  const s = obj(spec) ?? {}
  const affinity = obj(s.affinity) ?? {}
  const node = obj(affinity.nodeAffinity) ?? {}
  return {
    nodeSelector: Object.entries(obj(s.nodeSelector) ?? {}).map(([key, v]) => ({ key, value: str(v) })),
    required: list(obj(node.requiredDuringSchedulingIgnoredDuringExecution)?.nodeSelectorTerms).map(nodeTermOf),
    preferred: list(node.preferredDuringSchedulingIgnoredDuringExecution).map(raw => {
      const p = obj(raw) ?? {}
      return { ...nodeTermOf(p.preference), weight: Number(p.weight) || 1 }
    }),
    tolerations: list(s.tolerations).map(raw => {
      const t = obj(raw) ?? {}
      // An absent operator means Equal in Kubernetes.
      const toleration: Toleration = {
        key: str(t.key),
        operator: str(t.operator) || 'Equal',
        value: str(t.value),
        effect: str(t.effect) as TaintEffect,
      }
      if (typeof t.tolerationSeconds === 'number') toleration.tolerationSeconds = t.tolerationSeconds
      return toleration
    }),
    podRules: [...podRulesOf(affinity.podAffinity, 'affinity'), ...podRulesOf(affinity.podAntiAffinity, 'anti-affinity')],
  }
}

/** Operators that take no values. */
export function takesValues(operator: string): boolean {
  return operator !== 'Exists' && operator !== 'DoesNotExist'
}

/** The values a condition holds: as read, or cleaned when typed. */
export function expressionValues(e: Expression<string>): string[] {
  return e.typed ? e.values.map(v => v.trim()).filter(Boolean) : e.values
}

function expressionOut(e: Expression<string>): Obj {
  const out: Obj = { key: e.key.trim(), operator: e.operator }
  if (takesValues(e.operator)) out.values = expressionValues(e)
  return out
}

function nodeTermOut(term: NodeTerm): Obj {
  const out: Obj = { ...term.kept }
  const expressions = term.expressions.filter(e => e.key.trim())
  if (expressions.length) out.matchExpressions = expressions.map(expressionOut)
  return out
}

/** Whether a pod rule selects pods by anything (labels or conditions). */
export function podRuleSelects(rule: PodRule): boolean {
  return rule.matchLabels.some(l => l.key.trim()) || rule.expressions.some(e => e.key.trim())
}

function podTermOut(rule: PodRule): Obj {
  const out: Obj = { ...rule.kept, topologyKey: rule.topologyKey.trim() }
  if (!podRuleSelects(rule)) return out
  const selector: Obj = {}
  const labels = rule.matchLabels.filter(l => l.key.trim())
  if (labels.length) selector.matchLabels = Object.fromEntries(labels.map(l => [l.key.trim(), l.value.trim()]))
  const expressions = rule.expressions.filter(e => e.key.trim())
  if (expressions.length) selector.matchExpressions = expressions.map(expressionOut)
  out.labelSelector = selector
  return out
}

function podSectionOut(rules: PodRule[]): Obj | null {
  if (rules.length === 0) return null
  const required = rules.filter(r => r.mode === 'required').map(podTermOut)
  const preferred = rules.filter(r => r.mode === 'preferred').map(r => ({ weight: r.weight, podAffinityTerm: podTermOut(r) }))
  return {
    requiredDuringSchedulingIgnoredDuringExecution: required.length ? required : null,
    preferredDuringSchedulingIgnoredDuringExecution: preferred.length ? preferred : null,
  }
}

export interface PodSpecFields { nodeSelector: Obj | null; affinity: Obj | null; tolerations: Obj[] | null }

/**
 * The three pod spec fields the form owns, as they should be: `null` for a
 * field (or part of affinity) the form leaves empty, so a merge patch removes
 * it rather than keeping what was there. Empty rows are not written.
 */
export function podSpecFieldsFromForm(form: AffinityForm): PodSpecFields {
  const selector = form.nodeSelector.filter(e => e.key.trim())
  const required = form.required.map(nodeTermOut).filter(t => Object.keys(t).length > 0)
  const preferred = form.preferred
    .map(t => ({ weight: t.weight, preference: nodeTermOut(t) }))
    .filter(t => Object.keys(t.preference).length > 0)
  const nodeAffinity = required.length || preferred.length
    ? {
      requiredDuringSchedulingIgnoredDuringExecution: required.length ? { nodeSelectorTerms: required } : null,
      preferredDuringSchedulingIgnoredDuringExecution: preferred.length ? preferred : null,
    }
    : null
  const podAffinity = podSectionOut(form.podRules.filter(r => r.kind === 'affinity' && r.topologyKey.trim()))
  const podAntiAffinity = podSectionOut(form.podRules.filter(r => r.kind === 'anti-affinity' && r.topologyKey.trim()))
  const tolerations = form.tolerations
    .filter(t => t.key.trim() || t.operator === 'Exists')
    .map(t => {
      const out: Obj = { operator: t.operator }
      if (t.key.trim()) out.key = t.key.trim()
      if (t.operator !== 'Exists') out.value = t.value.trim()
      if (t.effect) out.effect = t.effect
      if (t.tolerationSeconds !== undefined && t.effect === 'NoExecute') out.tolerationSeconds = t.tolerationSeconds
      return out
    })
  return {
    nodeSelector: selector.length ? Object.fromEntries(selector.map(e => [e.key.trim(), e.value.trim()])) : null,
    affinity: nodeAffinity || podAffinity || podAntiAffinity ? { nodeAffinity, podAffinity, podAntiAffinity } : null,
    tolerations: tolerations.length ? tolerations : null,
  }
}

/**
 * The form as it will be written: empty rows gone, typed values cleaned. The
 * node count and "changed" go by it, so they never tell about rows Apply
 * would not write.
 */
export function normalizedForm(form: AffinityForm): AffinityForm {
  const fields = podSpecFieldsFromForm(form)
  return formFromPodSpec({ nodeSelector: fields.nodeSelector, affinity: fields.affinity, tolerations: fields.tolerations })
}

/** What the form keeps without editing, in words for the dialog. */
export function keptNotes(form: AffinityForm): string[] {
  const notes = new Set<string>()
  for (const term of [...form.required, ...form.preferred]) {
    for (const key of Object.keys(term.kept)) notes.add(`node term ${key}`)
  }
  for (const rule of form.podRules) {
    // An empty labelSelector is shown on its rule ("matches every pod").
    for (const key of Object.keys(rule.kept)) if (key !== 'labelSelector') notes.add(`pod term ${key}`)
  }
  for (const t of form.tolerations) {
    if (t.operator !== 'Equal' && t.operator !== 'Exists') notes.add(`toleration operator ${t.operator}`)
  }
  return [...notes]
}
