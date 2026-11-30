/**
 * schemaValues.ts — the values of a form built from a schema: a tree that mirrors the object, its initial state, the edits, the object
 * it builds, the checks done before the dry-run, and where a server error goes.
 * Pure functions over plain objects; the dialog keeps the tree reactive.
 *
 * An object value holds only the fields on screen: its required ones from the
 * start, the optional ones the user added. Building leaves out empty optional
 * values (the server applies its defaults) but always writes a required object
 * ({} at least), a required list ([] at least), and a placeholder for a
 * required node the form cannot edit, so Open in YAML shows where it goes.
 *
 * Paths use the field-path syntax the API server reports causes in
 * ("spec.template.spec.containers[0].image"); a map key in a cause
 * ("spec.nodeSelector[foo]") lands on the map.
 */
import { MASK, pathsEqualOrPrefix } from './buildManifest'
import type { FormField, KeyValue } from './fieldModel'
import {
  propertyNode,
  type ArrayNode, type FreeShape, type ListNode, type MapNode, type ObjectNode, type ScalarNode, type ScalarType,
  type SchemaNode, type SchemaSource,
} from './schemaModel'

export interface ScalarValue { kind: 'scalar'; text: string }
export interface MapValue { kind: 'map'; rows: KeyValue[] }
export interface ListValue { kind: 'list'; items: string[] }
export interface ObjectValue { kind: 'object'; fields: Record<string, TreeValue> }
export interface ArrayValue { kind: 'array'; items: ObjectValue[] }
export interface FreeValue { kind: 'free' }

export type TreeValue = ScalarValue | MapValue | ListValue | ObjectValue | ArrayValue | FreeValue

/** Errors by field path. */
export type TreeErrors = Record<string, string>

export const childPath = (parent: string, name: string): string => (parent ? `${parent}.${name}` : name)
export const itemPath = (parent: string, index: number): string => `${parent}[${index}]`

/**
 * The value a node starts with. A required boolean starts as false (unset is
 * not an answer); other scalars start with their default or empty.
 */
export function initialValue(source: SchemaSource, node: SchemaNode, required: boolean): TreeValue {
  switch (node.kind) {
    case 'scalar':
      return { kind: 'scalar', text: node.default ?? (node.type === 'boolean' && required ? 'false' : '') }
    case 'map':
      return { kind: 'map', rows: [] }
    case 'list':
      return { kind: 'list', items: [] }
    case 'array':
      return { kind: 'array', items: [] }
    case 'free':
      return { kind: 'free' }
    case 'object':
      return initialObject(source, node)
  }
}

function initialObject(source: SchemaSource, node: ObjectNode, extra: string[] = []): ObjectValue {
  const fields: Record<string, TreeValue> = {}
  for (const name of node.properties) {
    const required = node.required.includes(name)
    if (required || extra.includes(name)) fields[name] = initialValue(source, propertyNode(source, node, name), required)
  }
  return { kind: 'object', fields }
}

/** The root starts with its required fields and spec, which is always shown. */
export function initialRoot(source: SchemaSource, root: ObjectNode): ObjectValue {
  return initialObject(source, root, ['spec'])
}

/** Optional properties of an object the user may add: not shown yet, editable by the form. */
export function addableFields(source: SchemaSource, node: ObjectNode, value: ObjectValue): string[] {
  return node.properties.filter(name => !(name in value.fields) && propertyNode(source, node, name).kind !== 'free')
}

export function addField(source: SchemaSource, node: ObjectNode, value: ObjectValue, name: string): void {
  if (name in value.fields || !node.properties.includes(name)) return
  value.fields[name] = initialValue(source, propertyNode(source, node, name), node.required.includes(name))
}

/** Removes an optional field; required ones stay. */
export function removeField(node: ObjectNode, value: ObjectValue, name: string): void {
  if (!node.required.includes(name)) delete value.fields[name]
}

export function addItem(source: SchemaSource, node: ArrayNode, value: ArrayValue): void {
  value.items.push(initialObject(source, node.item))
}

export function removeItem(value: ArrayValue, index: number): void {
  value.items.splice(index, 1)
}

/**
 * Drops the errors at path and at its parents: an edit inside an object
 * answers the error shown on it ("Required value" on spec.template lands on
 * the template header, then the user adds what was missing).
 */
export function clearErrorsAbove(errors: TreeErrors, path: string): TreeErrors {
  const kept: TreeErrors = {}
  for (const [key, message] of Object.entries(errors)) {
    if (!pathsEqualOrPrefix(key, path)) kept[key] = message
  }
  return kept
}

/** Drops the errors at path and under it (a removed field, a list whose indexes shifted). */
export function clearErrorsUnder(errors: TreeErrors, path: string): TreeErrors {
  const kept: TreeErrors = {}
  for (const [key, message] of Object.entries(errors)) {
    if (!pathsEqualOrPrefix(path, key)) kept[key] = message
  }
  return kept
}

