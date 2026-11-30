/**
 * useColumnVisibility - Column visibility toggle for virtual tables
 *
 * Stores user-hidden columns in localStorage.
 * Supports pinned columns that cannot be hidden (always visible, excluded from menu).
 *
 * Reactivity: ref<Set> does NOT track .add()/.delete() mutations.
 * Each mutation creates a new Set via hiddenKeys.value = new Set(...)
 * so .value assignment triggers reactivity.
 *
 * Usage:
 * ```typescript
 * const { visibleColumns, menuItems, toggleColumn, resetVisibility } = useColumnVisibility(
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

export interface ColumnVisibilityItem {
  key: string
  header: string
  visible: boolean
}

export interface UseColumnVisibilityReturn {
  visibleColumns: ComputedRef<ServerColumn[]>
  menuItems: ComputedRef<ColumnVisibilityItem[]>
  toggleColumn: (key: string) => void
  resetVisibility: () => void
}

// =============================================================================
// Composable
// =============================================================================

export function useColumnVisibility(
  columns: ComputedRef<ServerColumn[]>,
  storageKey: ComputedRef<string> | Ref<string>,
  pinnedKeys: string[] = []
): UseColumnVisibilityReturn {
  const pinnedSet = new Set(pinnedKeys)
  const hiddenKeys = ref<Set<string>>(new Set())

  // ==========================================================================
  // Computed
  // ==========================================================================

  const visibleColumns = computed<ServerColumn[]>(() => {
    return columns.value.filter(col => !hiddenKeys.value.has(col.key))
  })

  const menuItems = computed<ColumnVisibilityItem[]>(() => {
    return columns.value
      .filter(col => !pinnedSet.has(col.key))
      .map(col => ({
        key: col.key,
        header: col.header,
        visible: !hiddenKeys.value.has(col.key),
      }))
  })

  // ==========================================================================
  // Methods
  // ==========================================================================

  function toggleColumn(key: string): void {
    if (pinnedSet.has(key)) return
    const next = new Set(hiddenKeys.value)
    if (next.has(key)) {
      next.delete(key)
    } else {
      next.add(key)
    }
    hiddenKeys.value = next
    saveToStorage()
  }

  function resetVisibility(): void {
    hiddenKeys.value = new Set()
    saveToStorage()
  }

  // ==========================================================================
  // Storage
  // ==========================================================================

  function loadFromStorage(): void {
    const key = storageKey.value
    if (!key) return
    try {
      const stored = localStorage.getItem(`vorp:columnHidden:${key}`)
      if (stored) {
        const arr = JSON.parse(stored)
        hiddenKeys.value = new Set(arr)
      } else {
        hiddenKeys.value = new Set()
      }
    } catch (e) {
      console.warn('[useColumnVisibility] Failed to load from storage:', e)
    }
  }

  function saveToStorage(): void {
    const key = storageKey.value
    if (!key) return
    try {
      const storageFullKey = `vorp:columnHidden:${key}`
      if (hiddenKeys.value.size > 0) {
        localStorage.setItem(storageFullKey, JSON.stringify([...hiddenKeys.value]))
      } else {
        localStorage.removeItem(storageFullKey)
      }
    } catch (e) {
      console.warn('[useColumnVisibility] Failed to save to storage:', e)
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
      hiddenKeys.value = new Set()
      loadFromStorage()
    }
  )

  // ==========================================================================
  // Return
  // ==========================================================================

  return {
    visibleColumns,
    menuItems,
    toggleColumn,
    resetVisibility,
  }
}
