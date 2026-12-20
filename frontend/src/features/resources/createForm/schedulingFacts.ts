/**
 * schedulingFacts.ts — what the create page's Scheduling section says about
 * the rules being written: how many nodes the pods can run on, and pod rules
 * whose labels went stale. Pure; built on the Affinity feature's model.
 *
 * A node picked by name skips the scheduler: no rule, cordon or NoSchedule
 * taint applies, the pods go there or nowhere — so the count is replaced by
 * "goes to this node" (or a warning when no node has that name).
 *
 * A pod rule copies the pod labels when it is added (the "spread replicas"
 * preset); the labels then follow the object's name and the rule does not. A
 * rule that names a label key the pods have, with another value, most likely
 * meant these pods: it is pointed out.
 */
import { fitsNode, type NodeInfo } from '../affinity/nodeScheduling'
import type { AffinityForm, PodRule, Toleration } from '../affinity/affinityModel'

export type NodeFit =
  | { kind: 'count'; fitting: number; total: number }
  | { kind: 'named'; name: string; exists: boolean }

/** Where the pods can run, given the written rules, the extra tolerations a DaemonSet gets, and a node by name. */
export function nodeFit(
  nodes: readonly NodeInfo[], written: AffinityForm, extra: readonly Toleration[], nodeName: string,
): NodeFit {
  const name = nodeName.trim()
  if (name) return { kind: 'named', name, exists: nodes.some(node => node.name === name) }
  return { kind: 'count', fitting: nodes.filter(node => fitsNode(node, written, extra).fits).length, total: nodes.length }
}

/** Labels of pod rules that differ from the pods' own value for the same key ("app=web" when the pods are app=web-api). */
export function staleRuleLabels(rules: readonly PodRule[], podLabels: Record<string, string>): string[] {
  const stale = new Set<string>()
  for (const rule of rules) {
    for (const label of rule.matchLabels) {
      const key = label.key.trim()
      const own = podLabels[key]
      if (key && own !== undefined && own !== label.value.trim()) stale.add(`${key}=${label.value.trim()}`)
    }
  }
  return [...stale]
}
