/**
 * Label Filter Store
 *
 * Manages label filter state for server-side resource filtering.
 * URL is the source of truth: filters are reflected in ?labelSelector= query param.
 *
 * URL sync:
 * - URL → Store: router.afterEach in router/index.ts calls setFromSelector()
 * - Store → URL: syncToUrl() is called by every mutation action
 *
 * Cycle prevention: _updatingFromUrl flag blocks syncToUrl() during URL→store update.
 * Value comparison in syncToUrl() prevents writes when URL already matches.
 *
 * Content-idempotency: every mutator funnels through a private
 * _replaceFilters() that early-returns on content-equal updates via the shared
 * lib/filterContentEqual.ts comparator (mirrors fieldFilterStore). Reactive
 * wiring stays local; only the comparison is shared.
 *
 * @see lib/labelSelectorParser.ts - parser used by setFromSelector
 * @see lib/filterContentEqual.ts - shared content-equality guard
 */
import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { refDebounced } from '@vueuse/core'
import { parseLabelSelector } from '@/lib/labelSelectorParser'
import { filterContentEqual } from '@/lib/filterContentEqual'
import { buildSyncQuery } from '@/lib/buildSyncQuery'
import type { Router } from 'vue-router'

export type FilterType = 'equals' | 'notEquals' | 'exists' | 'notExists'

export interface LabelFilter {
  id: string           // unique ID for removal
  key: string          // e.g., "app"
  value?: string       // e.g., "nginx" (optional for exists/notExists)
  type: FilterType
}

