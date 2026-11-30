/**
 * fieldFilterStore.ts - Field selector filter store
 *
 * Manages field filter state for server-side resource filtering.
 * URL is the source of truth: filters are reflected in ?fieldSelector= query param.
 *
 * Mirrors labelFilterStore pattern (incl. grouping serializer). Key differences:
 * - FieldFilter has no exists/notExists (K8s field selectors don't support them)
 * - URL param is 'fieldSelector' (separate from 'labelSelector')
 *
 * URL sync:
 * - URL -> Store: router.afterEach in router/index.ts calls setFromSelector()
 * - Store -> URL: syncToUrl() is called by every mutation action
 *
 * Serializer output order: per-bucket — equals keys first
 * (alpha-sorted), then notEquals keys (alpha-sorted). Semantically equivalent
 * to Scout; mirrors the grouping in labelFilterStore.ts.
 *
 * Managed-key surface: consumers (e.g. the
 * <DeploymentRsTracker>) register exclusive ownership of a key via
 * setManagedKeys(), then surgically replace the key's value slice via
 * setKeyValues(key, values, type). Convention-based — not runtime-enforced.
 *
 * Content-idempotency: every mutator funnels through a private
 * _replaceFilters() that early-returns on content-equal updates via the shared
 * lib/filterContentEqual.ts comparator — the one deliberate exception to the
 * self-contained-mirror convention. The reactive ref + router + _updatingFromUrl
 * wiring stays local; only the comparison is shared with labelFilterStore.
 *
 * @see stores/labelFilterStore.ts - mirrors this pattern
 * @see lib/fieldSelectorParser.ts - parser used by setFromSelector
 * @see lib/filterContentEqual.ts - shared content-equality guard
 */
import { defineStore } from 'pinia'
import { ref, computed, type ComputedRef } from 'vue'
import { refDebounced } from '@vueuse/core'
import { parseFieldSelector } from '@/lib/fieldSelectorParser'
import { filterContentEqual } from '@/lib/filterContentEqual'
import { buildSyncQuery } from '@/lib/buildSyncQuery'
import type { Router } from 'vue-router'

export type FieldFilterType = 'equals' | 'notEquals'

/**
 * Public type for setKeyValues. Uses the same camelCase convention as
 * FieldFilterType; 'in' / 'notin' are aliases that hint at multi-value intent
 * but resolve to the same internal storage type (equals / notEquals).
 */
export type FieldFilterSetType = 'equals' | 'notEquals' | 'in' | 'notin'

export interface FieldFilter {
  id: string            // unique ID for removal (crypto.randomUUID())
  key: string           // field path, e.g., "status.phase", "spec.nodeName"
  value: string         // always required (no exists/notExists in K8s field selectors)
  type: FieldFilterType
}

