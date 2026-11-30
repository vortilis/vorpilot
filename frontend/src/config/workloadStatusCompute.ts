/**
 * workloadStatusCompute.ts — Color computation for workload controller columns.
 *
 * Pure functions that determine cell/row color for:
 * - Deployments/StatefulSets: READY "X/Y" ratio
 * - DaemonSets/ReplicaSets: separate DESIRED vs READY counts
 * - Jobs: STATUS text
 *
 * Reuses PodUIColor type (success | warning | error | info | muted).
 */

import type { PodUIColor } from '@/services/adapters/types'

// =============================================================================
// Deploy / StatefulSet — READY "X/Y" ratio
// =============================================================================

/**
 * Parse "X/Y" ready ratio string and return color.
 * Returns null for unparseable values.
 */
export function computeReadyRatioColor(value: string): PodUIColor | null {
  if (!value || value === '-' || value === '<none>') return null

  const match = value.match(/^(\d+)\/(\d+)$/)
  if (!match) return null

  const ready = parseInt(match[1], 10)
  const desired = parseInt(match[2], 10)

  if (desired === 0) return 'muted'
  if (ready === desired) return 'success'
  if (ready === 0) return 'error'
  return 'warning'
}

// =============================================================================
// DaemonSet / ReplicaSet — separate DESIRED & READY counts
// =============================================================================

/**
 * Compare desired vs ready counts and return color.
 * Returns null for unparseable values.
 */
export function computeReadyCountColor(desired: string, ready: string): PodUIColor | null {
  const d = parseInt(desired, 10)
  const r = parseInt(ready, 10)

  if (isNaN(d) || isNaN(r)) return null

  if (d === 0) return 'muted'
  if (r === d) return 'success'
  if (r === 0) return 'error'
  return 'warning'
}

// =============================================================================
// Jobs — STATUS text
// =============================================================================

/**
 * Map job status text to color.
 * Returns null for unknown/empty status.
 */
export function computeJobStatusColor(status: string): PodUIColor | null {
  if (!status) return null

  switch (status) {
    case 'Complete':
      return 'muted'
    case 'Failed':
      return 'error'
    case 'Running':
      return 'info'
    case 'Suspended':
    case 'Pending':
      return 'warning'
    default:
      return null
  }
}
