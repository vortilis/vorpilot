/**
 * parseViewFilters.ts - Utility for extracting filter metadata from a view path
 *
 * Pure functions used by RecentViewItem (Feature 1) and PinnedViewsBar (Feature 2).
 * Parses the full path string stored in RecentView.path / PinnedView.path.
 *
 * Dependencies:
 *   - lib/labelSelectorParser.ts (parseLabelSelector)
 *   - lib/fieldSelectorParser.ts (parseFieldSelector)
 *   - composables/useDrilldown.ts (parseDrilldownFrom)
 *
 * No Vue reactivity — pure functions safe to call at render time.
 */
import { parseLabelSelector } from '@/lib/labelSelectorParser'
import { parseFieldSelector } from '@/lib/fieldSelectorParser'
import { parseDrilldownFrom } from '@/composables/useDrilldown'
import type { LabelFilter } from '@/stores/labelFilterStore'
import type { FieldFilter } from '@/stores/fieldFilterStore'

export interface FilterSummary {
  labelCount: number        // total label filter conditions
  fieldCount: number        // total field filter conditions
  hasDrilldown: boolean
  drilldownLabel: string | null  // e.g. "Deployments/web" for tooltip
  hasTextFilter: boolean
  textFilter: string | null
  labelFilters: LabelFilter[]   // for tooltip detail
  fieldFilters: FieldFilter[]   // for tooltip detail
}

/**
 * Parse view path string and return a structured summary of active filters.
 * Handles URL-encoded query params (URLSearchParams decodes them).
 *
 * Hash-based routing stores the full route as the path argument, e.g.:
 *   /c/prod/pods?ns=default&labelSelector=app%3Dnginx
 *
 * Splitting on '?' gives us the query string.
 */
export function parseViewFilters(path: string): FilterSummary {
  const queryString = path.includes('?') ? path.split('?')[1] : ''
  const params = new URLSearchParams(queryString)

  // Label filters
  const labelSelector = params.get('labelSelector') ?? ''
  const labelFilters = parseLabelSelector(labelSelector)

  // Field filters
  const fieldSelector = params.get('fieldSelector') ?? ''
  const fieldFilters = parseFieldSelector(fieldSelector)

  // Drilldown
  const drilldownRaw = params.get('drilldownFrom')
  const drilldownInfo = parseDrilldownFrom(drilldownRaw)
  const drilldownLabel = drilldownInfo
    ? `${drilldownInfo.sourceType.charAt(0).toUpperCase()}${drilldownInfo.sourceType.slice(1)}/${drilldownInfo.sourceName}`
    : null

  // Text filter
  const textFilter = params.get('filter') || null

  return {
    labelCount: labelFilters.length,
    fieldCount: fieldFilters.length,
    hasDrilldown: drilldownInfo !== null,
    drilldownLabel,
    hasTextFilter: textFilter !== null,
    textFilter,
    labelFilters,
    fieldFilters,
  }
}

/**
 * Build an "effective" path by injecting the current text filter into the URL.
 * Text filter is NOT in route.fullPath during normal view usage (only set on
 * navigation away). This helper merges it explicitly.
 *
 * If filterText is empty the 'filter' param is removed.
 * If filterText is non-empty it is set (or replaced).
 *
 * Preserves all other query params unchanged.
 */
export function buildEffectivePath(routeFullPath: string, filterText: string): string {
  const [basePath, queryString] = routeFullPath.split('?')
  const params = new URLSearchParams(queryString ?? '')

  if (filterText) {
    params.set('filter', filterText)
  } else {
    params.delete('filter')
  }

  const newQuery = params.toString()
  return newQuery ? `${basePath}?${newQuery}` : basePath
}

/**
 * Strip the drilldownFrom query param from a path.
 * Used when creating a pin from a drilldown view — pin saves the filter
 * result (labelSelector/fieldSelector) but not the navigation context.
 */
export function stripDrilldownParam(path: string): string {
  const [basePath, queryString] = path.split('?')
  const params = new URLSearchParams(queryString ?? '')
  params.delete('drilldownFrom')
  const newQuery = params.toString()
  return newQuery ? `${basePath}?${newQuery}` : basePath
}
