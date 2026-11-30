/**
 * Table State Store
 *
 * Persists table state (focus, selection, scroll) per route.
 * Used to restore state when returning from detail page.
 *
 * Key format: "clusterId/resourceType/namespace" or "clusterId/resourceType/all"
 * State is NOT persisted to storage - only kept in memory for session duration.
 */

import { defineStore } from 'pinia'
import { ref } from 'vue'

/**
 * Separator for namespace-qualified row keys. NUL is impossible in RFC1123
 * DNS labels (K8s names/namespaces), so it never collides with real content.
 */
const ROW_REF_SEP = '\0'

/**
 * Namespace-qualified row identity used for focus/selection persistence.
 * Stable across data reloads (unlike uid, which changes on resource recreation)
 * and unique across namespaces (unlike bare name). Without the namespace prefix,
 * two resources sharing a name across namespaces (all-namespaces view) collide on
 * restore and focus lands on the first-by-sort row.
 */
export function serializeRowRef(namespace: string | undefined | null, name: string): string {
  return `${namespace ?? ''}${ROW_REF_SEP}${name}`
}

/**
 * Sentinel key that never matches a real RowRef (a real key always carries a
 * non-empty name). Passed as focusedKey to force "focus first row" on restore
 * when the previous focus is invalid (e.g. filter changed). See ResourceView.smartRestore.
 */
export const FOCUS_RESET_SENTINEL = ROW_REF_SEP

/** Saved table state - uses namespace-qualified keys for stability across data reloads */
export interface TableState {
  /** serializeRowRef() of focused resource (not index - survives data changes) */
  focusedKey: string | null
  /** serializeRowRef() of each selected resource */
  selectedKeys: string[]
  /** Scroll position in pixels */
  scrollTop: number
  /** Sort column key (null = no sort) */
  sortColumnKey: string | null
  /** Sort direction */
  sortDirection: 'asc' | 'desc'
  /** Filter text at time of save — for smart restore comparison (optional) */
  filterText?: string
  /** Current pagination page (0-based, optional for backward compat) */
  page?: number
  /** Page size at time of save (optional for backward compat) */
  pageSize?: number
}

/**
 * Build route key for table state storage.
 * Format: "clusterId/resourceType/namespace" or "clusterId/resourceType/all"
 */
export function buildTableStateKey(
  clusterId: string,
  resourceType: string,
  namespace: string | null
): string {
  return `${clusterId}/${resourceType}/${namespace ?? 'all'}`
}

export const useTableStateStore = defineStore('tableState', () => {
  // State: Map of route key -> table state
  const states = ref<Map<string, TableState>>(new Map())

  /**
   * Save table state for a route.
   * Overwrites any existing state for this key.
   */
  function save(key: string, state: TableState): void {
    states.value.set(key, state)
  }

  /**
   * Get saved state for a route.
   * Returns null if no state saved.
   */
  function get(key: string): TableState | null {
    return states.value.get(key) ?? null
  }

  /**
   * Clear saved state for a route.
   * Call after restoring state to prevent stale data.
   */
  function clear(key: string): void {
    states.value.delete(key)
  }

  /**
   * Check if state exists for a route.
   */
  function has(key: string): boolean {
    return states.value.has(key)
  }

  /**
   * Drop every saved state of a cluster that left the catalog. The
   * cluster part is the key minus its last two segments (resource type and
   * namespace never contain '/'), compared exactly: a context name may contain
   * '/' (an EKS ARN), so a prefix match could hit another cluster.
   */
  function clearCluster(clusterId: string): void {
    for (const key of [...states.value.keys()]) {
      if (key.split('/').slice(0, -2).join('/') === clusterId) states.value.delete(key)
    }
  }

  return {
    // Actions
    save,
    get,
    clear,
    has,
    clearCluster,
  }
})
