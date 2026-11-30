/**
 * buildManifest.ts — a create form's values → the object and its YAML, the
 * checks done before the server's dry-run, and the matching of server field
 * errors to form fields.
 *
 * Empty optional values are left out of the object, so the server applies its
 * own defaults. YAML goes through stringifyManifest (YAML 1.1, as Scout reads
 * it), so a value like "yes" or "0644" stays a string. The preview masks the
 * values of secret fields; the object sent to the server never does.
 */
import { stringifyManifest } from '@/lib/manifestYaml'
import {
  apiVersionOf, setPath,
  type CreateForm, type FieldValue, type FormField, type FormTarget, type FormValues, type KeyValue,
} from './fieldModel'

export const MASK = '••••'

/** A Kubernetes object name in the widest (DNS subdomain) form. */
const NAME_PATTERN = /^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$/
const MAX_NAME_LENGTH = 253
/** A DNS-1123 label: what a name must be when it also names a container or a label value. */
const LABEL_PATTERN = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/
const MAX_LABEL_LENGTH = 63

export type FieldErrors = Record<string, string>

function isEmpty(field: FormField, value: FieldValue | undefined): boolean {
  if (value === undefined) return true
  if (typeof value === 'string') return value.trim() === ''
  if (typeof value === 'boolean') return false
  if (field.kind === 'keyValue' || field.kind === 'env') return (value as KeyValue[]).every(row => row.key.trim() === '')
  return (value as string[]).every(item => item.trim() === '')
}

function numberError(field: FormField, text: string): string | null {
  if (!/^-?\d+$/.test(text.trim())) return 'Must be a whole number'
  const n = Number(text)
  if (field.min !== undefined && n < field.min) return `Must be at least ${field.min}`
  if (field.max !== undefined && n > field.max) return `Must be at most ${field.max}`
  return null
}

function nameError(name: string, asLabel: boolean): string | null {
  if (asLabel) {
    if (name.length > MAX_LABEL_LENGTH) return `At most ${MAX_LABEL_LENGTH} characters`
    if (!LABEL_PATTERN.test(name)) return 'Lowercase letters, digits and "-"; starts and ends with a letter or digit'
    return null
  }
  if (name.length > MAX_NAME_LENGTH) return `At most ${MAX_NAME_LENGTH} characters`
  if (!NAME_PATTERN.test(name)) return 'Lowercase letters, digits, "-" and "."; starts and ends with a letter or digit'
  return null
}

function fieldError(form: CreateForm, field: FormField, value: FieldValue | undefined): string | null {
  if (isEmpty(field, value)) return field.required ? 'Required' : null
  if (field.key === 'name') {
    const error = nameError(String(value).trim(), form.nameIsLabel ?? false)
    if (error) return error
  }
  if (field.kind === 'number') return numberError(field, String(value))
  if (field.kind === 'ports') {
    for (const port of (value as string[]).filter(p => p.trim() !== '')) {
      const error = numberError(field, port)
      if (error) return `Port ${port}: ${error.toLowerCase()}`
    }
  }
  if (field.kind === 'keyValue' || field.kind === 'env') {
    const keys = (value as KeyValue[]).map(row => row.key.trim()).filter(Boolean)
    if (new Set(keys).size !== keys.length) return 'Keys must be unique'
  }
  return null
}

/** The checks done before the dry-run; the server does the kind-specific rest. */
export function validateForm(form: CreateForm, values: FormValues): FieldErrors {
  const errors: FieldErrors = {}
  for (const field of form.fields) {
    const error = fieldError(form, field, values[field.key])
    if (error) errors[field.key] = error
  }
  return errors
}

/** One field's value as it goes into the object; undefined leaves it out. */
function objectValue(field: FormField, value: FieldValue | undefined, mask: boolean): unknown {
  if (isEmpty(field, value)) return undefined
  switch (field.kind) {
    case 'number': {
      // Open in YAML may carry a value the checks refused: keep the text then.
      const text = String(value).trim()
      return /^-?\d+$/.test(text) ? Number(text) : text
    }
    case 'boolean':
      return value
    case 'keyValue': {
      const map: Record<string, string> = {}
      for (const row of value as KeyValue[]) {
        if (row.key.trim()) map[row.key.trim()] = mask && field.secret ? MASK : row.value
      }
      return map
    }
    case 'env':
      return (value as KeyValue[])
        .filter(row => row.key.trim())
        .map(row => ({ name: row.key.trim(), value: row.value }))
    case 'stringList':
      return (value as string[]).filter(item => item.trim() !== '')
    case 'ports':
      return (value as string[]).filter(p => p.trim() !== '').map(p => ({ containerPort: Number(p.trim()) }))
    default:
      return String(value).trim()
  }
}

/**
 * The object the form describes. mask: the preview's copy, with the values of
 * secret fields replaced by MASK.
 */
export function buildObject(
  form: CreateForm, target: FormTarget, values: FormValues, options: { mask?: boolean } = {},
): Record<string, unknown> {
  const object: Record<string, unknown> = { apiVersion: apiVersionOf(target), kind: target.kind }
  for (const field of form.fields) {
    const value = objectValue(field, values[field.key], options.mask ?? false)
    if (value !== undefined) setPath(object, field.path, value)
  }
  for (const derived of form.derived) setPath(object, derived.path, derived.value(values))
  return object
}

/**
 * YAML of the form's object, as the server and the YAML editor read it. extra:
 * the root fields a form built from the schema adds after the metadata
 * (stage 2, schemaValues.buildObject).
 */
export function buildManifest(
  form: CreateForm, target: FormTarget, values: FormValues,
  options: { mask?: boolean; extra?: Record<string, unknown> } = {},
): string {
  return stringifyManifest({ ...buildObject(form, target, values, options), ...options.extra })
}

/**
 * Whether prefix is path or one of its parents, in field-path syntax: a map key
 * ("spec.nodeSelector[foo]") and an index both continue a path.
 */
export function pathsEqualOrPrefix(prefix: string, path: string): boolean {
  if (path === prefix) return true
  return path.startsWith(prefix) && (path[prefix.length] === '.' || path[prefix.length] === '[')
}

/**
 * The form field a server cause belongs to: the one whose path is the longest
 * prefix of the cause's path ("spec.containers[0].ports[0].containerPort" →
 * the ports field). A derived value's path counts for the field it is made from
 * (a container name refused → the Name field). null: no field holds it — shown
 * with the general errors.
 */
export function fieldForCause(form: CreateForm, causePath: string): string | null {
  if (!causePath) return null
  // The server sometimes reports a field-path with a leading dot.
  const normalized = causePath.replace(/^\./, '')
  const candidates = [
    ...form.fields.map(field => ({ path: field.path, key: field.key })),
    ...form.derived.flatMap(derived => (derived.source ? [{ path: derived.path, key: derived.source }] : [])),
  ]
  let best: { path: string; key: string } | null = null
  for (const candidate of candidates) {
    if (pathsEqualOrPrefix(candidate.path, normalized) && (!best || candidate.path.length > best.path.length)) best = candidate
  }
  return best?.key ?? null
}
