/**
 * valueTypes.ts — what a typed text becomes in the object, and back. Pure.
 *
 * Every form field knows the type of its value. The text the user types turns
 * into that type when it is valid ("8080" into the number 8080 where a port may
 * also be a name, "0644" into 420 for a file mode); text that is not valid yet
 * stays out of the object and is reported instead, so neither the preview nor
 * the dry-run sees "replicas: 3x". Empty text means "not set".
 */

export type ValueType =
  | 'string'
  | 'integer'
  | 'number'
  | 'boolean'
  /** A port or percent: digits become a number, anything else stays text. */
  | 'intOrString'
  /** A Kubernetes quantity ("500m", "1Gi"); kept as text. */
  | 'quantity'
  /** A file mode typed in octal ("0644"), stored as its decimal number (420). */
  | 'octal'

export interface ValueRules {
  min?: number
  max?: number
  /** string: the allowed values. */
  options?: readonly string[]
}

export type Parsed = { ok: true; value: unknown } | { ok: false; error: string }

const WHOLE = /^-?\d+$/
const OCTAL = /^0?[0-7]{1,4}$/
const QUANTITY = /^[+-]?(\d+(\.\d*)?|\.\d+)(Ki|Mi|Gi|Ti|Pi|Ei|n|u|m|k|M|G|T|P|E|[eE][+-]?\d+)?$/

function bounds(n: number, rules: ValueRules): string | null {
  if (rules.min !== undefined && n < rules.min) return `Must be at least ${rules.min}`
  if (rules.max !== undefined && n > rules.max) return `Must be at most ${rules.max}`
  return null
}

function number(n: number, rules: ValueRules): Parsed {
  const error = bounds(n, rules)
  return error ? { ok: false, error } : { ok: true, value: n }
}

/** The value of a text, by type; { ok: true, value: undefined } for empty text. */
export function parseText(type: ValueType, text: string, rules: ValueRules = {}): Parsed {
  const t = text.trim()
  if (t === '') return { ok: true, value: undefined }
  switch (type) {
    case 'integer':
      return WHOLE.test(t) ? number(Number(t), rules) : { ok: false, error: 'Must be a whole number' }
    case 'number':
      return Number.isFinite(Number(t)) ? number(Number(t), rules) : { ok: false, error: 'Must be a number' }
    case 'boolean':
      return t === 'true' || t === 'false' ? { ok: true, value: t === 'true' } : { ok: false, error: 'Must be true or false' }
    case 'intOrString':
      return WHOLE.test(t) ? number(Number(t), rules) : { ok: true, value: t }
    case 'quantity':
      return QUANTITY.test(t) ? { ok: true, value: t } : { ok: false, error: 'Must be a quantity, like 500m or 1Gi' }
    case 'octal':
      return OCTAL.test(t) ? number(parseInt(t, 8), rules) : { ok: false, error: 'Must be an octal mode, like 0644' }
    default:
      if (rules.options && !rules.options.includes(t)) return { ok: false, error: `Must be one of: ${rules.options.join(', ')}` }
      // Strings keep their spaces inside; only the ends are trimmed.
      return { ok: true, value: t }
  }
}

/** The text a value shows in its field. */
export function formatValue(type: ValueType, value: unknown): string {
  if (value === undefined || value === null) return ''
  if (type === 'octal' && typeof value === 'number') return `0${value.toString(8)}`
  return String(value)
}
