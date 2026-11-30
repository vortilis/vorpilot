/**
 * lib/metricBarUtils.ts — Shared logic for metric bar cells.
 *
 * Pure functions for color determination, percentage calculations, and formatting.
 * Used by NodeMetricBarCell, NodePodCountCell, NsMetricBarCell, NsQuotaCell,
 * namespaces.ts middleware, and their tests.
 */

/**
 * Node metric bar color determination (4 states).
 * @returns 'success' | 'warning' | 'error' | 'error-striped'
 */
export function getNodeBarColor(
  usageNum: number,
  requestNum: number | null,
  allocNum: number
): 'success' | 'warning' | 'error' | 'error-striped' {
  const r = requestNum ?? 0
  if (usageNum < r) return 'success'
  if (usageNum < allocNum * 0.9) return 'warning'
  if (usageNum < allocNum * 0.99) return 'error'
  return 'error-striped'
}

/**
 * Map color state to CSS variable.
 */
export function getNodeBarCssColor(colorState: string): string {
  switch (colorState) {
    case 'success': return 'var(--status-success)'
    case 'warning': return 'var(--status-warning)'
    case 'error': return 'var(--status-error)'
    case 'error-striped': return 'var(--status-error)' // striped via CSS class
    default: return 'transparent'
  }
}

/**
 * Calculate bar fill percentage (0-100, capped).
 */
export function getNodeFillPercent(usageNum: number, allocNum: number): number {
  return Math.min((usageNum / allocNum) * 100, 100)
}

/**
 * Calculate request mark position percentage (0-100, capped).
 * Returns null if no requests.
 */
export function getNodeRequestMarkPercent(
  requestNum: number | null,
  allocNum: number
): number | null {
  if (requestNum === null || requestNum <= 0) return null
  return Math.min((requestNum / allocNum) * 100, 100)
}

/**
 * Pod count color class based on capacity ratio.
 * @returns Tailwind color class: 'text-foreground' | 'text-status-warning' | 'text-status-error'
 */
export function getPodCountColorClass(ratio: number | null): string {
  if (ratio === null) return 'text-foreground'
  if (ratio >= 0.95) return 'text-status-error'
  if (ratio >= 0.8) return 'text-status-warning'
  return 'text-foreground'
}

/**
 * Format pod count display text.
 * Examples: "42/110", "5" (if capacity=0), ""  (if no data)
 *
 * Returns empty string when podCount OR podsCapacity is null (no data).
 * Returns count-only when podsCapacity is 0 (capacity unknown).
 */
export function getPodCountDisplayText(
  podCount: number | null,
  podsCapacity: number | null
): string {
  if (podCount === null || podsCapacity === null) return ''
  if (podsCapacity === 0) return String(podCount)
  return `${podCount}/${podsCapacity}`
}

// =============================================================================
// Namespace Metric Bar Utilities
// =============================================================================

/**
 * Namespace metric bar color determination (3 states).
 * Thresholds: 80% and 95% of requests (same as MetricBarCell/pods).
 * No 'error-striped' because namespace has no allocatable overcommit semantics.
 *
 * @param usageNum  - parsed usage (millicores or bytes)
 * @param requestNum - parsed scheduled requests (millicores or bytes), must be > 0
 * @returns 'success' | 'warning' | 'error'
 */
export function getNsBarColor(
  usageNum: number,
  requestNum: number
): 'success' | 'warning' | 'error' | 'error-striped' {
  if (usageNum < requestNum * 0.8) return 'success'
  if (usageNum < requestNum * 0.95) return 'warning'
  if (usageNum <= requestNum) return 'error'
  return 'error-striped' // overcommit: usage > requests
}

/**
 * Map namespace bar color state to CSS variable string.
 * Consistent with getNodeBarCssColor (same CSS vars).
 * error-striped: indicates overcommit (usage > requests).
 */
export function getNsBarCssColor(colorState: 'success' | 'warning' | 'error' | 'error-striped'): string {
  switch (colorState) {
    case 'success': return 'var(--status-success)'
    case 'warning': return 'var(--status-warning)'
    case 'error':   return 'var(--status-error)'
    case 'error-striped': return 'var(--status-error)' // striped via CSS class
  }
}

// =============================================================================
// Namespace Quota Aggregation Helper
// =============================================================================

/**
 * Aggregate namespace quotas by quota key (e.g., 'requests.cpu' or 'requests.memory').
 * Sums hard/used across all ResourceQuota objects in the quotas array.
 *
 * @param quotas - array of ResourceQuota objects from metrics.quotas (or undefined)
 * @param quotaKey - nested key path, e.g., 'requests.cpu' or 'requests.memory'
 * @param parser - parser function (parseCpuValue or parseMemValue)
 * @returns object with usedTotal and hardTotal (both in base units: millicores or bytes)
 */
export interface QuotaAggregate {
  usedTotal: number
  hardTotal: number
}

export function aggregateNsQuota(
  quotas: any[] | undefined,
  quotaKey: string,
  parser: (value: string) => number | null,
): QuotaAggregate {
  let usedTotal = 0
  let hardTotal = 0

  if (!quotas?.length) {
    return { usedTotal, hardTotal }
  }

  for (const quota of quotas) {
    const hardVal = quota?.hard?.[quotaKey]
    const usedVal = quota?.used?.[quotaKey]

    if (hardVal) {
      const parsed = parser(String(hardVal))
      if (parsed !== null) hardTotal += parsed
    }

    if (usedVal) {
      const parsed = parser(String(usedVal))
      if (parsed !== null) usedTotal += parsed
    }
  }

  return { usedTotal, hardTotal }
}

// =============================================================================
// Generic Metric Bar Aliases (used by useMetricBar composable)
// =============================================================================

/**
 * Generic alias for getNsBarColor.
 * Identical logic — avoids Ns-prefix in the shared composable.
 */
export const getMetricBarColor = getNsBarColor

/**
 * Generic alias for getNsBarCssColor.
 */
export const getMetricBarCssColor = getNsBarCssColor
