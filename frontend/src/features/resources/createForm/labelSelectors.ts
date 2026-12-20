/**
 * labelSelectors.ts — a label selector (matchLabels and matchExpressions) as
 * the create pages edit it: the checks before any call, the selector as the
 * `labelSelector` text a list call takes, whether it selects an object by its
 * labels, and the field paths its parts draw. Pure; shared by the
 * NetworkPolicy and PodDisruptionBudget pages.
 *
 * The rules follow the API server's ValidateLabelSelector: a key is a
 * qualified name (an optional DNS-subdomain prefix and "/", then a name of at
 * most 63), a value a label value (empty allowed); In and NotIn take values,
 * Exists and DoesNotExist none; no other operator. selectorMatches follows
 * LabelSelectorAsSelector: no selector selects nothing, an empty one
 * everything, and a selector the server would refuse selects nothing (so a
 * warning never rests on one).
 */
import { matchesExpression } from '../affinity/nodeScheduling'
import { subdomainNameError } from './objectNames'
import type { PodOperator } from '../affinity/affinityModel'

export const SELECTOR_OPERATORS: readonly PodOperator[] = ['In', 'NotIn', 'Exists', 'DoesNotExist']

/** The namespace label every namespace carries (from 1.21): its name. */
export const NAMESPACE_NAME_LABEL = 'kubernetes.io/metadata.name'

/** The fields of a selector the pages draw, as patterns under it (fieldPatterns.ts). */
export const SELECTOR_FIELDS: readonly string[] = [
  '', 'matchLabels', 'matchExpressions', 'matchExpressions.*',
  'matchExpressions.*.key', 'matchExpressions.*.operator', 'matchExpressions.*.values',
]

type Obj = Record<string, unknown>

function obj(value: unknown): Obj | undefined {
  return typeof value === 'object' && value !== null && !Array.isArray(value) ? value as Obj : undefined
}