export const useFieldFilterStore = defineStore('fieldFilter', () => {
  const filters = ref<FieldFilter[]>([])

  // Cycle prevention: set to true while applying URL -> store update.
  let _updatingFromUrl = false

  let _router: Router | null = null

  // Computed
  const hasFilters = computed(() => filters.value.length > 0)
  const filterCount = computed(() => filters.value.length)

  /**
   * Serializes filters to K8s field selector string.
   *
   * Grouping logic (mirrors labelFilterStore.ts, minus exists/notExists):
   * - Multiple equals with same key -> `key in (v1,v2)` (values alpha-sorted)
   * - Multiple notEquals with same key -> `key notin (v1,v2)` (values alpha-sorted)
   * - Single equals -> `key=value` (back-compat)
   * - Single notEquals -> `key!=value` (back-compat)
   *
   * Output order is per-bucket: all equals keys first (alpha-sorted), then
   * all notEquals keys (alpha-sorted). This differs from the pre-grouping
   * global string sort.
   *
   * K8s field selectors support only = and != operators (no exists/notExists).
   */
  const fieldSelector = computed(() => {
    if (filters.value.length === 0) return ''

    const equalsMap = new Map<string, string[]>()
    const notEqualsMap = new Map<string, string[]>()

    for (const f of filters.value) {
      const m = f.type === 'equals' ? equalsMap : notEqualsMap
      const vals = m.get(f.key) ?? []
      vals.push(f.value)
      m.set(f.key, vals)
    }

    const parts: string[] = []

    // Equals bucket first, alpha-sorted by key.
    for (const key of [...equalsMap.keys()].sort()) {
      const values = equalsMap.get(key)!
      if (values.length === 1) {
        parts.push(`${key}=${values[0]}`)
      } else {
        parts.push(`${key} in (${[...values].sort().join(',')})`)
      }
    }

    // NotEquals bucket after, alpha-sorted by key.
    for (const key of [...notEqualsMap.keys()].sort()) {
      const values = notEqualsMap.get(key)!
      if (values.length === 1) {
        parts.push(`${key}!=${values[0]}`)
      } else {
        parts.push(`${key} notin (${[...values].sort().join(',')})`)
      }
    }

    return parts.join(',')
  })

  const debouncedFieldSelector = refDebounced(fieldSelector, 300)

  function initRouter(router: Router): void {
    _router = router
  }

  function syncToUrl(): void {
    if (_updatingFromUrl || !_router) return

    const currentRoute = _router.currentRoute.value
    const currentInUrl = (currentRoute.query.fieldSelector as string) || ''
    const target = fieldSelector.value

    if (currentInUrl === target) return

    void _router.replace({
      query: buildSyncQuery(_router, {
        fieldSelector: target || undefined,
      }),
    })
  }

  /**
   * Single funnel for every filters reassignment. Early-returns when `next`
   * is content-equal to the current filters (unordered, key|value|type) so a
   * no-op mutation does NOT churn filters.value identity, recompute the
   * fieldSelector, or call syncToUrl — keeping FilterBar chip :key=filter.id
   * stable. `sync:false` is used by setFromSelector to honour the
   * URL→store direction (the _updatingFromUrl window).
   */
  function _replaceFilters(next: FieldFilter[], { sync }: { sync: boolean }): void {
    if (filterContentEqual(filters.value, next)) return
    filters.value = next
    if (sync) syncToUrl()
  }

  function setFromSelector(selector: string): void {
    _updatingFromUrl = true
    try {
      _replaceFilters(parseFieldSelector(selector), { sync: false })
    } finally {
      _updatingFromUrl = false
    }
  }

  function addFilter(filter: Omit<FieldFilter, 'id'>): void {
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

  function toggleFilter(filter: Omit<FieldFilter, 'id'>): void {
    const existing = filters.value.find(f =>
      f.key === filter.key &&
      f.value === filter.value &&
      f.type === filter.type
    )
    if (existing) {
      removeFilter(existing.id)
    } else {
      addFilter(filter)
    }
  }

  function clearAll(): void {
    _replaceFilters([], { sync: true })
  }

  function hasFilter(key: string, value: string, type: FieldFilterType): boolean {
    return filters.value.some(f =>
      f.key === key &&
      f.value === value &&
      f.type === type
    )
  }

  // ---- Managed-key surface --------------------------

  /**
   * Internal state backing the managedKeys computed. Registering components
   * call setManagedKeys() to declare exclusive ownership of a key — convention
   * only (no runtime enforcement). The <DeploymentRsTracker> honours it
   * and the FilterBar hides managed keys from the user-facing chip list.
   */
  const _managedKeys = ref<Set<string>>(new Set())

  /** Read-only view of the set of keys currently claimed by a tracker. */
  const managedKeys: ComputedRef<Set<string>> = computed(() => _managedKeys.value)

  /**
   * Atomically replace the managed-keys registration. Defensively clones the
   * input Set so callers cannot mutate the stored Set after the call.
   * Idempotent; `setManagedKeys(new Set())` clears.
   */
  function setManagedKeys(keys: Set<string>): void {
    _managedKeys.value = new Set(keys)
  }

  /**
   * Surgical replacement — takes full ownership of the (key, internalType)
   * slice. Replaces all filters matching (key, internalType); preserves other
   * keys AND the same key with a different internal type. Calls syncToUrl()
   * exactly once per invocation.
   *
   * Type aliases: 'equals' / 'in' → internal 'equals'; 'notEquals' / 'notin'
   * → internal 'notEquals'. The 'in' / 'notin' markers are intent hints only;
   * the grouping serializer decides single- vs multi-value output shape.
   *
   * Deduplicates input values. Empty values array is an idempotent clear for
   * the (key, internalType) pair.
   */
  function setKeyValues(
    key: string,
    values: string[],
    type: FieldFilterSetType,
  ): void {
    const internalType: FieldFilterType =
      type === 'equals' || type === 'in' ? 'equals' : 'notEquals'
    const unique = [...new Set(values)]

    const kept = filters.value.filter(f => !(f.key === key && f.type === internalType))
    const added: FieldFilter[] = unique.map(value => ({
      id: crypto.randomUUID(),
      key,
      value,
      type: internalType,
    }))
    // Idempotency is enforced by _replaceFilters (filterContentEqual):
    // a rebuild that is content-equal to current filters early-returns here,
    // preserving identity exactly as the old inline Set-guard did.
    _replaceFilters([...kept, ...added], { sync: true })
  }

  return {
    filters,
    hasFilters,
    filterCount,
    fieldSelector,
    debouncedFieldSelector,
    managedKeys,
    addFilter,
    removeFilter,
    toggleFilter,
    clearAll,
    hasFilter,
    setFromSelector,
    setManagedKeys,
    setKeyValues,
    syncToUrl,
    initRouter,
  }
})
