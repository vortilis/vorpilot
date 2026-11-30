/**
 * columnTypes.ts - Server-side column types for Table Cells API
 *
 * Provides unified column interface for working with server-side column definitions.
 * Used by VirtualTable for cells-based rendering.
 *
 * Flow:
 * 1. Scout API sends TABLE_DEFINITION with PrinterColumn[]
 * 2. toServerColumns() converts to ServerColumn[]
 * 3. useTableColumns composable provides reactive columns
 * 4. VirtualTable renders cells[] based on ServerColumn[]
 */
import type { Component } from 'vue'
import type { PrinterColumn, ResourceRow } from '@/services/adapters/types'

// =============================================================================
// Types
// =============================================================================

/**
 * Column type for display purposes
 *
 * - text: Plain text (default)
 * - date: ISO date, displayed as relative time
 * - number: Numeric value, right-aligned
 * - name: Resource name with emphasis styling
 */
export type ColumnType = 'text' | 'date' | 'number' | 'name'

/**
 * Server-side column definition (derived from PrinterColumn)
 *
 * Provides unified interface for table rendering with computed properties
 * like key (normalized) and type (mapped from PrinterColumn.type/format).
 */
export interface ServerColumn {
  /** Normalized column identifier (lowercase, no spaces) */
  key: string
  /** Display header text (from PrinterColumn.name) */
  header: string
  /** Column type for rendering/formatting */
  type: ColumnType
  /** Original format hint (e.g., 'date-time', 'name') */
  format?: string
  /** Column description for tooltips */
  description?: string
  /** Priority: 0=always visible, >0=wide mode only */
  priority: number
  /** Column width hint (CSS value) */
  width?: string
  /** Text alignment */
  align?: 'left' | 'center' | 'right'

  /** Index in original cells[] array. -1 for computed/custom columns */
  cellIndex: number

  /** Computed column: derive string value from row (instead of cells[]) */
  compute?: (row: ResourceRow) => string

  /** Format cell: transform value before display */
  formatCell?: (value: string) => string

  /** Custom renderer: Vue component instead of CellRenderer */
  component?: Component

  /** Metadata for custom components (depIndices, bar config, etc.) */
  meta?: Record<string, unknown>

  /** Text value for component columns — used by getCellValue, filter, display fallback */
  getValue?: (row: ResourceRow) => string

  /** Numeric value for sorting (priority over getValue/getCellValue in sort path) */
  sortValue?: (row: ResourceRow) => number | null
}

// =============================================================================
// Type Mapping
// =============================================================================

/**
 * Map PrinterColumn type/format to ColumnType
 *
 * Priority:
 * 1. format='name' → 'name' (resource name column)
 * 2. format='date-time' → 'date' (ISO timestamps)
 * 3. type='integer' → 'number' (numeric values)
 * 4. default → 'text'
 *
 * @param printerType - PrinterColumn.type ('string', 'integer', 'date', etc.)
 * @param format - PrinterColumn.format ('name', 'date-time', '')
 * @returns ColumnType for rendering
 */
export function mapColumnType(printerType: string, format: string): ColumnType {
  // Format takes precedence
  if (format === 'name') return 'name'
  if (format === 'date-time') return 'date'

  // Then type
  if (printerType === 'integer') return 'number'
  if (printerType === 'date') return 'date'

  return 'text'
}

/**
 * Normalize column name to key
 *
 * Converts PrinterColumn.name to a safe key:
 * - Lowercase
 * - Spaces → underscores
 * - Special chars removed
 *
 * Examples:
 * - "NAME" → "name"
 * - "Cluster IP" → "cluster_ip"
 * - "Up-to-date" → "up-to-date"
 *
 * @param name - PrinterColumn.name
 * @returns Normalized key
 */
export function normalizeColumnKey(name: string): string {
  return name
    .toLowerCase()
    .replace(/\s+/g, '_')
    .replace(/[^a-z0-9_-]/g, '')
}

/**
 * Determine default alignment based on column type
 *
 * @param type - ColumnType
 * @returns Default alignment
 */
export function getDefaultAlign(type: ColumnType): 'left' | 'center' | 'right' {
  switch (type) {
    case 'number':
      return 'right'
    case 'date':
      return 'right'
    default:
      return 'left'
  }
}

/**
 * Determine default width hint based on column type and header
 *
 * @param type - ColumnType
 * @param header - Column header text
 * @returns Width hint or undefined for auto
 */
export function getDefaultWidth(type: ColumnType, header: string): string | undefined {
  // Name columns get more space
  if (type === 'name') return undefined // flex

  // Date columns have fixed width
  if (type === 'date') return '100px'

  // Number columns are compact
  if (type === 'number') return '80px'

  // Short headers get fixed width, long headers flex
  if (header.length <= 6) return '80px'
  if (header.length <= 12) return '120px'

  return undefined // flex
}

// =============================================================================
// Conversion
// =============================================================================

/**
 * Convert PrinterColumn[] to ServerColumn[]
 *
 * Transforms server-provided column definitions into a format
 * suitable for table rendering with computed properties.
 *
 * @param columns - PrinterColumn[] from TABLE_DEFINITION event
 * @returns ServerColumn[] for table rendering
 */
export function toServerColumns(columns: PrinterColumn[]): ServerColumn[] {
  return columns.map((col, index): ServerColumn => {
    const type = mapColumnType(col.type, col.format)

    return {
      key: normalizeColumnKey(col.name),
      header: col.name,
      type,
      format: col.format || undefined,
      description: col.description || undefined,
      priority: col.priority,
      width: getDefaultWidth(type, col.name),
      align: getDefaultAlign(type),
      cellIndex: index,
    }
  })
}

/**
 * Filter columns by priority
 *
 * @param columns - ServerColumn[]
 * @param includeWide - Include columns with priority > 0
 * @returns Filtered columns
 */
export function filterColumnsByPriority(
  columns: ServerColumn[],
  includeWide: boolean = false
): ServerColumn[] {
  if (includeWide) return columns
  return columns.filter(col => col.priority === 0)
}
