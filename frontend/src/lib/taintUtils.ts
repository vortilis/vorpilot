/**
 * taintUtils.ts — Node taint classification for table display.
 *
 * Colors the Taints column by *meaning*, not by effect. In most production
 * clusters the majority of nodes carry benign pool/role taints (dedicated,
 * control-plane) — coloring those makes the column visual noise. Only node
 * lifecycle taints — cluster-autoscaler teardown and node-down / cordon
 * conditions — should draw the eye.
 *
 * Severity tiers:
 *   'error'   — node is being torn down, or is down/unreachable (urgent)
 *   'warning' — node is a soft deletion candidate, or cordoned (transitional)
 *   'none'    — benign taints, or no taints
 *
 * To highlight more states, extend RED_TAINT_PATTERNS / AMBER_TAINT_PATTERNS
 * (e.g. memory/disk/pid-pressure NodeCondition taints).
 */

export type TaintSeverity = 'error' | 'warning' | 'none'

export interface TaintLike {
  key: string
  value?: string
  effect: string
}

// Node actively being deleted by cluster-autoscaler, reported down/unreachable
// by the node controller, or under kubelet resource pressure (evicting pods).
// Most urgent — outranks everything.
const RED_TAINT_PATTERNS: RegExp[] = [
  /ToBeDeletedByClusterAutoscaler/i,          // autoscaler is deleting the node now
  /node\.kubernetes\.io\/not-ready/i,         // node controller: node not ready
  /node\.kubernetes\.io\/unreachable/i,       // node controller: node unreachable
  /node\.kubernetes\.io\/(memory|disk|pid)-pressure/i, // kubelet resource pressure
]

// Transitional: soft deletion candidate, or manually cordoned.
const AMBER_TAINT_PATTERNS: RegExp[] = [
  /DeletionCandidateOfClusterAutoscaler/i, // autoscaler flagged for future deletion
  /node\.kubernetes\.io\/unschedulable/i,  // cordoned (kubectl cordon / drain)
]

function matchesAny(key: string, patterns: RegExp[]): boolean {
  return patterns.some(p => p.test(key))
}

/**
 * Highest-severity classification across a node's taints.
 * Red outranks amber outranks none; empty/absent taints → 'none'.
 */
export function classifyNodeTaints(taints: TaintLike[] | undefined): TaintSeverity {
  if (!taints || taints.length === 0) return 'none'
  let severity: TaintSeverity = 'none'
  for (const t of taints) {
    if (matchesAny(t.key, RED_TAINT_PATTERNS)) return 'error' // can't be beaten — early out
    if (matchesAny(t.key, AMBER_TAINT_PATTERNS)) severity = 'warning'
  }
  return severity
}

/**
 * Tailwind text-color class for the aggregate taint severity of a node.
 * 'none' → muted (benign count present but not attention-grabbing).
 * Mirrors the status tokens used in metricBarUtils / NodePodCountCell.
 */
export function getNodeTaintColorClass(taints: TaintLike[] | undefined): string {
  switch (classifyNodeTaints(taints)) {
    case 'error': return 'text-status-error'
    case 'warning': return 'text-status-warning'
    default: return 'text-muted-foreground'
  }
}
