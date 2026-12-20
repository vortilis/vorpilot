/**
 * pdbKinds.ts — the PodDisruptionBudget create page's rules: the budget
 * (Min available or Max unavailable — the server refuses both), its checks,
 * what the disruption controller will make of it, the warnings, and where a
 * server error lands. Pure, over the form's object.
 *
 * Which budget is chosen is read from the object; a chosen one still empty
 * is read from its shown mark (formDoc.showField), and its value is required:
 * without one the server takes a budget that never allows an eviction.
 *
 * The arithmetic follows the disruption controller: a percent is rounded up,
 * in Min available and Max unavailable alike; an integer Min available is set
 * against the selected pods, anything else against the scale of their
 * owners (here: the pods with a scalable owner — a ReplicaSet, a StatefulSet,
 * a custom controller; a pod without an owner is left out). One pod of a
 * DaemonSet or a Job, or no owner at all, and such a budget allows no
 * eviction (noScale). Evictions allowed = the ready pods not being deleted −
 * those that must stay.
 */
import { getAt, type Path } from './objectPath'
import { hideField, isShown, removeField, showField, type FormDoc } from './formDoc'
import { pushTargets, prefixed } from './fieldPatterns'
import { SELECTOR_FIELDS, selectorErrors } from './labelSelectors'
import type { SelectedPod } from '../composables/useSelectedPods'
import type { DocTarget } from '../composables/useCreateDoc'

export type BudgetKind = 'minAvailable' | 'maxUnavailable'
export const BUDGET_KINDS: readonly { value: BudgetKind; label: string }[] = [
  { value: 'minAvailable', label: 'Min available' },
  { value: 'maxUnavailable', label: 'Max unavailable' },
]

export const SELECTOR_PATH: Path = ['spec', 'selector']
export const budgetPath = (kind: BudgetKind): Path => ['spec', kind]

export const EVICTION_POLICY_PATH: Path = ['spec', 'unhealthyPodEvictionPolicy']
/** unhealthyPodEvictionPolicy is taken from this minor (beta, on by default; GA in 1.31). */
export const EVICTION_POLICY_MINOR = 27
export const EVICTION_POLICIES = [
  { value: '', label: 'Not set (IfHealthyBudget)' },
  { value: 'IfHealthyBudget', label: 'IfHealthyBudget' },
  { value: 'AlwaysAllow', label: 'AlwaysAllow' },
] as const

type Obj = Record<string, unknown>

/** A new budget: every pod of the namespace until a selector is set, Min available chosen. */
export function initialPdb(namespace: string): Obj {
  return {
    apiVersion: 'policy/v1', kind: 'PodDisruptionBudget', metadata: namespace ? { namespace } : {},
    spec: { selector: {} },
  }
}

/** The chosen budget: the one the object holds, else the one marked shown, else Min available. */
export function budgetKindOf(doc: FormDoc): BudgetKind {
  if (getAt(doc.object, budgetPath('maxUnavailable')) !== undefined) return 'maxUnavailable'
  if (getAt(doc.object, budgetPath('minAvailable')) !== undefined) return 'minAvailable'
  return isShown(doc, budgetPath('maxUnavailable')) ? 'maxUnavailable' : 'minAvailable'
}

/** Chooses a budget: the other one goes, with its text and mark. */
export function setBudgetKind(doc: FormDoc, kind: BudgetKind): void {
  const other: BudgetKind = kind === 'minAvailable' ? 'maxUnavailable' : 'minAvailable'
  removeField(doc, budgetPath(other))
  hideField(doc, budgetPath(other))
  showField(doc, budgetPath(kind))
}

/** What is wrong with a budget value (a whole number ≥ 0, or a percent up to 100%), or null. */
export function budgetValueError(value: unknown): string | null {
  if (typeof value === 'number') return value < 0 ? 'Must be at least 0' : null
  if (typeof value !== 'string') return 'Required'
  if (!/^[0-9]+%$/.test(value)) return 'A whole number or a percent, like 50%'
  return Number(value.slice(0, -1)) > 100 ? 'At most 100%' : null
}

/** The checks before any call, by field path. */
export function pdbChecks(doc: FormDoc): Record<string, string> {
  const errors = selectorErrors(getAt(doc.object, SELECTOR_PATH), 'spec.selector')
  const kind = budgetKindOf(doc)
  const value = getAt(doc.object, budgetPath(kind))
  const bad = value === undefined ? 'Required' : budgetValueError(value)
  if (bad) errors[`spec.${kind}`] = bad
  return errors
}

const SPEC_FIELDS = ['', 'selector', 'minAvailable', 'maxUnavailable', 'unhealthyPodEvictionPolicy']

/** Every field the page draws; spec itself too, where "cannot be both set" lands. */
export function pdbTargets<Tab extends string>(object: Obj, tab: Tab): DocTarget<Tab>[] {
  const out: DocTarget<Tab>[] = []
  pushTargets(out, object, ['spec'], [...SPEC_FIELDS, ...prefixed('selector', SELECTOR_FIELDS)], tab)
  return out
}

