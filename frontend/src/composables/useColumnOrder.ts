/**
 * useColumnOrder - Column order management for virtual tables
 *
 * Stores user-defined column order in localStorage.
 * Supports pinned columns that always stay at the beginning.
 *
 * Usage:
 * ```typescript
 * const { reorderedColumns, updateOrder, resetOrder } = useColumnOrder(
 *   filteredColumns,
 *   computed(() => resourceType),
 *   ['name'] // pinned keys
 * )
 * ```
 */
import { ref, computed, watch, onMounted, type Ref, type ComputedRef } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'

// =============================================================================
// Types
// =============================================================================

export interface UseColumnOrderOptions {
  /** Columns to reorder (after filtering) */
  columns: ComputedRef<ServerColumn[]>
  /** Storage key (e.g., resourceType). Global per resource type. */
  storageKey: ComputedRef<string> | Ref<string>
  /** Column keys that stay pinned at the beginning (not reorderable) */
  pinnedKeys?: string[]
}

export interface UseColumnOrderReturn {
  /** Columns with user order applied */
  reorderedColumns: ComputedRef<ServerColumn[]>
  /** Update column order (pass reorderable keys in desired order) */
  updateOrder: (keys: string[]) => void
  /** Reset to default column order */
  resetOrder: () => void
}

// =============================================================================
// Composable
// =============================================================================

export function useColumnOrder(
  columns: ComputedRef<ServerColumn[]>,
  storageKey: ComputedRef<string> | Ref<string>,
  pinnedKeys: string[] = []
): UseColumnOrderReturn {
  // User-set order (persisted). null = default order.
  const userOrder = ref<string[] | null>(null)

  // ==========================================================================
  // Computed
  // ==========================================================================

  const reorderedColumns = computed<ServerColumn[]>(() => {
    const cols = columns.value
    const pinnedSet = new Set(pinnedKeys)

    // Split into pinned and reorderable (preserve original order for pinned)
    const pinned = cols.filter(c => pinnedSet.has(c.key))
    const reorderable = cols.filter(c => !pinnedSet.has(c.key))

    // No user order → return original
    if (userOrder.value === null) {
      return [...pinned, ...reorderable]
    }

    // Apply user order to reorderable columns
    const reorderableMap = new Map(reorderable.map(c => [c.key, c]))
    const ordered: ServerColumn[] = []

    // Add columns in user-specified order (skip missing)
    for (const key of userOrder.value) {
      const col = reorderableMap.get(key)
      if (col) {
        ordered.push(col)
        reorderableMap.delete(key)
      }
    }

    // Insert new columns (not in userOrder) at the beginning, right after pinned.
    // This ensures newly added columns (e.g., label columns) appear near the top
    // rather than being appended at the end where they may not be visible.
    const newCols = [...reorderableMap.values()]
    return [...pinned, ...newCols, ...ordered]
  })

  // ==========================================================================
  // Methods
  // ==========================================================================

  function updateOrder(keys: string[]): void {
    userOrder.value = keys
    saveToStorage()
  }

  function resetOrder(): void {
    userOrder.value = null
    saveToStorage()
  }

  // ==========================================================================
  // Storage
  // ==========================================================================

  function loadFromStorage(): void {
    const key = storageKey.value
    if (!key) return
    try {
      const stored = localStorage.getItem(`vorp:columnOrder:${key}`)
      if (stored) {
        userOrder.value = JSON.parse(stored)
      } else {
        userOrder.value = null
      }
    } catch (e) {
      console.warn('[useColumnOrder] Failed to load from storage:', e)
    }
  }

  function saveToStorage(): void {
    const key = storageKey.value
    if (!key) return
    try {
      const storageFullKey = `vorp:columnOrder:${key}`
      if (userOrder.value !== null) {
        localStorage.setItem(storageFullKey, JSON.stringify(userOrder.value))
      } else {
        localStorage.removeItem(storageFullKey)
      }
    } catch (e) {
      console.warn('[useColumnOrder] Failed to save to storage:', e)
    }
  }

  // ==========================================================================
  // Lifecycle
  // ==========================================================================

  onMounted(() => {
    loadFromStorage()
  })

  // Reload when storage key changes (different resource type)
  watch(
    () => storageKey.value,
    () => {
      userOrder.value = null
      loadFromStorage()
    }
  )

  // ==========================================================================
  // Return
  // ==========================================================================

  return {
    reorderedColumns,
    updateOrder,
    resetOrder,
  }
}
