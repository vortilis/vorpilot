/**
 * buildSyncQuery - Build URL query object with current filterStore.text
 *
 * Used by labelFilterStore and fieldFilterStore syncToUrl() to ensure
 * text filter is always stamped into the URL when other query params change.
 * Without this, router.replace() spreads stale currentRoute.query
 * which may have outdated ?filter= value.
 *
 * Note: stampFilterInUrl() in ResourceView.vue uses history.replaceState()
 * for route guard scenarios (onBeforeRouteUpdate/Leave). Both mechanisms
 * coexist: stampFilterInUrl handles navigation, buildSyncQuery handles
 * in-place filter store mutations. No conflict — stampFilterInUrl is a
 * no-op when URL already matches filterStore.text.
 */
import type { Router } from 'vue-router'
import { useFilterStore } from '@/stores/filterStore'

/**
 * Build a complete query object for router.replace(), ensuring filterStore.text
 * is included as ?filter= param. Spread order:
 * 1. currentRoute.query — preserves ns, drilldownFrom, etc.
 * 2. filter — overwrites stale URL value with current filterStore.text
 * 3. overrides — caller's specific param (labelSelector / fieldSelector)
 */
export function buildSyncQuery(
  router: Router,
  overrides: Record<string, string | undefined>,
): Record<string, string | undefined> {
  const currentRoute = router.currentRoute.value
  const filterStore = useFilterStore()

  return {
    ...(currentRoute.query as Record<string, string | undefined>),
    filter: filterStore.text || undefined,
    ...overrides,
  }
}
