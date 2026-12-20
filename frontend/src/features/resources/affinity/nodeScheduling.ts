/**
 * nodeScheduling.ts — which nodes a workload's pods could run on with the
 * Affinity form as it is, after the scheduler's filters: nodeSelector,
 * required node affinity (any term; every condition of a term), taints with
 * the NoSchedule / NoExecute effect against the tolerations, and a cordon,
 * which is the node.kubernetes.io/unschedulable:NoSchedule taint to the
 * scheduler. A DaemonSet's pods carry tolerations its controller adds
 * (`DAEMONSET_TOLERATIONS`). Preferred terms and pod affinity rank or depend
 * on running pods, so they are not counted. Plus what the nodes offer for the
 * form's suggestions: label keys and values, taints, topology keys.
 */
import { expressionValues, obj, type AffinityForm, type Expression, type NodeTerm, type Obj, type Toleration } from './affinityModel'

export interface NodeTaint { key: string; value: string; effect: string }

export interface NodeInfo {
  name: string
  labels: Record<string, string>
  taints: NodeTaint[]
  unschedulable: boolean
}

/** The parts of a node object (as ListResources returns it) the form needs. */
export function nodeInfoOf(raw: unknown): NodeInfo | undefined {
  const node = obj(raw)
  const metadata = obj(node?.metadata)
  const name = typeof metadata?.name === 'string' ? metadata.name : ''
  if (!name) return undefined
  const spec = obj(node?.spec) ?? {}
  const labels = Object.fromEntries(Object.entries(obj(metadata?.labels) ?? {}).map(([k, v]) => [k, String(v)]))
  const taints = (Array.isArray(spec.taints) ? spec.taints : []).map(t => {
    const taint = obj(t) ?? {}
    return { key: String(taint.key ?? ''), value: String(taint.value ?? ''), effect: String(taint.effect ?? '') }
  })
  return { name, labels, taints, unschedulable: spec.unschedulable === true }
}

/** One identity per distinct taint, for maps and menus. */
export function taintId(t: NodeTaint): string {
  return `${t.key}\u0000${t.value}\u0000${t.effect}`
}

/** An integer as Kubernetes parses Gt / Lt values: digits only, optional sign. */
function integer(text: string | undefined): number {
  return text !== undefined && /^[+-]?\d+$/.test(text) ? Number.parseInt(text, 10) : Number.NaN
}

/** One node selector requirement against a node's labels (Gt / Lt compare integers). */
export function matchesExpression(labels: Record<string, string>, e: Expression): boolean {
  const key = e.key.trim()
  const has = Object.prototype.hasOwnProperty.call(labels, key)
  const value = labels[key]
  const values = expressionValues(e)
  switch (e.operator) {
    case 'In': return has && values.includes(value)
    case 'NotIn': return !has || !values.includes(value)
    case 'Exists': return has
    case 'DoesNotExist': return !has
    case 'Gt':
    case 'Lt': {
      const n = integer(value)
      const bound = integer(values[0])
      if (!has || Number.isNaN(n) || Number.isNaN(bound) || values.length !== 1) return false
      return e.operator === 'Gt' ? n > bound : n < bound
    }
    default: return false
  }
}

/**
 * A required node term against a node: every condition holds. A term with
 * nothing in it matches no node (as in Kubernetes); matchFields on
 * metadata.name is read, any other field is not known here and fails.
 */
export function matchesTerm(node: NodeInfo, term: NodeTerm): boolean {
  const expressions = term.expressions.filter(e => e.key.trim())
  const fields = Array.isArray(term.kept.matchFields) ? term.kept.matchFields as Obj[] : []
  if (expressions.length === 0 && fields.length === 0) return false
  const fieldsHold = fields.every(f => f.key === 'metadata.name'
    && matchesExpression({ 'metadata.name': node.name }, {
      key: 'metadata.name', operator: f.operator as Expression['operator'], values: Array.isArray(f.values) ? f.values.map(String) : [],
    }))
  return fieldsHold && expressions.every(e => matchesExpression(node.labels, e))
}

/** Whether a toleration tolerates a taint (Kubernetes' ToleratesTaint); an unknown operator does not. */
export function tolerates(t: Toleration, taint: NodeTaint): boolean {
  const key = t.key.trim()
  if (t.effect && t.effect !== taint.effect) return false
  if (t.operator === 'Exists') return !key || key === taint.key
  if (t.operator !== 'Equal') return false
  return key === taint.key && t.value.trim() === taint.value
}

const UNSCHEDULABLE: NodeTaint = { key: 'node.kubernetes.io/unschedulable', value: '', effect: 'NoSchedule' }

