/**
 * fieldModel.ts — the model of a create form.
 *
 * A form is data: a list of fields, each with the path its value takes in the
 * object, plus a few values derived from others (a container named after the
 * object, a selector from its name). One renderer draws every form; the curated
 * forms are written by hand (curatedForms.ts), and stage 2 will build the same
 * model from the cluster's OpenAPI schema.
 *
 * Paths use the Kubernetes field-path syntax the API server reports errors in
 * ("spec.template.spec.containers[0].image"), so a server-side validation cause
 * finds its field by path (buildManifest.ts → fieldForCause).
 */

/** What the user edits, and how its value is turned into the object. */
export type FieldKind =
  | 'text'        // string
  | 'multiline'   // string with newlines
  | 'number'      // integer, typed as text
  | 'select'      // one of options
  | 'boolean'
  | 'keyValue'    // map of strings (labels, ConfigMap data, Secret data)
  | 'stringList'  // list of strings (command, args)
  | 'ports'       // list of container port numbers → [{ containerPort }]
  | 'env'         // name/value pairs → [{ name, value }]

export interface KeyValue {
  key: string
  value: string
}

/** The editable value of one field. */
export type FieldValue = string | boolean | KeyValue[] | string[]

export interface FormField {
  /** Unique within the form; the key of its value. */
  key: string
  label: string
  kind: FieldKind
  /** Where the value goes in the object (Kubernetes field-path syntax). */
  path: string
  required?: boolean
  /** Initial value; number fields keep it as text. */
  initial?: FieldValue
  placeholder?: string
  hint?: string
  /** select: the allowed values. */
  options?: string[]
  /** select: what an option shows instead of its value ('' → "Not set"). */
  optionLabels?: Record<string, string>
  /** number: inclusive bounds. */
  min?: number
  max?: number
  /** keyValue: values are multi-line (ConfigMap / Secret data). */
  multilineValues?: boolean
  /** keyValue / text: values are secret — masked in the preview, never logged; text is typed hidden. */
  secret?: boolean
}

/** The object's type as discovery names it. */
export interface FormTarget {
  group: string
  version: string
  kind: string
  namespaced: boolean
}

export type FormValues = Record<string, FieldValue>

/** A value set from others, written after the fields (container name, selector). */
export interface DerivedValue {
  path: string
  value: (values: FormValues) => unknown
  /** The field it is made from: a server error on this path is shown there. */
  source?: string
}

export interface CreateForm {
  /** True for the hand-written forms; false for the short one any kind gets. */
  curated: boolean
  fields: FormField[]
  derived: DerivedValue[]
  /**
   * The name also becomes a container name or a label value, so it must be a
   * DNS-1123 label (no dots, at most 63 characters), not just a subdomain.
   */
  nameIsLabel?: boolean
}

/** apiVersion of a target: "v1" for core, "group/version" otherwise. */
export function apiVersionOf(target: FormTarget): string {
  return target.group ? `${target.group}/${target.version}` : target.version
}

type PathSegment = string | number

/** "spec.containers[0].image" → ['spec', 'containers', 0, 'image']. */
export function parsePath(path: string): PathSegment[] {
  const segments: PathSegment[] = []
  for (const part of path.split('.')) {
    const match = /^([^[\]]+)((?:\[\d+])*)$/.exec(part)
    if (!match) throw new Error(`Invalid field path: ${path}`)
    segments.push(match[1])
    for (const index of match[2].matchAll(/\[(\d+)]/g)) segments.push(Number(index[1]))
  }
  return segments
}

/** Writes value at path, creating the objects and arrays on the way. */
export function setPath(target: Record<string, unknown>, path: string, value: unknown): void {
  const segments = parsePath(path)
  let node: Record<string | number, unknown> = target
  segments.forEach((segment, i) => {
    if (i === segments.length - 1) {
      node[segment] = value
      return
    }
    const next = segments[i + 1]
    if (node[segment] === undefined) node[segment] = typeof next === 'number' ? [] : {}
    node = node[segment] as Record<string | number, unknown>
  })
}

/** The initial values of a form. */
export function initialValues(form: CreateForm): FormValues {
  const values: FormValues = {}
  for (const field of form.fields) values[field.key] = cloneInitial(field)
  return values
}

function cloneInitial(field: FormField): FieldValue {
  const initial = field.initial
  if (Array.isArray(initial)) return initial.map(item => (typeof item === 'string' ? item : { ...item })) as FieldValue
  if (initial !== undefined) return initial
  switch (field.kind) {
    case 'boolean':
      return false
    case 'keyValue':
    case 'env':
      return []
    case 'stringList':
    case 'ports':
      return []
    default:
      return ''
  }
}
