/**
 * useColumnWidths - Column width management for virtual tables
 *
 * Features:
 * - Auto-calculate preferred widths from header text
 * - Priority-based shrinking (lower index = higher priority)
 * - User resize via CSS custom properties
 * - Persist widths to localStorage
 * - reservedWidth parameter for fixed UI columns (checkbox, future row-actions, expand)
 *
 * Usage:
 * ```typescript
 * const reservedWidth = computed(() => selectable ? CHECKBOX_COL_WIDTH : 0)
 * const { columnStyles, totalWidth, resizeColumn } = useColumnWidths({
 *   columns: serverColumns,
 *   containerRef: scrollRef,
 *   storageKey: computed(() => `${clusterId}:${resourceType}`),
 *   reservedWidth,
 * })
 * ```
 */
import { ref, computed, watch, onMounted, type Ref, type ComputedRef } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import { useDensityStore } from '@/stores/densityStore'

// =============================================================================
// Types
// =============================================================================

export interface ColumnWidthState {
  /** Column key */
  key: string
  /** Minimum width in px */
  minWidth: number
  /** Preferred width (from content) in px */
  preferredWidth: number
  /** Priority (lower = higher priority, shrinks last) */
  priority: number
  /** Current width in px */
  currentWidth: number
}

export interface UseColumnWidthsOptions {
  /** Columns from TABLE_DEFINITION */
  columns: ComputedRef<ServerColumn[]>
  /** Items with cell values for measuring content width */
  items: ComputedRef<{ cells: string[]; namespace?: string }[]>
  /** Container element ref for measuring available width */
  containerRef: Ref<HTMLElement | null>
  /** Storage key for persisting widths (e.g., 'cluster:pods') */
  storageKey?: ComputedRef<string>
  /** Custom cell value getter (for prepended columns like Namespace) */
  getCellValue?: (item: { cells: string[]; namespace?: string }, colIdx: number) => string
  /**
   * Width of fixed UI columns not tracked in columnWidths (checkbox, row-actions, expand).
   * Added to totalWidth so table elements sized from totalWidth account for all rendered columns.
   *
   * Example usage in VirtualTable.vue:
   *   const reservedWidth = computed(() => props.selectable ? CHECKBOX_COL_WIDTH : 0)
   *   useColumnWidths({ ..., reservedWidth })
   *
   * Defaults to ref(0) — no effect on existing callers (backward compatible).
   *
   * Extension pattern for future columns:
   *   reservedWidth = computed(() =>
   *     (selectable ? CHECKBOX_COL_WIDTH : 0) +
   *     (hasRowActions ? ROW_ACTIONS_COL_WIDTH : 0)
   *   )
   */
  reservedWidth?: Ref<number> | ComputedRef<number>
}

export interface UseColumnWidthsReturn {
  /** Width states for all columns */
  columnWidths: ComputedRef<ColumnWidthState[]>
  /** CSS styles for table columns (to apply to colgroup) */
  columnStyles: ComputedRef<Record<string, string>[]>
  /** Total table width */
  totalWidth: ComputedRef<number>
  /** Resize a column by key */
  resizeColumn: (key: string, newWidth: number) => void
  /** Reset all columns to preferred widths */
  resetWidths: () => void
  /** Get column width by key */
  getColumnWidth: (key: string) => number
}

// =============================================================================
// Constants
// =============================================================================

const DEFAULT_MIN_WIDTH = 60
const DEFAULT_PREFERRED_WIDTH = 120
const NAME_COLUMN_MIN_WIDTH = 150
const NAME_COLUMN_PREFERRED_WIDTH = 200

// CSS variable --checkbox-col-width (defined in VirtualTable.vue <style>) is the
// single source of truth for the rendered checkbox column width.
// This constant must stay in sync with that CSS rule:
//   .col-checkbox { width: 48px; min-width: 48px; max-width: 48px; }
//
// Reserved width extension points:
//   - Row actions column (future): typical 48-64px
//     Example: export const ROW_ACTIONS_COL_WIDTH = 48
//   - Expand/collapse column (future): typical 48px
//     Example: export const EXPAND_COL_WIDTH = 48
//
// To add a new fixed column, update the caller (VirtualTable.vue):
//   const reservedWidth = computed(() =>
//     (selectable ? CHECKBOX_COL_WIDTH : 0) +
//     (hasRowActions ? ROW_ACTIONS_COL_WIDTH : 0) +
//     (expandable ? EXPAND_COL_WIDTH : 0)
//   )
// Then add a test case in useColumnWidths.test.ts.
//
// Export so callers can compose the value without magic numbers.
export const CHECKBOX_COL_WIDTH = 48

/**
 * Read CSS variable as float (for --char-width which is unitless)
 */