/**
 * Tolerations the DaemonSet controller adds to its pods, so a DaemonSet runs
 * on cordoned and pressured nodes; network-unavailable only with hostNetwork.
 */
export function daemonSetTolerations(hostNetwork: boolean): Toleration[] {
  const exists = (key: string, effect: Toleration['effect']): Toleration => ({ key: `node.kubernetes.io/${key}`, operator: 'Exists', value: '', effect })
  return [
    exists('not-ready', 'NoExecute'),
    exists('unreachable', 'NoExecute'),
    exists('disk-pressure', 'NoSchedule'),
    exists('memory-pressure', 'NoSchedule'),
    exists('pid-pressure', 'NoSchedule'),
    exists('unschedulable', 'NoSchedule'),
    ...(hostNetwork ? [exists('network-unavailable', 'NoSchedule')] : []),
  ]
}

export type Verdict = { fits: true } | { fits: false; reason: string }

/**
 * Whether pods with this form could be placed on the node. `extra` are
 * tolerations the pods get besides the form's (a DaemonSet's).
 */
export function fitsNode(node: NodeInfo, form: AffinityForm, extra: readonly Toleration[] = []): Verdict {
  const tolerations = [...form.tolerations, ...extra]
  const tolerated = (taint: NodeTaint) => tolerations.some(t => tolerates(t, taint))
  if (node.unschedulable && !tolerated(UNSCHEDULABLE)) return { fits: false, reason: 'cordoned' }
  for (const entry of form.nodeSelector) {
    const key = entry.key.trim()
    const value = entry.value.trim()
    if (key && node.labels[key] !== value) return { fits: false, reason: `nodeSelector ${key}=${value}` }
  }
  if (form.required.length > 0 && !form.required.some(term => matchesTerm(node, term))) {
    return { fits: false, reason: 'required node affinity' }
  }
  const taint = node.taints.find(tt => (tt.effect === 'NoSchedule' || tt.effect === 'NoExecute') && !tolerated(tt))
  if (taint) return { fits: false, reason: `taint ${taint.key}${taint.value ? `=${taint.value}` : ''}:${taint.effect}` }
  return { fits: true }
}

export interface NodeSuggestions {
  /** Label key → value → node count, keys sorted. */
  labels: Map<string, Map<string, number>>
  /** Distinct taints with their node count. */
  taints: (NodeTaint & { count: number })[]
  /** Label keys usable as a pod (anti-)affinity topologyKey, common ones first. */
  topologyKeys: string[]
}

const TOPOLOGY_FIRST = ['kubernetes.io/hostname', 'topology.kubernetes.io/zone', 'topology.kubernetes.io/region']

export function summarizeNodes(nodes: readonly NodeInfo[]): NodeSuggestions {
  const labels = new Map<string, Map<string, number>>()
  const taints = new Map<string, NodeTaint & { count: number }>()
  for (const node of nodes) {
    for (const [key, value] of Object.entries(node.labels)) {
      const values = labels.get(key) ?? new Map<string, number>()
      values.set(value, (values.get(value) ?? 0) + 1)
      labels.set(key, values)
    }
    for (const t of node.taints) {
      const id = taintId(t)
      const entry = taints.get(id) ?? { ...t, count: 0 }
      entry.count++
      taints.set(id, entry)
    }
  }
  const sorted = new Map([...labels.entries()].sort(([a], [b]) => a.localeCompare(b)))
  const topologyKeys = [
    ...TOPOLOGY_FIRST.filter(k => sorted.has(k)),
    ...[...sorted.keys()].filter(k => !TOPOLOGY_FIRST.includes(k) && /topology|zone|region|rack|hostname/.test(k)),
  ]
  return { labels: sorted, taints: [...taints.values()].sort((a, b) => b.count - a.count || a.key.localeCompare(b.key)), topologyKeys }
}

/**
 * Suggestion items: label keys, each with how many nodes have it. counted
 * false: suggestions that count nothing (a namespace's name), no count shown.
 */
export function labelKeyItems(labels: Map<string, Map<string, number>> | undefined, counted = true) {
  return [...(labels?.entries() ?? [])].map(([key, values]) => ({
    value: key, label: key, count: counted ? [...values.values()].reduce((a, b) => a + b, 0) : undefined,
  }))
}

/** Suggestion items: the values of one label key (with their node count when counted). */
export function labelValueItems(labels: Map<string, Map<string, number>> | undefined, key: string, counted = true) {
  return [...(labels?.get(key.trim())?.entries() ?? [])].map(([value, count]) => ({
    value, label: value || '(empty)', count: counted ? count : undefined,
  }))
}