// A name part of a key, and a label value: alphanumerics at both ends, "-", "_" and "." inside.
const NAME = /^([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9]$/
const NAME_RULE = 'Letters, digits, "-", "_" and "."; starts and ends with a letter or digit'

/** What is wrong with a label key (a qualified name: "app" or "example.com/app"), or null. */
export function labelKeyError(key: string): string | null {
  if (!key) return 'Required'
  const parts = key.split('/')
  if (parts.length > 2) return 'At most one "/": prefix/name'
  const name = parts[parts.length - 1]
  if (parts.length === 2) {
    if (!parts[0]) return 'The prefix before "/" is empty'
    const prefix = subdomainNameError(parts[0])
    if (prefix) return `Prefix: ${prefix.charAt(0).toLowerCase()}${prefix.slice(1)}`
  }
  if (!name) return 'The name after "/" is empty'
  if (name.length > 63) return 'The name is at most 63 characters'
  return NAME.test(name) ? null : NAME_RULE
}

/** What is wrong with a label value (empty is a value), or null. */
export function labelValueError(value: string): string | null {
  if (value === '') return null
  if (value.length > 63) return 'At most 63 characters'
  return NAME.test(value) ? null : NAME_RULE
}

function lowerFirst(text: string): string {
  return text.charAt(0).toLowerCase() + text.slice(1)
}

function expressionsOf(selector: Obj): unknown[] {
  return Array.isArray(selector.matchExpressions) ? selector.matchExpressions : []
}

/**
 * What is wrong with a selector, by field path (base: the selector's own
 * path, "spec.podSelector"). A key or value of matchLabels lands on
 * matchLabels with the key named; a condition's on its key, operator or values.
 */
export function selectorErrors(selector: unknown, base: string): Record<string, string> {
  const errors: Record<string, string> = {}
  const s = obj(selector)
  if (!s) return errors
  for (const [key, value] of Object.entries(obj(s.matchLabels) ?? {})) {
    const at = `${base}.matchLabels`
    const keyError = labelKeyError(key)
    if (keyError) errors[at] ??= `${key || '(empty key)'}: ${lowerFirst(keyError)}`
    const valueError = labelValueError(String(value ?? ''))
    if (valueError) errors[at] ??= `${key}: ${lowerFirst(valueError)}`
  }
  expressionsOf(s).forEach((raw, index) => {
    const at = `${base}.matchExpressions[${index}]`
    const e = obj(raw) ?? {}
    const key = typeof e.key === 'string' ? e.key : ''
    const keyError = labelKeyError(key)
    if (keyError) errors[`${at}.key`] = keyError
    const operator = e.operator
    const values = Array.isArray(e.values) ? e.values.map(v => String(v)) : []
    if (!SELECTOR_OPERATORS.includes(operator as PodOperator)) {
      errors[`${at}.operator`] = `Must be one of: ${SELECTOR_OPERATORS.join(', ')}`
    } else if (operator === 'In' || operator === 'NotIn') {
      if (values.length === 0) errors[`${at}.values`] = 'Required for In and NotIn'
    } else if (values.length > 0) {
      errors[`${at}.values`] = `${String(operator)} takes no values`
    }
    for (const value of values) {
      const valueError = labelValueError(value)
      if (valueError && !errors[`${at}.values`]) errors[`${at}.values`] = `${value}: ${lowerFirst(valueError)}`
    }
  })
  return errors
}

/** Whether a selector has nothing in it: {} (or empty matchLabels and matchExpressions). */
export function isEmptySelector(selector: unknown): boolean {
  const s = obj(selector)
  return !s || (Object.keys(obj(s.matchLabels) ?? {}).length === 0 && expressionsOf(s).length === 0)
}

/**
 * The selector as the labelSelector text of a list call ("app=web,tier in
 * (a,b),!legacy"); "" for an empty one (everything); null when the server
 * would refuse it, so no call is made with it.
 */
export function selectorString(selector: unknown): string | null {
  const s = obj(selector)
  if (!s || Object.keys(selectorErrors(s, '')).length > 0) return null
  const parts = Object.entries(obj(s.matchLabels) ?? {}).map(([key, value]) => `${key}=${String(value ?? '')}`)
  for (const raw of expressionsOf(s)) {
    const e = obj(raw) ?? {}
    const values = Array.isArray(e.values) ? e.values.map(String).join(',') : ''
    if (e.operator === 'In') parts.push(`${String(e.key)} in (${values})`)
    else if (e.operator === 'NotIn') parts.push(`${String(e.key)} notin (${values})`)
    else if (e.operator === 'Exists') parts.push(String(e.key))
    else parts.push(`!${String(e.key)}`)
  }
  return parts.join(',')
}

/**
 * Whether a selector selects an object with these labels, as the API server
 * reads it: none (null, undefined) selects nothing, an empty one everything,
 * one it would refuse nothing.
 */
export function selectorMatches(selector: unknown, labels: Readonly<Record<string, string>>): boolean {
  const s = obj(selector)
  if (!s || Object.keys(selectorErrors(s, '')).length > 0) return false
  for (const [key, value] of Object.entries(obj(s.matchLabels) ?? {})) {
    if (!Object.hasOwn(labels, key) || labels[key] !== String(value ?? '')) return false
  }
  return expressionsOf(s).every(raw => {
    const e = obj(raw) ?? {}
    return matchesExpression(labels, {
      key: String(e.key), operator: e.operator as PodOperator, values: Array.isArray(e.values) ? e.values.map(String) : [],
    })
  })
}

/** Two selectors are the same when they hold the same labels and the same conditions in the same order. */
export function sameSelector(a: unknown, b: unknown): boolean {
  const canonical = (value: unknown) => {
    const s = obj(value) ?? {}
    const labels = Object.entries(obj(s.matchLabels) ?? {}).map(([k, v]) => [k, String(v ?? '')]).sort(([x], [y]) => x.localeCompare(y))
    return JSON.stringify([labels, expressionsOf(s)])
  }
  return canonical(a) === canonical(b)
}

/**
 * The one namespace a namespace selector names by name, or null: matchLabels
 * of the name label alone, or one In condition on it with a single value.
 */
export function namedNamespace(selector: unknown): string | null {
  const s = obj(selector)
  if (!s) return null
  const labels = Object.entries(obj(s.matchLabels) ?? {})
  const expressions = expressionsOf(s)
  if (labels.length === 1 && expressions.length === 0 && labels[0][0] === NAMESPACE_NAME_LABEL) {
    return String(labels[0][1] ?? '') || null
  }
  if (labels.length === 0 && expressions.length === 1) {
    const e = obj(expressions[0]) ?? {}
    const values = Array.isArray(e.values) ? e.values : []
    if (e.key === NAMESPACE_NAME_LABEL && e.operator === 'In' && values.length === 1) return String(values[0]) || null
  }
  return null
}
