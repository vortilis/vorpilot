/**
 * useTableSelection - Table selection and focus management
 *
 * Extracted from useVirtualTable for reuse in ResourceTable component.
 *
 * Provides:
 * - Selection state (single, Ctrl+Click toggle, Shift+Click range)
 * - Focus state (keyboard navigation support)
 * - Combined clearAll() for Escape handler
 *
 * Selection behavior:
 * - Simple click: updates focus only, NO selection change
 * - Ctrl/Cmd+Click: toggle single item
 * - Shift+Click: range select from lastSelectedId
 *
 * Focus behavior:
 * - Keyboard navigation sets isKeyboardNav = true
 * - Mouse movement exits keyboard nav mode
 * - Focus index auto-clamps to valid range
 *
 * Usage:
 * ```typescript
 * const selection = useTableSelection({
 *   items: filteredItems,
 *   getRowKey: (item) => item.uid,
 *   onOpenDetail: (id) => emit('open-detail', id),
 *   onScrollToIndex: (index, align) => tableRef.value?.scrollToIndex(index, align),
 * })
 * ```
 */
import { ref, computed, watch, triggerRef, type Ref, type ComputedRef } from 'vue'

// =============================================================================
// Types
// =============================================================================

export interface UseTableSelectionOptions<T> {
  /** Sorted/filtered items (reactive). Page slice when paginated. */
  items: Ref<T[]> | ComputedRef<T[]>

  /**
   * Optional: full item list for selection validation.
   * When provided, the cleanup watcher validates selectedIds against allItems
   * (not items), preserving cross-page selections. Navigation/selectAll still
   * use items. If not provided, falls back to items (existing behavior).
   */
  allItems?: ComputedRef<T[]>

  /** Extract unique ID from item */
  getRowKey: (item: T) => string

  /** Callback when detail should open (double-click, Enter) */
  onOpenDetail?: (id: string) => void

  /** Callback for context menu */
  onContextMenu?: (payload: { ids: string[]; x: number; y: number; columnIndex: number }) => void

  /** Callback for scrolling to index (connects to VirtualTable) */
  onScrollToIndex?: (index: number, align?: 'auto' | 'start' | 'end') => void
}

export interface UseTableSelectionReturn<T> {
  // === Selection State ===
  /** Set of selected item IDs */
  selectedIds: Ref<Set<string>>
  /** Last selected item ID (for Shift+Click range) */
  lastSelectedId: Ref<string | null>
  /** Count of selected items */
  selectedCount: ComputedRef<number>
  /** Count of selected items on the current page */
  selectedOnCurrentPage: ComputedRef<number>
  /** Count of selected items NOT on the current page */
  selectedOnOtherPages: ComputedRef<number>

  // === Selection Methods ===
  /** Check if item is selected by ID */
  isSelected: (id: string) => boolean
  /** Handle row click with modifier detection */
  handleRowClick: (id: string, event: MouseEvent) => void
  /** Handle row double-click (opens detail) */
  handleRowDoubleClick: (id: string) => void
  /**
   * Focus a row as a plain click does (no selection change), for a click that
   * never reaches the row: a link in a cell that leaves the table.
   */
  focusRow: (id: string) => void
  /** Handle right-click context menu */
  handleContextMenu: (id: string, event: MouseEvent, columnIndex: number) => void
  /** Select all items */
  selectAll: () => void
  /** Clear all selection */
  clearSelection: () => void
  /** Toggle selection of specific row by ID */
  toggleRowSelection: (id: string) => void
  /** Get selected items (for bulk operations) */
  getSelectedItems: () => T[]

  // === Focus State ===
  /** Currently focused row uid (null = no focus) */
  focusedUid: Ref<string | null>
  /** True when keyboard navigation is active */
  isKeyboardNav: Ref<boolean>

  // === Focus Methods ===
  /** Check if row with given uid is focused */
  isFocused: (uid: string) => boolean
  /** Exit keyboard navigation mode (call on mouse move/click) */
  exitKeyboardNav: () => void
  /** Move focus by delta rows (positive = down, negative = up) */
  moveFocus: (delta: number) => void
  /** Move focus to first row */
  goToFirst: () => void
  /** Move focus to last row */
  goToLast: () => void
  /** Toggle selection of focused row and move focus down */
  toggleFocusedSelection: () => void
  /** Open detail view for focused row */
  openFocusedItem: () => void
  /** Get focused item data */
  getFocusedItem: () => T | undefined

  // === Combined ===
  /** Clear selection and reset focus (for Escape handler) */
  clearAll: () => void