export const useLabelFilterStore = defineStore('labelFilter', () => {
  const filters = ref<LabelFilter[]>([])

  // Cycle prevention: set to true while applying URL → store update.
  // Blocks syncToUrl() from writing back to URL during that window.
  let _updatingFromUrl = false

  // Computed
  const hasFilters = computed(() => filters.value.length > 0)
  const filterCount = computed(() => filters.value.length)

  /**
   * Serializes filters to Kubernetes label selector string
   *
   * Grouping logic:
   * - Multiple equals with same key -> key in (v1,v2)
   * - Multiple notEquals with same key -> key notin (v1,v2)
   * - equals and notEquals are NOT combined
   * - exists -> key
   * - notExists -> !key
   *
   * Examples:
   * - app=nginx, app=redis -> "app in (nginx,redis)"
   * - env!=dev, env!=staging -> "env notin (dev,staging)"
   * - app=nginx, env!=dev -> "app=nginx,env!=dev"
   * - tier (exists) -> "tier"
   * - !deprecated -> "!deprecated"
   */
  const labelSelector = computed(() => {
    if (filters.value.length === 0) return ''

    // Group by key and type
    const equalsMap = new Map<string, string[]>()
    const notEqualsMap = new Map<string, string[]>()
    const existsKeys: string[] = []
    const notExistsKeys: string[] = []

    for (const f of filters.value) {
      switch (f.type) {
        case 'equals':
          // Note: f.value !== undefined allows empty string values (key=)
          // This is valid in K8s: labels can have empty values
          if (f.value !== undefined) {
            const vals = equalsMap.get(f.key) ?? []
            vals.push(f.value)
            equalsMap.set(f.key, vals)
          }
          break
        case 'notEquals':
          if (f.value !== undefined) {
            const vals = notEqualsMap.get(f.key) ?? []
            vals.push(f.value)
            notEqualsMap.set(f.key, vals)
          }
          break
        case 'exists':
          existsKeys.push(f.key)
          break
        case 'notExists':
          notExistsKeys.push(f.key)
          break
      }
    }

    const parts: string[] = []

    // Sort keys for deterministic output (easier testing, consistent API calls)
    const sortedEqualsKeys = [...equalsMap.keys()].sort()
    const sortedNotEqualsKeys = [...notEqualsMap.keys()].sort()
    const sortedExistsKeys = [...existsKeys].sort()
    const sortedNotExistsKeys = [...notExistsKeys].sort()

    // Equals: key=value or key in (v1,v2)
    for (const key of sortedEqualsKeys) {
      const values = equalsMap.get(key)!
      if (values.length === 1) {
        parts.push(`${key}=${values[0]}`)
      } else {
        // Sort values too for consistency
        parts.push(`${key} in (${[...values].sort().join(',')})`)
      }
    }

    // NotEquals: key!=value or key notin (v1,v2)
    for (const key of sortedNotEqualsKeys) {
      const values = notEqualsMap.get(key)!
      if (values.length === 1) {
        parts.push(`${key}!=${values[0]}`)
      } else {
        parts.push(`${key} notin (${[...values].sort().join(',')})`)
      }
    }

    // Exists: key (sorted)
    for (const key of sortedExistsKeys) {
      parts.push(key)
    }

    // NotExists: !key (sorted)
    for (const key of sortedNotExistsKeys) {
      parts.push(`!${key}`)
    }

    return parts.join(',')
  })

  // Debounced version for subscription (300ms)
  const debouncedLabelSelector = refDebounced(labelSelector, 300)

  // --- URL sync helpers ---

  // Router reference — injected from main.ts after Pinia + router are both installed.
  // NOT imported directly: stores must not import from router to stay testable.
  // syncToUrl() reads _router.currentRoute.value directly — never stores a separate
  // _route reference, which would be a stale snapshot of router.currentRoute (a Ref).
  let _router: Router | null = null

  /**
   * Inject router reference. Called once from main.ts after app.use(createPinia())
   * and app.use(router) are both complete.
   * Enables syncToUrl() without creating a circular import (router/index.ts
   * imports stores; store does not import router).
   */
  function initRouter(router: Router): void {
    _router = router
  }

  /**
   * Write current labelSelector value to the URL query param.
   * Uses router.replace (not push) to avoid polluting browser history.
   * Preserves all other query params (ns, etc.) via spread of currentRoute.query.
   * No-op when:
   *   - _updatingFromUrl flag is set (cycle prevention)
   *   - Router not yet injected
   *   - URL already has the correct value (value comparison)
   */
  function syncToUrl(): void {
    if (_updatingFromUrl || !_router) return

    // Read current route live from the router — never store _route separately,
    // as router.currentRoute is a Ref and a plain variable snapshot goes stale.
    const currentRoute = _router.currentRoute.value
    const currentInUrl = (currentRoute.query.labelSelector as string) || ''
    const target = labelSelector.value

    // Value comparison — don't write if URL already matches
    if (currentInUrl === target) return

    void _router.replace({
      query: buildSyncQuery(_router, {
        labelSelector: target || undefined,
      }),
    })
  }

  /**
   * Replace filters[] from a parsed URL labelSelector string.
   * Called by router.afterEach (URL → store direction).
   * Sets _updatingFromUrl to prevent syncToUrl() from writing back during parse.
   */
  /**
   * Mirror of fieldFilterStore._replaceFilters. Single funnel for
   * every filters reassignment: early-returns when `next` is content-equal to
   * the current filters (unordered, key|value|type, strict-=== value so an
   * exists filter ≠ an equals-empty filter), so a no-op mutation does not churn
   * identity or call syncToUrl. The comparison is shared via filterContentEqual;
   * the reactive ref + router + _updatingFromUrl wiring stays local here.
   */
  function _replaceFilters(next: LabelFilter[], { sync }: { sync: boolean }): void {
    if (filterContentEqual(filters.value, next)) return
    filters.value = next
    if (sync) syncToUrl()
  }

  function setFromSelector(selector: string): void {
    _updatingFromUrl = true
    try {
      _replaceFilters(parseLabelSelector(selector), { sync: false })
    } finally {
      _updatingFromUrl = false
    }
  }

  // --- Mutation actions (patched to call syncToUrl) ---

  function addFilter(filter: Omit<LabelFilter, 'id'>): void {
    // Check for duplicate
    const exists = filters.value.some(f =>
      f.key === filter.key &&
      f.value === filter.value &&
      f.type === filter.type
    )
    if (exists) return

    _replaceFilters(
      [...filters.value, { ...filter, id: crypto.randomUUID() }],
      { sync: true },
    )
  }

  function removeFilter(id: string): void {
    _replaceFilters(filters.value.filter(f => f.id !== id), { sync: true })
  }

  function toggleFilter(filter: Omit<LabelFilter, 'id'>): void {
    const existing = filters.value.find(f =>
      f.key === filter.key &&
      f.value === filter.value &&
      f.type === filter.type
    )
    if (existing) {
      removeFilter(existing.id)  // syncToUrl called inside removeFilter
    } else {
      addFilter(filter)          // syncToUrl called inside addFilter
    }
  }

  function clearAll(): void {
    _replaceFilters([], { sync: true })
  }

  function hasFilter(key: string, value: string | undefined, type: FilterType): boolean {
    return filters.value.some(f =>
      f.key === key &&
      f.value === value &&
      f.type === type
    )
  }

  return {
    filters,
    hasFilters,
    filterCount,
    labelSelector,
    debouncedLabelSelector,
    addFilter,
    removeFilter,
    toggleFilter,
    clearAll,
    hasFilter,
    setFromSelector,
    syncToUrl,
    initRouter,
  }
})
