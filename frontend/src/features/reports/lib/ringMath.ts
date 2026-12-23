/**
 * ringMath.ts — Leaf pure helpers for the Cluster Dashboard ring/gauge mini-viz.
 *
 * No Vue, no side effects, no UI strings — unit-tested without mounting.
 * Owns the RingSpec prop contract plus fraction/color/severity leaves that
 * HealthHeroGauges and the panel headers assemble into RingSpec[] inline.
 */
import { getNodeBarColor, getNodeBarCssColor } from '@/lib/metricBarUtils'
import type { ResourceUsage, EventGroup, PodInfo } from './healthTypes'

/** RingSpec — one concentric ring: fill fraction (0..1) + resolved CSS color. */
export interface RingSpec {
  frac: number    // 0..1 fill fraction of this ring
  color: string   // resolved CSS color string (always a theme token, e.g. var(--status-success))
}

/** { crit, warn } — Alerts severity split (resources+extras unit). */
export interface AlertSeverityCounts {
  crit: number
  warn: number
}

/**
 * ringFraction — clamp num/den into 0..1. Guards div-by-zero and out-of-range.
 * div0 → 0, negative → 0, > den → 1.
 */
export function ringFraction(num: number, den: number): number {
  if (!Number.isFinite(num) || !Number.isFinite(den) || den <= 0) return 0
  if (num <= 0) return 0
  if (num >= den) return 1
  return num / den
}

/**
 * countRingColor — token for a count-based ring (nodes ready, services healthy…).
 * zero problems → success; all problems → error; some → warning; empty total → success.
 */
export function countRingColor(problemCount: number, total: number): string {
  if (total <= 0 || problemCount <= 0) return 'var(--status-success)'
  if (problemCount >= total) return 'var(--status-error)'
  return 'var(--status-warning)'
}

/**
 * resourceRingColor — CPU/RAM ring color, reusing the shared metricBarUtils 4-state
 * logic (incl. error-striped overcommit) so the hero gauges match the linear-bar rules.
 */
export function resourceRingColor(u: ResourceUsage): string {
  const state = getNodeBarColor(u.usage, u.requests > 0 ? u.requests : null, u.capacity)
  return getNodeBarCssColor(state)
}

/**
 * countAlertSeverity — counting unit: RESOURCES + extras.
 *   crit = Σ affectedResources.length over CRITICAL groups + crashLooping.length
 *   warn = Σ affectedResources.length over WARNING  groups + pendingPods.length
 * A resource in multiple groups is double-counted (accepted by design). Pure.
 */
export function countAlertSeverity(
  eventGroups: EventGroup[],
  crashLooping: PodInfo[],
  pendingPods: PodInfo[],
): AlertSeverityCounts {
  let crit = 0
  let warn = 0
  for (const g of eventGroups) {
    if (g.severity === 'critical') crit += g.affectedResources.length
    else warn += g.affectedResources.length
  }
  crit += crashLooping.length
  warn += pendingPods.length
  return { crit, warn }
}