// ─── drawing a leaf ─────────────────────────────────────────────────────────

const PLACEHOLDERS: Partial<Record<ScalarType, string>> = {
  intOrString: '8080 or http',
  quantity: '500m, 1Gi',
  integer: '0',
}

/**
 * The stage 1 field that draws a scalar, map or list node (FormFieldInput).
 * A boolean is a select of three states — unset, true, false — so an optional
 * one is written only when chosen; an enum keeps an empty choice until one is
 * picked.
 */
export function formFieldFor(name: string, node: ScalarNode | MapNode | ListNode, required: boolean, path: string): FormField {
  const base = { key: path, label: name, path, required, hint: node.description }
  if (node.kind === 'map') return { ...base, kind: 'keyValue' }
  if (node.kind === 'list') return { ...base, kind: 'stringList', placeholder: PLACEHOLDERS[node.itemType] }
  const empty = { '': required ? 'Choose…' : 'Not set' }
  if (node.type === 'boolean') {
    return { ...base, kind: 'select', options: required ? ['true', 'false'] : ['', 'true', 'false'], optionLabels: empty }
  }
  if (node.enum) return { ...base, kind: 'select', options: ['', ...node.enum], optionLabels: empty }
  return {
    ...base,
    kind: node.type === 'integer' ? 'number' : 'text',
    placeholder: PLACEHOLDERS[node.type],
    secret: node.secret,
  }
}

// ─── building the object ────────────────────────────────────────────────────

const WHOLE = /^-?\d+$/

function isNumeric(text: string): boolean {
  return text !== '' && Number.isFinite(Number(text))
}

/** A scalar's text as the schema types it; text the checks refused stays text (Open in YAML). */
function coerce(type: ScalarType, text: string): unknown {
  switch (type) {
    case 'integer':
    case 'intOrString':
      return WHOLE.test(text) ? Number(text) : text
    case 'number':
      return isNumeric(text) ? Number(text) : text
    case 'boolean':
      return text === 'true' ? true : text === 'false' ? false : text
    default:
      return text
  }
}

function placeholder(shape: FreeShape): unknown {
  return shape === 'array' ? [] : shape === 'object' ? {} : ''
}

/**
 * One node's part of the object; undefined leaves it out. mask: the preview's
 * copy, with password values replaced by MASK.
 */
export function buildValue(
  source: SchemaSource, node: SchemaNode, value: TreeValue, required: boolean, mask: boolean,
): unknown {
  if (node.kind === 'free') return required ? placeholder(node.shape) : undefined
  if (node.kind === 'scalar' && value.kind === 'scalar') {
    const text = value.text.trim()
    if (text === '') return undefined
    return mask && node.secret ? MASK : coerce(node.type, text)
  }
  if (node.kind === 'map' && value.kind === 'map') {
    const map: Record<string, unknown> = {}
    for (const row of value.rows) {
      if (row.key.trim()) map[row.key.trim()] = coerce(node.valueType, row.value.trim())
    }
    return Object.keys(map).length > 0 ? map : required ? {} : undefined
  }
  if (node.kind === 'list' && value.kind === 'list') {
    const items = value.items.map(item => item.trim()).filter(Boolean).map(item => coerce(node.itemType, item))
    return items.length > 0 ? items : required ? [] : undefined
  }
  if (node.kind === 'array' && value.kind === 'array') {
    // Each element the user added is written, empty or not.
    const items = value.items.map(item => buildObject(source, node.item, item, mask) ?? {})
    return items.length > 0 ? items : required ? [] : undefined
  }
  if (node.kind === 'object' && value.kind === 'object') {
    return buildObject(source, node, value, mask) ?? (required ? {} : undefined)
  }
  return undefined
}

/** The object of an object value; undefined when nothing in it was set. */
export function buildObject(
  source: SchemaSource, node: ObjectNode, value: ObjectValue, mask: boolean,
): Record<string, unknown> | undefined {
  const out: Record<string, unknown> = {}
  for (const name of node.properties) {
    const child = value.fields[name]
    if (!child) continue
    const built = buildValue(source, propertyNode(source, node, name), child, node.required.includes(name), mask)
    if (built !== undefined) out[name] = built
  }
  return Object.keys(out).length > 0 ? out : undefined
}

// ─── checks before the dry-run ──────────────────────────────────────────────

function boundsError(node: ScalarNode, n: number): string | null {
  if (node.min !== undefined && n < node.min) return `Must be at least ${node.min}`
  if (node.max !== undefined && n > node.max) return `Must be at most ${node.max}`
  return null
}