/** The selector stays even empty: {} is every pod of the namespace, no selector none. */
export function pdbKeep(path: Path): boolean {
  return path.length === 2 && path[0] === 'spec' && path[1] === 'selector'
}

// ─── the controller's arithmetic ─────────────────────────────────────────────

/** Owners the controller cannot take a scale from. */
const UNSCALABLE = new Set(['DaemonSet', 'Job'])

export function hasScalableOwner(pod: SelectedPod): boolean {
  return pod.ownerKind !== null && !UNSCALABLE.has(pod.ownerKind)
}

/**
 * How many pods must stay, given the budget and the owners' scale (an
 * integer Min available is itself the answer); null without a usable value.
 */
export function desiredHealthy(kind: BudgetKind, value: unknown, scale: number): number | null {
  if (budgetValueError(value) !== null) return null
  const percent = typeof value === 'string'
  const of = (total: number) => (percent ? Math.ceil((Number((value as string).slice(0, -1)) * total) / 100) : value as number)
  if (kind === 'minAvailable') return percent ? of(scale) : value as number
  return Math.max(0, scale - Math.min(of(scale), scale))
}

/** Whether the controller sets this budget against the owners' scale (not the pods' count). */
export function usesScale(kind: BudgetKind, value: unknown): boolean {
  return kind === 'maxUnavailable' || typeof value === 'string'
}

/**
 * Whether the controller allows no eviction at all whatever the pods' state:
 * a budget set against the scale (Max unavailable, a percent) over pods of
 * which one has an owner it cannot scale (it gives up on the whole budget),
 * or none has an owner (the expected count is 0).
 */
export function noScale(kind: BudgetKind, value: unknown, pods: readonly SelectedPod[] | null): boolean {
  if (!pods || pods.length === 0 || !usesScale(kind, value)) return false
  return pods.some(pod => pod.ownerKind !== null && !hasScalableOwner(pod)) || !pods.some(hasScalableOwner)
}

/**
 * The example under the budget: with the workload's replicas while the
 * selector is the one filled from it, else with the pods selected now; none
 * evictable when the controller cannot count the pods' replicas (noScale).
 */
export function budgetExample(kind: BudgetKind, value: unknown, replicas: number | undefined, pods: readonly SelectedPod[] | null): string | null {
  const now = replicas === undefined
  if (now && !pods) return null
  if (budgetValueError(value) === null && noScale(kind, value, pods)) {
    return `Now ${pods!.length} ${pods!.length === 1 ? 'pod' : 'pods'}: no pod can be evicted.`
  }
  const selected = now ? pods!.length : replicas
  const scale = now ? pods!.filter(hasScalableOwner).length : replicas
  // What the budget is set against: the pods for a whole Min available, the scale otherwise.
  const total = usesScale(kind, value) ? scale : selected
  const stay = desiredHealthy(kind, value, scale)
  if (stay === null || total === 0) return null
  const evictable = Math.max(0, total - stay)
  const start = now ? `Now ${total} ${total === 1 ? 'pod' : 'pods'}` : `With ${total} ${total === 1 ? 'replica' : 'replicas'}`
  if (evictable === 0) return `${start}: all must stay up, no pod can be evicted.`
  return `${start}: at least ${stay} ${stay === 1 ? 'stays' : 'stay'} up, ${evictable} can be evicted at a time.`
}

/**
 * The warnings about the budget against the pods selected now: no eviction
 * possible (set against the ready ones), owners the controller cannot scale,
 * pods without an owner.
 */
export function budgetWarnings(kind: BudgetKind, value: unknown, pods: readonly SelectedPod[] | null): string[] {
  const out: string[] = []
  if (budgetValueError(value) !== null) return out
  if ((value === 0 || value === '0%') && kind === 'maxUnavailable') {
    out.push('Max unavailable 0: no pod can ever be evicted, and draining a node will wait.')
  }
  if (!pods || pods.length === 0) return out
  const ready = pods.filter(pod => pod.ready).length
  const stay = desiredHealthy(kind, value, pods.filter(hasScalableOwner).length)
  if (out.length === 0 && noScale(kind, value, pods)) {
    out.push("No pod can be evicted: the controller cannot count these pods' replicas, and draining a node will wait.")
  } else if (out.length === 0 && stay !== null && ready - stay <= 0) {
    out.push(`With ${ready} ready ${ready === 1 ? 'pod' : 'pods'} now, no pod can be evicted: draining a node will wait.`)
  }
  if (usesScale(kind, value)) {
    if (pods.some(pod => pod.ownerKind !== null && !hasScalableOwner(pod))) {
      out.push('Some of these pods have no scalable owner: use a whole number in Min available.')
    }
    if (pods.some(pod => pod.ownerKind === null)) {
      out.push('Pods without an owner are not counted: use a whole number in Min available.')
    }
  }
  return out
}
