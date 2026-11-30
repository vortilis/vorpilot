/**
 * useVirtualTable - Virtual scrolling composable for large tables
 *
 * Provides:
 * - Virtual scrolling with @tanstack/vue-virtual
 * - Sort state tracking (sortColumnKey/sortDirection) for state persistence
 * - State persistence (getTableState/restoreTableState)
 *
 * Note: Sorting logic is delegated to the parent component (ResourceTable).
 * This composable only stores sort state for persistence; items arrive pre-sorted.
 *
 * Selection/Focus refs are synced from parent props (VirtualTable.vue)
 * and used only by getTableState/restoreTableState for state persistence.
 * For selection management, use useTableSelection composable.
 *
 * @see useTableSelection - Standalone selection composable for ResourceTable
 */
import { ref, computed, watch, toValue, triggerRef, type Ref, type ComputedRef, type MaybeRefOrGetter } from 'vue'
import { useVirtualizer, type VirtualItem } from '@tanstack/vue-virtual'
import type { TableState } from '@/stores/tableStateStore'

// =============================================================================
// Types
// =============================================================================

interface UseVirtualTableOptions<T> {
  /** Reactive array of items to display */
  items: ComputedRef<T[]>
  /** Function to extract unique key from item */
  getRowKey: (item: T) => string
  /**
   * Function to extract the persistence identity (namespace-qualified key, not
   * display name) from item for state persistence (defaults to getRowKey).
   */
  getRowRef?: (item: T) => string
  /** Row height in pixels (default: 32). Can be a ref for reactive density changes. */
  rowHeight?: MaybeRefOrGetter<number>
  /** Number of rows to render outside visible area (default: 5) */
  overscan?: number
  /** Scroll padding at the end (bottom) in pixels. Prevents focused row
   *  from being hidden behind overlay elements (QuickInfoBar, etc.). */
  scrollPaddingEnd?: MaybeRefOrGetter<number>
}

interface UseVirtualTableReturn {
  // Refs
  /** Ref to attach to scroll container element */
  scrollRef: Ref<HTMLElement | null>

  // Virtual state
  /** Virtual rows to render (only visible + overscan) */
  virtualRows: ComputedRef<VirtualItem[]>
  /** Total height of all rows in pixels */
  totalSize: ComputedRef<number>

  // Sorting
  /** Current sort column key (null = no sort) */
  sortColumnKey: Ref<string | null>
  /** Sort direction */
  sortDirection: Ref<'asc' | 'desc'>

  // Internal refs for state sync (synced from parent props)
  /** Set of selected item IDs (synced from props for state persistence) */
  selectedIds: Ref<Set<string>>
  /** Currently focused row uid (synced from props for state persistence) */
  focusedUid: Ref<string | null>

  // State Persistence
  /** Get current table state for saving (uses namespace-qualified keys, not indices) */
  getTableState: () => TableState
  /** Restore table state from saved data (resolves namespace-qualified keys to indices) */
  restoreTableState: (state: TableState) => void

  // Helpers
  /** Get row style for absolute positioning */
  getRowStyle: (vRow: VirtualItem) => Record<string, string>
}

// =============================================================================
// Composable
// =============================================================================