/** What is wrong with a scalar's text, by the schema; null when nothing. */
export function scalarError(node: ScalarNode, text: string, required: boolean): string | null {
  const t = text.trim()
  if (t === '') return required ? 'Required' : null
  switch (node.type) {
    case 'integer':
      return WHOLE.test(t) ? boundsError(node, Number(t)) : 'Must be a whole number'
    case 'number':
      return isNumeric(t) ? boundsError(node, Number(t)) : 'Must be a number'
    case 'boolean':
      return t === 'true' || t === 'false' ? null : 'Must be true or false'
    default:
      return node.enum && !node.enum.includes(t) ? `Must be one of: ${node.enum.join(', ')}` : null
  }
}

/** An element's error for a map or list of a typed scalar. */
function elementError(type: ScalarType, text: string): string | null {
  return scalarError({ kind: 'scalar', type }, text, false)
}

function mapError(type: ScalarType, rows: KeyValue[]): string | null {
  const keys = rows.map(row => row.key.trim()).filter(Boolean)
  if (new Set(keys).size !== keys.length) return 'Keys must be unique'
  for (const row of rows) {
    // A key with no value would be written as "" — wrong for a map of numbers or booleans.
    const error = row.key.trim() ? scalarError({ kind: 'scalar', type }, row.value, type !== 'string') : null
    if (error) return `${row.key.trim()}: ${error.toLowerCase()}`
  }
  return null
}

function listError(type: ScalarType, items: string[]): string | null {
  for (const item of items) {
    const error = elementError(type, item)
    if (error) return `${item.trim()}: ${error.toLowerCase()}`
  }
  return null
}

/** The checks of the whole tree, by path; the server does the kind-specific rest. */
export function validateTree(source: SchemaSource, node: ObjectNode, value: ObjectValue, path = ''): TreeErrors {
  const errors: TreeErrors = {}
  for (const name of node.properties) {
    const child = value.fields[name]
    if (!child) continue
    const childNode = propertyNode(source, node, name)
    const at = childPath(path, name)
    const required = node.required.includes(name)
    let error: string | null = null
    if (childNode.kind === 'scalar' && child.kind === 'scalar') error = scalarError(childNode, child.text, required)
    else if (childNode.kind === 'map' && child.kind === 'map') error = mapError(childNode.valueType, child.rows)
    else if (childNode.kind === 'list' && child.kind === 'list') error = listError(childNode.itemType, child.items)
    else if (childNode.kind === 'object' && child.kind === 'object') Object.assign(errors, validateTree(source, childNode, child, at))
    else if (childNode.kind === 'array' && child.kind === 'array') {
      child.items.forEach((item, index) => Object.assign(errors, validateTree(source, childNode.item, item, itemPath(at, index))))
    }
    if (error) errors[at] = error
  }
  return errors
}

// ─── where things are ───────────────────────────────────────────────────────

/** The paths of everything on screen: objects, lists, their elements, leaves. */
export function treePaths(source: SchemaSource, node: ObjectNode, value: ObjectValue, path = ''): string[] {
  const paths: string[] = []
  for (const name of node.properties) {
    const child = value.fields[name]
    if (!child) continue
    const childNode = propertyNode(source, node, name)
    const at = childPath(path, name)
    paths.push(at)
    if (childNode.kind === 'object' && child.kind === 'object') paths.push(...treePaths(source, childNode, child, at))
    else if (childNode.kind === 'array' && child.kind === 'array') {
      child.items.forEach((item, index) => {
        const elementPath = itemPath(at, index)
        paths.push(elementPath, ...treePaths(source, childNode.item, item, elementPath))
      })
    }
  }
  return paths
}

/**
 * The node a server cause belongs to: the path on screen that is the longest
 * prefix of the cause's path. The error of an object itself ("Required value"
 * on spec.selector) lands on that object's header. null: not on screen.
 */
export function pathForCause(paths: string[], causePath: string): string | null {
  const normalized = causePath.replace(/^\./, '')
  if (!normalized) return null
  let best: string | null = null
  for (const path of paths) {
    if (pathsEqualOrPrefix(path, normalized) && (!best || path.length > best.length)) best = path
  }
  return best
}

/** Required nodes the form cannot edit, by path: they are set in YAML. */
export function freeRequiredPaths(source: SchemaSource, node: ObjectNode, value: ObjectValue, path = ''): string[] {
  const paths: string[] = []
  for (const name of node.properties) {
    const child = value.fields[name]
    if (!child) continue
    const childNode = propertyNode(source, node, name)
    const at = childPath(path, name)
    if (childNode.kind === 'free' && node.required.includes(name)) paths.push(at)
    else if (childNode.kind === 'object' && child.kind === 'object') paths.push(...freeRequiredPaths(source, childNode, child, at))
    else if (childNode.kind === 'array' && child.kind === 'array') {
      child.items.forEach((item, index) => paths.push(...freeRequiredPaths(source, childNode.item, item, itemPath(at, index))))
    }
  }
  return paths
}
