/**
 * filterParser.ts - Advanced filter syntax parser and matcher
 *
 * Supports:
 * - AND (space): "nginx running" → contains both
 * - OR (comma): "nginx, redis" → contains either
 * - NOT (!): "!error" → excludes
 * - Column (:): "status:Run" → column-specific match
 *
 * Priority: NOT > AND > OR
 *
 * Grammar (BNF-like):
 * filter     = or_expr
 * or_expr    = and_expr (',' and_expr)*
 * and_expr   = term (SPACE term)*
 * term       = '!'? (column ':')? value
 * value      = [^ ,!:]*
 * column     = [^ ,!:]+
 */

import type { ServerColumn } from '@/config/columnTypes'

/**
 * AST node for filter expressions.
 *
 * - term: leaf node with search value
 * - and: all children must match
 * - or: any child must match
 */
export type FilterNode =
  | { type: 'term'; value: string; negated: boolean; column?: string }
  | { type: 'and'; children: FilterNode[] }
  | { type: 'or'; children: FilterNode[] }

export interface ParsedFilter {
  ast: FilterNode | null
  error?: string  // Reserved for future validation errors
}

export interface RowData {
  cells: (string | null | undefined)[]  // Some cells may be null/undefined
  namespace?: string
}

/**
 * Parse filter string into AST.
 *
 * Algorithm:
 * 1. Split by comma → OR groups
 * 2. For each OR group, split by space → AND terms
 * 3. For each term, parse negation (!) and column prefix (col:)
 *
 * @param input - Raw filter string from user input
 * @returns ParsedFilter with AST or null if empty
 */
export function parseFilter(input: string): ParsedFilter {
  const trimmed = input.trim()
  if (!trimmed) {
    return { ast: null }
  }

  // Step 1: Split by comma for OR groups
  const orGroups = trimmed.split(',').map(g => g.trim()).filter(Boolean)

  if (orGroups.length === 0) {
    return { ast: null }
  }

  // Step 2: Parse each OR group into AND terms
  const orChildren: FilterNode[] = []

  for (const group of orGroups) {
    const andTerms = parseAndGroup(group)
    if (andTerms.length === 0) continue

    if (andTerms.length === 1) {
      orChildren.push(andTerms[0])
    } else {
      orChildren.push({ type: 'and', children: andTerms })
    }
  }

  // Step 3: Wrap in OR if multiple groups
  if (orChildren.length === 0) {
    return { ast: null }
  }

  if (orChildren.length === 1) {
    return { ast: orChildren[0] }
  }

  return { ast: { type: 'or', children: orChildren } }
}

/**
 * Parse space-separated terms into AND group.
 */
function parseAndGroup(group: string): FilterNode[] {
  // Split by whitespace, preserving terms
  const tokens = group.split(/\s+/).filter(Boolean)
  return tokens.map(parseTerm)
}

/**
 * Parse single term: handle negation and column prefix.
 *
 * Examples:
 * - "nginx"       → { type: 'term', value: 'nginx', negated: false }
 * - "!error"      → { type: 'term', value: 'error', negated: true }
 * - "status:Run"  → { type: 'term', value: 'Run', negated: false, column: 'status' }
 * - "!name:test"  → { type: 'term', value: 'test', negated: true, column: 'name' }
 */
function parseTerm(token: string): FilterNode {
  let negated = false
  let remaining = token

  // Check for negation prefix
  if (remaining.startsWith('!')) {
    negated = true
    remaining = remaining.slice(1)
  }

  // Check for column prefix (first colon only)
  const colonIdx = remaining.indexOf(':')
  if (colonIdx > 0) {
    const column = remaining.slice(0, colonIdx).toLowerCase()
    const value = remaining.slice(colonIdx + 1)
    return { type: 'term', value, negated, column }
  }

  return { type: 'term', value: remaining, negated }
}

