/**
 * Table keyboard layer for resource navigation.
 *
 * Connects hotkey registry to table navigation functions.
 * Handles table-specific shortcuts: arrows, Enter, Space, Ctrl+A, Escape.
 *
 * Uses narrowed interface (not full UseVirtualTableReturn) for flexibility
 * with useTableSelection composable.
 *
 * Usage:
 * ```ts
 * useTableKeyboard({
 *   table: {
 *     focusedUid,
 *     moveFocus,
 *     goToFirst,
 *     goToLast,
 *     toggleFocusedSelection,
 *     openFocusedItem,
 *     selectAll,
 *     clearSelection,
 *   },
 *   enabled: computed(() => props.keyboardShortcuts),
 * })
 * ```
 */

import { type Ref, type ComputedRef, type MaybeRefOrGetter } from 'vue'
import { useKeyboardLayer } from '@/composables/keyboard'

/**
 * Narrowed interface for table keyboard navigation.
 * Works with both useVirtualTable and useTableSelection.
 */
export interface TableKeyboardMethods {
  /** Current focused row uid (null = no focus) */
  focusedUid: Ref<string | null>
  /** Move focus by delta rows */
  moveFocus: (delta: number) => void
  /** Move focus to first row */
  goToFirst: () => void
  /** Move focus to last row */
  goToLast: () => void
  /** Toggle selection of focused row */
  toggleFocusedSelection: () => void
  /** Open detail for focused row */
  openFocusedItem: () => void
  /** Select all rows */
  selectAll: () => void
  /** Clear selection only (for Escape) - focus remains */
  clearSelection: () => void
  /** Number of selected items (for cascading Escape) */
  selectedCount: ComputedRef<number>
  /** Scroll horizontally by delta pixels */
  scrollHorizontal?: (delta: number) => void
  /** Navigate to next pagination page (optional -- only when paginated) */
  nextPage?: () => void
  /** Navigate to previous pagination page (optional -- only when paginated) */
  prevPage?: () => void
}

export interface UseTableKeyboardOptions {
  /** Table methods (can be from useVirtualTable or useTableSelection) */
  table: TableKeyboardMethods
  /** Whether keyboard layer is enabled */
  enabled?: MaybeRefOrGetter<boolean> | Ref<boolean> | ComputedRef<boolean>
  /**
   * Optional drilldown callback.
   * Called when Shift+Enter is pressed on a focused row.
   * If not provided, table.drilldown hotkey is not registered.
   */
  onDrilldown?: () => void
  /**
   * Optional clear filter callback.
   * Called when Escape pressed with no selection.
   * Returns true if filter was cleared, false otherwise.
   */
  onClearFilter?: () => boolean
  /**
   * Optional drilldown exit callback.
   * Called when Escape pressed with no selection and no text filter.
   * Returns true if drilldown was exited (ESC consumed), false otherwise.
   */
  onExitDrilldown?: () => boolean
  /**
   * Optional advanced filter clear callback.
   * Called when Escape pressed with no selection, no text filter, and no drilldown.
   * Shows confirm dialog, returns true if dialog was shown (ESC consumed).
   */
  onClearAdvancedFilters?: () => boolean
  /**
   * Optional copy callback.
   * Called when Ctrl+C is pressed.
   * Returns true if copy was handled (event consumed).
   */
  onCopy?: () => boolean
}

/**
 * Register table keyboard layer.
 * Automatically manages registration on mount/unmount.
 */
export function useTableKeyboard(options: UseTableKeyboardOptions) {
  const { table, enabled = true, onDrilldown, onClearFilter, onExitDrilldown, onClearAdvancedFilters, onCopy } = options

  useKeyboardLayer({
    id: 'table',
    enabled: enabled ?? true, // Pass ref/getter directly, useKeyboardLayer handles reactivity
    handlers: {
      // Navigation
      'table.moveDown': () => {
        if (!table.focusedUid.value) {
          table.goToFirst()
        } else {
          table.moveFocus(1)
        }
        return true
      },

      'table.moveUp': () => {
        if (!table.focusedUid.value) {
          table.goToLast()
        } else {
          table.moveFocus(-1)
        }
        return true
      },

      'table.pageDown': () => {
        table.moveFocus(10)
        return true
      },

      'table.pageUp': () => {
        table.moveFocus(-10)
        return true
      },

      'table.first': () => {
        table.goToFirst()
        return true
      },

      'table.last': () => {
        table.goToLast()
        return true
      },

      // Actions
      'table.open': () => {
        table.openFocusedItem()
        return true
      },

      'table.toggleSelect': () => {
        table.toggleFocusedSelection()
        return true
      },

      'table.selectAll': () => {
        table.selectAll()
        return true
      },

      // Cascading Escape: filter → selection → drilldown exit → advanced → propagate
      'table.escape': () => {
        if (onClearFilter?.()) {
          return true
        }
        if (table.selectedCount.value > 0) {
          table.clearSelection()
          return true
        }
        if (onExitDrilldown?.()) {
          return true
        }
        if (onClearAdvancedFilters?.()) {
          return true
        }
        return false
      },

      // Drilldown to related child resources (Shift+Enter)
      'table.drilldown': () => {
        if (!table.focusedUid.value) return false
        onDrilldown?.()
        return true
      },

      // Horizontal scroll
      'table.scrollLeft': () => {
        table.scrollHorizontal?.(-100)
        return true
      },

      'table.scrollRight': () => {
        table.scrollHorizontal?.(100)
        return true
      },

      // Pagination
      'table.nextPage': () => {
        table.nextPage?.()
        return true
      },

      'table.prevPage': () => {
        table.prevPage?.()
        return true
      },

      // Copy focused/selected rows
      'table.copy': () => {
        if (onCopy) return onCopy()
        return false
      },
    },
  })
}