  // === Restore (for state persistence) ===
  /** Restore selection from saved namespace-qualified keys */
  restoreSelection: (savedKeys: string[], getItemKey?: (item: T) => string) => void
  /** Restore focus from saved namespace-qualified key */
  restoreFocus: (savedKey: string | null, getItemKey?: (item: T) => string) => void
  /** Suppress items watcher focus recalculation (call before deferred restore) */
  suppressFocusRecalc: (suppress: boolean) => void
}

// =============================================================================
// Composable
// =============================================================================

export function useTableSelection<T>(
  options: UseTableSelectionOptions<T>
): UseTableSelectionReturn<T> {
  const {
    items,
    allItems,
    getRowKey,
    onOpenDetail,
    onContextMenu,
    onScrollToIndex,
  } = options

  // ===========================================================================
  // Selection State
  // ===========================================================================

  const selectedIds = ref<Set<string>>(new Set())
  const lastSelectedId = ref<string | null>(null)

  function isSelected(id: string): boolean {
    return selectedIds.value.has(id)
  }

  /**
   * Handle row click with modifier detection.
   * - Simple click: updates focus only, NO selection change
   * - Ctrl/Cmd+Click: toggle single item
   * - Shift+Click: range select from lastSelectedId
   */
  function handleRowClick(id: string, event: MouseEvent): void {
    // Prevent browser text selection on Shift+click
    if (event.shiftKey) {
      event.preventDefault()
      window.getSelection()?.removeAllRanges()
    }

    // Simple click without modifier - only set focus, NO selection
    if (!event.ctrlKey && !event.metaKey && !event.shiftKey) {
      focusRow(id)
      return
    }

    // Always update focus to clicked row
    focusedUid.value = id

    if (event.ctrlKey || event.metaKey) {
      // Ctrl+Click: toggle single item selection
      if (selectedIds.value.has(id)) {
        selectedIds.value.delete(id)
      } else {
        selectedIds.value.add(id)
      }
      lastSelectedId.value = id
      triggerRef(selectedIds)
    } else if (event.shiftKey) {
      // Shift+Click: range select
      if (!lastSelectedId.value) {
        // No previous selection - select clicked item as start
        selectedIds.value.add(id)
        lastSelectedId.value = id
        triggerRef(selectedIds)
        return
      }

      const currentItems = items.value
      const startIdx = currentItems.findIndex(i => getRowKey(i) === lastSelectedId.value)
      const endIdx = currentItems.findIndex(i => getRowKey(i) === id)
      const [from, to] = startIdx < endIdx ? [startIdx, endIdx] : [endIdx, startIdx]

      for (let i = from; i <= to; i++) {
        selectedIds.value.add(getRowKey(currentItems[i]))
      }
      triggerRef(selectedIds)
    }
  }

  function focusRow(id: string): void {
    focusedUid.value = id
    // The anchor of a later Shift+Click range, as a plain click sets it.
    lastSelectedId.value = id
  }

  function handleRowDoubleClick(id: string): void {
    if (onOpenDetail) {
      onOpenDetail(id)
    }
  }

  function handleContextMenu(id: string, event: MouseEvent, columnIndex: number): void {
    event.preventDefault()

    // Update focus to right-clicked row
    focusedUid.value = id

    // Context menu operates on selection if row is selected,
    // otherwise operates on just this row (without changing selection)
    const targetIds = selectedIds.value.has(id)
      ? [...selectedIds.value]
      : [id]

    if (onContextMenu) {
      onContextMenu({
        ids: targetIds,
        x: event.clientX,
        y: event.clientY,
        columnIndex,
      })
    }
  }

  function selectAll(): void {
    selectedIds.value.clear()
    for (const item of items.value) {
      selectedIds.value.add(getRowKey(item))
    }
    triggerRef(selectedIds)
  }

  function clearSelection(): void {
    selectedIds.value.clear()
    lastSelectedId.value = null
    triggerRef(selectedIds)
  }

  /**
   * Toggle selection of specific row (for checkbox click).
   * Does not change focus.
   */
  function toggleRowSelection(id: string): void {
    if (selectedIds.value.has(id)) {
      selectedIds.value.delete(id)
    } else {
      selectedIds.value.add(id)
    }
    triggerRef(selectedIds)
  }

  const selectedCount = computed(() => selectedIds.value.size)

  /** Count of selected items visible on the current page (items = page slice) */
  const selectedOnCurrentPage = computed(() => {
    if (selectedIds.value.size === 0) return 0
    let count = 0
    for (const item of items.value) {
      if (selectedIds.value.has(getRowKey(item))) count++
    }
    return count
  })

  /** Count of selected items on other pages (total selected minus current page) */
  const selectedOnOtherPages = computed(() => {
    return selectedIds.value.size - selectedOnCurrentPage.value
  })

  function getSelectedItems(): T[] {
    // Use allItems (full dataset) when available so bulk actions operate
    // on all selected items across pages, not just the current page.
    const source = allItems ?? items
    return source.value.filter((item) => selectedIds.value.has(getRowKey(item)))
  }

  // ===========================================================================
  // Focus State
  // ===========================================================================

  const focusedUid = ref<string | null>(null)
  const isKeyboardNav = ref<boolean>(false)

  // Internal computed -- NOT exported. Used by moveFocus, goToFirst, etc.
  const _focusedIndex = computed(() => {
    if (!focusedUid.value) return -1
    return items.value.findIndex(item => getRowKey(item) === focusedUid.value)
  })

  // When true, the items watcher skips focusedUid recalculation.
  // Set during state restore to prevent stale focusedUid (from previous cluster)
  // from being cleared before rAF restore sets the correct focus.
  let _suppressFocusRecalc = false

  function isFocused(uid: string): boolean {
    return focusedUid.value === uid
  }

  function exitKeyboardNav(): void {
    isKeyboardNav.value = false
  }

  /**
   * Move focus by delta (positive = down, negative = up).
   * Uses 'auto' alignment - only scrolls if row is outside visible area.
   */
  function moveFocus(delta: number): void {
    const count = items.value.length
    if (count === 0) return

    // Enter keyboard navigation mode
    isKeyboardNav.value = true

    let currentIndex = _focusedIndex.value
    // If no current focus, start from boundary
    if (currentIndex === -1) {
      currentIndex = delta > 0 ? -1 : count
    }

    let newIndex = currentIndex + delta
    if (newIndex < 0) newIndex = 0
    else if (newIndex >= count) newIndex = count - 1

    focusedUid.value = getRowKey(items.value[newIndex])
    onScrollToIndex?.(newIndex, 'auto')
  }

  function goToFirst(): void {
    const count = items.value.length
    if (count === 0) return

    isKeyboardNav.value = true
    focusedUid.value = getRowKey(items.value[0])
    onScrollToIndex?.(0, 'start')
  }

  function goToLast(): void {
    const count = items.value.length
    if (count === 0) return

    isKeyboardNav.value = true
    focusedUid.value = getRowKey(items.value[count - 1])
    onScrollToIndex?.(count - 1, 'end')
  }

  /**
   * Toggle selection of focused row and move focus down.
   * Used by Space key handler.
   */
  function toggleFocusedSelection(): void {
    const count = items.value.length
    if (count === 0) return
    const idx = _focusedIndex.value
    if (idx < 0 || idx >= count) return

    const item = items.value[idx]
    const id = getRowKey(item)

    // Toggle selection
    if (selectedIds.value.has(id)) {
      selectedIds.value.delete(id)
    } else {
      selectedIds.value.add(id)
    }
    lastSelectedId.value = id
    triggerRef(selectedIds)

    // Move focus down
    moveFocus(1)
  }

  function openFocusedItem(): void {
    const idx = _focusedIndex.value
    if (idx < 0 || idx >= items.value.length) return
    const id = getRowKey(items.value[idx])
    onOpenDetail?.(id)
  }

  function getFocusedItem(): T | undefined {
    const idx = _focusedIndex.value
    if (idx < 0 || idx >= items.value.length) return undefined
    return items.value[idx]
  }

  // ===========================================================================
  // Combined
  // ===========================================================================

  /**
   * Clear selection and reset focus.
   * Used by Escape key handler (table.escape).
   */
  function clearAll(): void {
    clearSelection()
    focusedUid.value = null
  }

  /**
   * Restore selection from saved namespace-qualified keys.
   * Used when returning from detail view to restore previous selection.
   *
   * Note: empty savedKeys is a no-op (does NOT clear existing selection) — a
   * pre-existing contract the sort-only restore branch relies on; stale entries
   * are pruned by the items cleanup watcher below as data changes.
   * @param savedKeys - Array of serializeRowRef() keys to select
   * @param getItemKey - Function to extract the namespace-qualified key from item
   */
  function restoreSelection(
    savedKeys: string[],
    getItemKey: (item: T) => string = (item) => (item as { name?: string }).name ?? ''
  ): void {
    if (savedKeys.length === 0) return

    const wanted = new Set(savedKeys)
    selectedIds.value.clear()
    for (const item of items.value) {
      if (wanted.has(getItemKey(item))) {
        selectedIds.value.add(getRowKey(item))
      }
    }

    if (selectedIds.value.size > 0) {
      triggerRef(selectedIds)
    }
  }

  /**
   * Restore focus from a saved namespace-qualified key.
   * Used when returning from detail view to restore previous focus.
   * Falls back to the first row when the key is absent from the current list
   * (also the intended behavior for the FOCUS_RESET_SENTINEL key).
   * @param savedKey - serializeRowRef() key of item to focus (null for first item)
   * @param getItemKey - Function to extract the namespace-qualified key from item
   */
  function restoreFocus(
    savedKey: string | null,
    getItemKey: (item: T) => string = (item) => (item as { name?: string }).name ?? ''
  ): void {
    if (!savedKey) {
      focusedUid.value = items.value.length > 0 ? getRowKey(items.value[0]) : null
      return
    }
    const item = items.value.find(i => getItemKey(i) === savedKey)
    focusedUid.value = item ? getRowKey(item) : (items.value.length > 0 ? getRowKey(items.value[0]) : null)
  }

  // ===========================================================================
  // Watchers
  // ===========================================================================

  // Auto-focus first row when items load (0 -> non-zero transition)
  watch(
    () => items.value.length,
    (newLen, oldLen) => {
      const isInitialLoad = oldLen === undefined || oldLen === 0
      if (isInitialLoad && newLen > 0 && focusedUid.value === null) {
        focusedUid.value = getRowKey(items.value[0])
      }
    },
    { immediate: true }
  )

  // Selection cleanup: validate against allItems (full dataset) if provided,
  // otherwise against items (existing behavior for non-paginated callers).
  // This preserves cross-page selections when navigating between pages.
  watch(
    allItems ?? items,
    (newItems) => {
      if (selectedIds.value.size > 0) {
        // Build set of current item IDs for O(1) lookup
        const currentIds = new Set(newItems.map(getRowKey))

        // Remove any selected IDs that no longer exist in the full dataset
        let hasChanges = false
        for (const id of selectedIds.value) {
          if (!currentIds.has(id)) {
            selectedIds.value.delete(id)
            hasChanges = true
          }
        }

        // Clear lastSelectedId if it was deleted
        if (hasChanges) {
          if (lastSelectedId.value && !currentIds.has(lastSelectedId.value)) {
            lastSelectedId.value = null
          }
          triggerRef(selectedIds)
        }
      }
    },
    { deep: false }
  )

  // Focus validation: always against items (page-scoped).
  // When paginated, focusedUid clears if uid is off-page.
  watch(
    items,
    (newItems, oldItems) => {
      // Skip during state restore to prevent stale focusedUid from clearing focus
      if (_suppressFocusRecalc) return

      if (focusedUid.value) {
        const exists = newItems.some(item => getRowKey(item) === focusedUid.value)
        if (!exists) {
          // Find where the uid WAS in the old list to pick a neighbor
          const oldIndex = oldItems
            ? oldItems.findIndex(item => getRowKey(item) === focusedUid.value)
            : -1
          if (newItems.length === 0) {
            focusedUid.value = null
          } else {
            const neighborIndex = Math.min(
              oldIndex >= 0 ? oldIndex : 0,
              newItems.length - 1
            )
            focusedUid.value = getRowKey(newItems[neighborIndex])
          }
        }
        // If uid still exists, _focusedIndex computed auto-updates -- no action needed
      }
    },
    { deep: false }
  )

  // ===========================================================================
  // Return
  // ===========================================================================

  return {
    // Selection State
    selectedIds,
    lastSelectedId,
    selectedCount,
    selectedOnCurrentPage,
    selectedOnOtherPages,

    // Selection Methods
    isSelected,
    handleRowClick,
    handleRowDoubleClick,
    focusRow,
    handleContextMenu,
    selectAll,
    clearSelection,
    toggleRowSelection,
    getSelectedItems,

    // Focus State
    focusedUid,
    isKeyboardNav,

    // Focus Methods
    isFocused,
    exitKeyboardNav,
    moveFocus,
    goToFirst,
    goToLast,
    toggleFocusedSelection,
    openFocusedItem,
    getFocusedItem,

    // Combined
    clearAll,

    // Restore (for state persistence)
    restoreSelection,
    restoreFocus,
    suppressFocusRecalc: (suppress: boolean) => { _suppressFocusRecalc = suppress },
  }
}