/**
 * Match a row against parsed filter.
 *
 * Matching rules:
 * - All matching is case-insensitive
 * - term without column: search in ALL cells + namespace
 * - term with column: search ONLY in that column (by header name)
 * - negated term: invert the match result
 * - AND: all children must match
 * - OR: any child must match
 *
 * @param filter - Parsed filter (from parseFilter)
 * @param row - Row data with cells and optional namespace
 * @param columns - Column definitions for column matching
 * @param getCellValue - Optional callback to get cell value by column index.
 *   Used by middleware columns (getValue, compute, formatCell).
 *   When not provided, falls back to row.cells[] directly.
 * @returns true if row matches filter
 */
export function matchFilter(
  filter: ParsedFilter,
  row: RowData,
  columns: ServerColumn[],
  getCellValue?: (colIdx: number) => string
): boolean {
  if (!filter.ast) return true  // Empty filter = show all
  return matchNode(filter.ast, row, columns, getCellValue)
}

/**
 * Recursively match AST node against row.
 */
function matchNode(
  node: FilterNode,
  row: RowData,
  columns: ServerColumn[],
  getCellValue?: (colIdx: number) => string
): boolean {
  switch (node.type) {
    case 'term':
      return matchTerm(node, row, columns, getCellValue)

    case 'and':
      return node.children.every(child => matchNode(child, row, columns, getCellValue))

    case 'or':
      return node.children.some(child => matchNode(child, row, columns, getCellValue))
  }
}

/**
 * Match single term against row.
 *
 * Column matching:
 * - Find column by header (case-insensitive)
 * - Get cell value at that column's index
 * - Match against term value
 *
 * Global matching (no column specified):
 * - Search in namespace (if present)
 * - Search in ALL cells
 * - Match if ANY contains the term
 */
function matchTerm(
  term: Extract<FilterNode, { type: 'term' }>,
  row: RowData,
  columns: ServerColumn[],
  getCellValue?: (colIdx: number) => string
): boolean {
  const searchValue = term.value.toLowerCase()
  let matched: boolean

  if (term.column) {
    // Column-specific search
    const colIdx = columns.findIndex(
      col => col.header.toLowerCase() === term.column
    )
    if (colIdx === -1) {
      // Column not found = no match
      matched = false
    } else {
      const cellValue = getCellValue
        ? getCellValue(colIdx).toLowerCase()
        : (row.cells[colIdx] ?? '').toLowerCase()
      matched = cellValue.includes(searchValue)
    }
  } else {
    // Global search: namespace + all cells
    if (getCellValue) {
      const values = [row.namespace?.toLowerCase() ?? '']
      for (let i = 0; i < columns.length; i++) {
        values.push(getCellValue(i).toLowerCase())
      }
      matched = values.some(v => v.includes(searchValue))
    } else {
      // Fallback: current behavior (row.cells[] directly)
      const searchableValues = [
        row.namespace?.toLowerCase() ?? '',
        ...row.cells.map(c => (c ?? '').toLowerCase())
      ]
      matched = searchableValues.some(v => v.includes(searchValue))
    }
  }

  // Apply negation
  return term.negated ? !matched : matched
}

/**
 * Strip column-specific terms from filter text.
 * Keeps plain text and negated terms, removes column:value terms.
 * Preserves OR structure (comma-separated groups).
 *
 * "nginx status:Running" → "nginx"
 * "nginx, redis" → "nginx, redis"
 * "status:Running" → ""
 */
export function stripColumnTerms(input: string): string {
  if (!input.trim()) return ''

  const orGroups = input.split(',')
  const result = orGroups
    .map(group => {
      const tokens = group.trim().split(/\s+/).filter(Boolean)
      const kept = tokens.filter(token => {
        const rest = token.startsWith('!') ? token.slice(1) : token
        return rest.indexOf(':') <= 0  // Keep if no colon or colon at start
      })
      return kept.join(' ')
    })
    .filter(group => group.trim().length > 0)

  return result.join(', ')
}