export function useVirtualTable<T>(
  options: UseVirtualTableOptions<T>
): UseVirtualTableReturn {
  const {
    items,
    getRowKey,
    getRowRef = getRowKey, // Default to getRowKey if not provided
    rowHeight: rowHeightOption = 32,
    overscan = 5,
    scrollPaddingEnd: scrollPaddingEndOption = 0,
  } = options

  // Support reactive rowHeight (ref or getter)
  const rowHeight = computed(() => toValue(rowHeightOption))
  const scrollPaddingEnd = computed(() => toValue(scrollPaddingEndOption))

  // ==========================================================================
  // Refs
  // ==========================================================================

  const scrollRef = ref<HTMLElement | null>(null)

  // ==========================================================================
  // Sorting
  // ==========================================================================

  const sortColumnKey = ref<string | null>(null)
  const sortDirection = ref<'asc' | 'desc'>('asc')

  // ==========================================================================
  // Internal refs for state sync
  // ==========================================================================
  // These refs are synced from parent props (VirtualTable.vue watchers)
  // and used only by getTableState/restoreTableState for state persistence.

  const selectedIds = ref<Set<string>>(new Set())
  const focusedUid = ref<string | null>(null)

  // ==========================================================================
  // Virtual Scrolling
  // ==========================================================================

  const rowCount = computed(() => items.value.length)

  const virtualizer = useVirtualizer({
    get count() { return rowCount.value },
    getScrollElement: () => scrollRef.value,
    estimateSize: () => rowHeight.value,
    overscan,
    get scrollPaddingEnd() { return scrollPaddingEnd.value },
    getItemKey: (index) => getRowKey(items.value[index]),
  })

  const virtualRows = computed(() => virtualizer.value.getVirtualItems())
  const totalSize = computed(() => virtualizer.value.getTotalSize())

  // Re-measure all rows when rowHeight changes (density toggle)
  watch(rowHeight, () => {
    virtualizer.value.measure()
  })

  // ==========================================================================
  // Helpers
  // ==========================================================================

  // Cache for row styles to avoid object creation on each scroll
  const rowStyleCache = new Map<string, Record<string, string>>()

  /**
   * Get CSS style object for positioning a virtual row.
   * Uses cache to avoid creating new objects on each scroll.
   */
  function getRowStyle(vRow: VirtualItem): Record<string, string> {
    // Cache key: "size:start" - unique per row position
    const cacheKey = `${vRow.size}:${vRow.start}`
    let style = rowStyleCache.get(cacheKey)

    if (!style) {
      // Memory optimization: use top instead of transform to reduce compositor layers
      // transform creates separate GPU layers per row, top uses CPU positioning
      style = {
        position: 'absolute',
        top: `${vRow.start}px`,
        left: '0',
        width: '100%',
        height: `${vRow.size}px`,
      }
      rowStyleCache.set(cacheKey, style)

      // Limit cache size to prevent unbounded growth
      if (rowStyleCache.size > 200) {
        // Delete oldest entries (first 100)
        const keysToDelete = [...rowStyleCache.keys()].slice(0, 100)
        keysToDelete.forEach(k => rowStyleCache.delete(k))
      }
    }

    return style
  }

  // ==========================================================================
  // State Persistence
  // ==========================================================================

  /**
   * Get current table state for saving.
   * Uses namespace-qualified keys instead of indices for stability across data changes.
   *
   * NOTE: superseded by ResourceTable.getTableState — kept only for VirtualTable's
   * own expose/type parity; not invoked in the production save path.
   */
  function getTableState(): TableState {
    // Get focused item namespace-qualified key via uid
    let focusedKey: string | null = null
    if (focusedUid.value) {
      const item = items.value.find(item => getRowKey(item) === focusedUid.value)
      if (item) {
        focusedKey = getRowRef(item)
      }
    }

    // Get selected item namespace-qualified keys
    const selectedKeys: string[] = []
    for (const item of items.value) {
      if (selectedIds.value.has(getRowKey(item))) {
        selectedKeys.push(getRowRef(item))
      }
    }

    // Get scroll position
    const scrollTop = scrollRef.value?.scrollTop ?? 0

    return {
      focusedKey,
      selectedKeys,
      scrollTop,
      sortColumnKey: sortColumnKey.value,
      sortDirection: sortDirection.value,
    }
  }

  /**
   * Restore table state from saved data.
   * Resolves namespace-qualified keys to current indices (handles data changes gracefully).
   *
   * Note on scroll restore: this function is called from ResourceView.onActivated,
   * which is already inside a requestAnimationFrame. Setting scrollTop synchronously
   * here (within that frame) avoids the 2-frame delay that a nested rAF would cause.
   */
  function restoreTableState(state: TableState): void {
    const count = items.value.length
    if (count === 0) return

    // Build namespace-qualified ref -> row key map for O(1) lookup
    const refToRowKey = new Map<string, string>()
    for (let i = 0; i < count; i++) {
      const item = items.value[i]
      refToRowKey.set(getRowRef(item), getRowKey(item))
    }

    // Restore focused uid from namespace-qualified key
    if (state.focusedKey) {
      const key = refToRowKey.get(state.focusedKey)
      if (key) {
        focusedUid.value = key
      } else {
        // Focused item no longer exists - focus first row
        focusedUid.value = items.value.length > 0 ? getRowKey(items.value[0]) : null
      }
    } else {
      focusedUid.value = null
    }

    // Restore selection
    selectedIds.value.clear()
    for (const savedKey of state.selectedKeys) {
      const key = refToRowKey.get(savedKey)
      if (key) {
        selectedIds.value.add(key)
      }
    }
    if (state.selectedKeys.length > 0) {
      triggerRef(selectedIds)
    }

    // Restore sort state
    if (state.sortColumnKey !== null) {
      sortColumnKey.value = state.sortColumnKey
      sortDirection.value = state.sortDirection
    }

    // Restore scroll position synchronously within the caller's animation frame.
    // The caller (ResourceView.onActivated) wraps this entire call in rAF already,
    // so a nested rAF here would cause a 2-frame delay (~32ms) and a race condition
    // window where the virtualizer renders rows at position 0 before the restore.
    if (state.scrollTop > 0 && scrollRef.value) {
      scrollRef.value.scrollTop = state.scrollTop
    }
  }

  // ==========================================================================
  // Return
  // ==========================================================================

  return {
    // Refs
    scrollRef,

    // Virtual state
    virtualRows,
    totalSize,

    // Sorting
    sortColumnKey,
    sortDirection,

    // Internal refs for state sync
    selectedIds,
    focusedUid,

    // State Persistence
    getTableState,
    restoreTableState,

    // Helpers
    getRowStyle,
  }
}