function getCssVar(name: string, fallback: number): number {
  const value = getComputedStyle(document.documentElement).getPropertyValue(name).trim()
  return parseFloat(value) || fallback
}

// Width hints based on column type
const TYPE_WIDTH_HINTS: Record<string, { min: number; preferred: number }> = {
  name: { min: NAME_COLUMN_MIN_WIDTH, preferred: NAME_COLUMN_PREFERRED_WIDTH },
  namespace: { min: 80, preferred: 120 },
  status: { min: 60, preferred: 100 },
  date: { min: 100, preferred: 140 },
  age: { min: 60, preferred: 80 },
  number: { min: 50, preferred: 80 },
  text: { min: DEFAULT_MIN_WIDTH, preferred: DEFAULT_PREFERRED_WIDTH },
}

// =============================================================================
// Composable
// =============================================================================

export function useColumnWidths(options: UseColumnWidthsOptions): UseColumnWidthsReturn {
  const {
    columns,
    items,
    containerRef: _containerRef,
    storageKey,
    getCellValue,
    reservedWidth = ref(0), // Fixed UI columns (checkbox etc.) not in columnWidths
  } = options

  // Default cell value getter
  const defaultGetCellValue = (item: { cells: string[] }, colIdx: number) => item.cells[colIdx] ?? ''
  const cellValueGetter = getCellValue ?? defaultGetCellValue

  // Density store for reactive updates
  const densityStore = useDensityStore()

  // ==========================================================================
  // State
  // ==========================================================================

  // User-set widths (persisted)
  const userWidths = ref<Record<string, number>>({})

  // Track previous char width for scaling userWidths on density change
  const prevCharWidth = ref(getCssVar('--char-width', 7.5))

  // ==========================================================================
  // Content Width Calculation
  // ==========================================================================

  // Character widths from CSS variables (reactive via density changes)
  const CELL_PADDING = 24 // 12px padding on each side

  function getCharWidth(): number {
    return getCssVar('--char-width', 7.5)
  }

  function getCharWidthMono(): number {
    return getCssVar('--char-width-mono', 7.8)
  }

  /**
   * Calculate width from string length
   */
  function estimateWidth(text: string, isMonospace: boolean): number {
    const charWidth = isMonospace ? getCharWidthMono() : getCharWidth()
    return Math.ceil(text.length * charWidth) + CELL_PADDING
  }

  /**
   * Calculate minimum width for header text
   * Headers are uppercase, smaller font, plus sort indicator
   */
  function getHeaderWidth(header: string): number {
    // Headers use ~6.5px per char (smaller font, uppercase tends to be wider)
    const HEADER_CHAR_WIDTH = 6.5
    const SORT_INDICATOR_WIDTH = 20 // space for ↕ indicator
    return Math.ceil(header.length * HEADER_CHAR_WIDTH) + CELL_PADDING + SORT_INDICATOR_WIDTH
  }

  /**
   * Get max content width for a column (excluding top 10% outliers)
   */
  function getContentWidth(colIdx: number, colType: string): number {
    const allItems = items.value
    if (allItems.length === 0) return 0

    // Collect all cell lengths for this column
    // Use cellValueGetter to support prepended columns (like Namespace)
    const lengths = allItems
      .map(item => cellValueGetter(item, colIdx))
      .map(cell => cell.length)
      .sort((a, b) => a - b)

    // Remove top 10% (outliers)
    const cutoffIndex = Math.floor(lengths.length * 0.9)
    const filteredLengths = lengths.slice(0, Math.max(cutoffIndex, 1))

    // Get max from remaining 90%
    const maxLength = Math.max(...filteredLengths)

    // Estimate pixel width
    const isMonospace = colType === 'date' || colType === 'number' || colType === 'age'
    return estimateWidth('x'.repeat(maxLength), isMonospace)
  }

  // ==========================================================================
  // Computed
  // ==========================================================================

  /**
   * Calculate column width states based on content
   */
  const columnWidths = computed<ColumnWidthState[]>(() => {
    return columns.value.map((col, index) => {
      const typeHint = TYPE_WIDTH_HINTS[col.type] || TYPE_WIDTH_HINTS.text

      // Calculate content-based width
      const contentWidth = getContentWidth(index, col.type)

      // Calculate header text width (column can't be narrower than header)
      const headerWidth = getHeaderWidth(col.header)

      // Use server-provided width if available
      const serverWidth = col.width ? parseWidth(col.width) : null

      // Preferred = max(contentWidth, headerWidth, typeHint, serverWidth)
      const preferredWidth = Math.max(
        contentWidth,
        headerWidth,
        serverWidth ?? 0,
        typeHint.preferred
      )

      // Min width = max(typeHint.min, headerWidth) - can't shrink below header
      const minWidth = Math.max(typeHint.min, headerWidth)

      // User width takes precedence over everything
      const currentWidth = userWidths.value[col.key] ?? preferredWidth

      return {
        key: col.key,
        minWidth,
        preferredWidth,
        priority: index, // Lower index = higher priority
        currentWidth: Math.max(currentWidth, minWidth),
      }
    })
  })

  /**
   * CSS styles for each column (fixed width)
   */
  const columnStyles = computed<Record<string, string>[]>(() => {
    return columnWidths.value.map((cw) => ({
      width: `${cw.currentWidth}px`,
      minWidth: `${cw.currentWidth}px`,
      maxWidth: `${cw.currentWidth}px`,
    }))
  })

  /**
   * Total table width.
   *
   * Includes reservedWidth to account for fixed UI columns rendered outside
   * the data column set (checkbox, future row-actions, expand columns).
   *
   * When no reservedWidth is passed (legacy callers), defaults to ref(0)
   * so behaviour is identical to before.
   *
   * To add a new fixed column in VirtualTable:
   *   1. Define its CSS width constant here (e.g. ROW_ACTIONS_COL_WIDTH = 48)
   *   2. Export it alongside CHECKBOX_COL_WIDTH
   *   3. Add it to reservedWidth computation in VirtualTable.vue
   *   4. Add a test case in useColumnWidths.test.ts
   */
  const totalWidth = computed(() => {
    const dataWidth = columnWidths.value.reduce((sum, cw) => sum + cw.currentWidth, 0)
    return dataWidth + reservedWidth.value
  })

  // ==========================================================================
  // Methods
  // ==========================================================================

  /**
   * Resize a column by key
   */
  function resizeColumn(key: string, newWidth: number): void {
    const colState = columnWidths.value.find((cw) => cw.key === key)
    if (!colState) return

    const clampedWidth = Math.max(newWidth, colState.minWidth)
    userWidths.value[key] = clampedWidth

    // Persist to localStorage
    saveToStorage()
  }

  /**
   * Reset all columns to preferred widths
   */
  function resetWidths(): void {
    userWidths.value = {}
    saveToStorage()
  }

  /**
   * Get column width by key
   */
  function getColumnWidth(key: string): number {
    const colState = columnWidths.value.find((cw) => cw.key === key)
    return colState?.currentWidth ?? DEFAULT_PREFERRED_WIDTH
  }

  // ==========================================================================
  // Storage
  // ==========================================================================

  /**
   * Load widths from localStorage
   */
  function loadFromStorage(): void {
    if (!storageKey?.value) return
    try {
      const key = `vorp:columnWidths:${storageKey.value}`
      const stored = localStorage.getItem(key)
      if (stored) {
        userWidths.value = JSON.parse(stored)
      }
    } catch (e) {
      console.warn('[useColumnWidths] Failed to load from storage:', e)
    }
  }

  /**
   * Save widths to localStorage
   */
  function saveToStorage(): void {
    if (!storageKey?.value) return
    try {
      const key = `vorp:columnWidths:${storageKey.value}`
      if (Object.keys(userWidths.value).length > 0) {
        localStorage.setItem(key, JSON.stringify(userWidths.value))
      } else {
        localStorage.removeItem(key)
      }
    } catch (e) {
      console.warn('[useColumnWidths] Failed to save to storage:', e)
    }
  }

  // ==========================================================================
  // Helpers
  // ==========================================================================

  /**
   * Parse width string (e.g., "120px", "10%") to pixels
   */
  function parseWidth(width: string): number | null {
    if (width.endsWith('px')) {
      return parseInt(width, 10)
    }
    // For percentage, we'd need container width - return null for now
    return null
  }

  // ==========================================================================
  // Lifecycle
  // ==========================================================================

  // Load stored widths on mount
  onMounted(() => {
    loadFromStorage()
  })

  // Reload when storage key changes (different resource type)
  watch(
    () => storageKey?.value,
    () => {
      userWidths.value = {}
      loadFromStorage()
    }
  )

  // Scale userWidths when density changes
  watch(
    () => densityStore.densityVersion,
    () => {
      requestAnimationFrame(() => {
        const newCharWidth = getCharWidth()
        const ratio = newCharWidth / prevCharWidth.value

        // Scale all user-resized widths proportionally
        if (ratio !== 1 && Object.keys(userWidths.value).length > 0) {
          for (const col in userWidths.value) {
            userWidths.value[col] = Math.round(userWidths.value[col] * ratio)
          }
          saveToStorage()
        }

        prevCharWidth.value = newCharWidth
      })
    }
  )

  // ==========================================================================
  // Return
  // ==========================================================================

  return {
    columnWidths,
    columnStyles,
    totalWidth,
    resizeColumn,
    resetWidths,
    getColumnWidth,
  }
}
