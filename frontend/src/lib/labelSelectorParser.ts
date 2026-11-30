/**
 * labelSelectorParser.ts - K8s label selector string → LabelFilter[]
 *
 * Inverse of labelFilterStore.labelSelector computed.
 * Parses Kubernetes label selector syntax for URL query param deserialization.
 *
 * Supported syntax:
 *   app=nginx          → equals
 *   app!=nginx         → notEquals
 *   app in (v1,v2)     → equals (one LabelFilter per value)
 *   env notin (a,b)    → notEquals (one LabelFilter per value)
 *   tier               → exists
 *   !deprecated        → notExists
 *
 * Error handling: invalid expressions are skipped (no throw).
 * Fully invalid input → empty array.
 *
 * URL encoding: Vue Router decodes query params before passing to this function.
 * No manual decode/encode needed.
 *
 * @see stores/labelFilterStore.ts - labelSelector computed (serialization counterpart)
 */
import type { LabelFilter, FilterType } from '@/stores/labelFilterStore'

/**
 * Split a label selector string into top-level expression tokens.
 * Commas inside parentheses (in/notin value lists) are NOT treated as separators.
 *
 * Example: "app in (nginx,redis),env=prod" → ["app in (nginx,redis)", "env=prod"]
 */
function splitExpressions(selector: string): string[] {
  const parts: string[] = []
  let depth = 0
  let start = 0

  for (let i = 0; i < selector.length; i++) {
    const ch = selector[i]
    if (ch === '(') depth++
    else if (ch === ')') depth--
    else if (ch === ',' && depth === 0) {
      parts.push(selector.slice(start, i).trim())
      start = i + 1
    }
  }

  // Push the last segment
  const last = selector.slice(start).trim()
  if (last) parts.push(last)

  return parts.filter(Boolean)
}

/**
 * Parse a single expression token into one or more LabelFilter entries.
 * Returns empty array for unrecognized/invalid expressions (defensive).
 */
function parseExpression(expr: string): LabelFilter[] {
  const trimmed = expr.trim()
  if (!trimmed) return []

  // notExists: !key
  // Guard: key after ! must not start with another ! (e.g. !!invalid → [])
  if (trimmed.startsWith('!')) {
    const key = trimmed.slice(1).trim()
    if (!key || key.includes(' ') || key.startsWith('!')) return []
    return [{ id: crypto.randomUUID(), key, type: 'notExists' as FilterType }]
  }

  // in / notin: "key in (v1,v2)" or "key notin (v1,v2)"
  const inMatch = trimmed.match(/^([^\s!=]+)\s+(in|notin)\s+\(([^)]*)\)$/i)
  if (inMatch) {
    const key = inMatch[1]
    const op = inMatch[2].toLowerCase() as 'in' | 'notin'
    const type: FilterType = op === 'in' ? 'equals' : 'notEquals'
    const rawValues = inMatch[3]

    // Values inside parens are comma-separated, no nesting
    const values = rawValues.split(',').map(v => v.trim()).filter(v => v.length > 0)
    if (values.length === 0) return []

    // One LabelFilter per value — mirrors how addFilter works in the store
    return values.map(value => ({
      id: crypto.randomUUID(),
      key,
      value,
      type,
    }))
  }

  // notEquals: key!=value
  const notEqMatch = trimmed.match(/^([^\s!=]+)!=(.*)$/)
  if (notEqMatch) {
    const key = notEqMatch[1]
    const value = notEqMatch[2]
    return [{ id: crypto.randomUUID(), key, value, type: 'notEquals' as FilterType }]
  }

  // equals: key=value
  const eqMatch = trimmed.match(/^([^\s!=]+)=(.*)$/)
  if (eqMatch) {
    const key = eqMatch[1]
    const value = eqMatch[2]
    return [{ id: crypto.randomUUID(), key, value, type: 'equals' as FilterType }]
  }

  // exists: bare key (no operators, no spaces, no !)
  if (/^[^\s!=]+$/.test(trimmed)) {
    return [{ id: crypto.randomUUID(), key: trimmed, type: 'exists' as FilterType }]
  }

  // Unrecognized — skip
  return []
}

/**
 * Parse a K8s label selector string into LabelFilter array.
 *
 * @param selector - Decoded K8s label selector string (e.g. "app=nginx,env!=dev")
 * @returns Array of LabelFilter. Empty array if selector is empty or fully invalid.
 */
export function parseLabelSelector(selector: string): LabelFilter[] {
  if (!selector.trim()) return []

  const expressions = splitExpressions(selector)
  const filters: LabelFilter[] = []

  for (const expr of expressions) {
    // Each expression may produce 0..N filters (in/notin expand to multiple)
    const parsed = parseExpression(expr)
    filters.push(...parsed)
  }

  return filters
}
