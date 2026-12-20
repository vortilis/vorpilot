/**
 * schemaView.ts — a form drawn from a kind's schema over the form's object
 * (formDoc.ts): which fields are on screen, which may be added, what a new one
 * starts with, the checks, where a server error goes, which empty parts the
 * object must keep. Pure functions; the editors (SchemaObjectEditor) call them.
 *
 * The schema part edits the same object as everything else: a field is on
 * screen when the object holds it, the user added it (doc.shown), or the
 * schema requires it. "Other fields" of a hand-made form are this view anchored
 * at a point of the object (a pod spec, a container) minus what the hand-made
 * sections own (Owned): a fully owned property is never shown here; a partly
 * owned object (a securityContext whose usual flags have their own section)
 * shows only its other keys, and only when it has some or the user added it.
 *
 * Paths are absolute in the object. Depth is counted from the anchor, so a
 * container deep in a CronJob gets the same room as one in a Pod.
 */
import { getAt, toFieldPath, type Path } from './objectPath'
import { hideField, isShown, showField, removeField, writeValue, type FormDoc } from './formDoc'
import { propertyNode, type ObjectNode, type ScalarNode, type SchemaNode, type SchemaSource } from './schemaModel'
import type { KeepEmpty } from './objectBuild'
import type { ValueRules, ValueType } from './valueTypes'

/** What hand-made sections own at an object: a property fully (true) or part of it. */
export type Owned = true | { readonly [name: string]: Owned }

export interface FieldRow {
  name: string
  path: Path
  node: SchemaNode
  required: boolean
  /** A partly owned object: what the hand-made sections own inside it. */
  owned?: Owned
}

/** Whether a path under an anchor (relative to it) is drawn by a hand-made section, not by Other fields. */
export function isOwnedPath(owned: Owned | undefined, relative: Path): boolean {
  let node: Owned | undefined = owned
  for (const segment of relative) {
    if (node === true) return true
    if (node === undefined || typeof segment !== 'string') return false
    node = node[segment]
  }
  return node === true
}

function ownedChild(owned: Owned | undefined, name: string): Owned | undefined {
  if (owned === undefined || owned === true) return owned
  return owned[name]
}

function isObjectValue(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

/** Whether a partly owned object holds a key its owners do not. */
function hasUnownedKeys(value: unknown, owned: Owned): boolean {
  if (!isObjectValue(value) || owned === true) return false
  return Object.keys(value).some(key => owned[key] !== true && (owned[key] === undefined || hasUnownedKeys(value[key], owned[key])))
}

/** The value type of a scalar node, and its rules. */
export function scalarType(node: ScalarNode): { type: ValueType; rules: ValueRules } {
  return { type: node.type, rules: { min: node.min, max: node.max, options: node.enum } }
}

// ─── the initial object ──────────────────────────────────────────────────────

/** A required scalar's start: its default, false for a boolean; none otherwise. */
function scalarStart(node: ScalarNode, required: boolean): unknown {
  if (node.default !== undefined) {
    if (node.type === 'boolean') return node.default === 'true'
    if (node.type === 'integer' || node.type === 'number') return Number(node.default)
    return node.default
  }
  return required && node.type === 'boolean' ? false : undefined
}

/** What a property starts with when it is shown: undefined for a scalar with no default. */
export function startValue(source: SchemaSource, node: SchemaNode, required: boolean): unknown {
  switch (node.kind) {
    case 'scalar':
      return scalarStart(node, required)
    case 'object':
      return initialObject(source, node)
    case 'array':
    case 'list':
      return []
    case 'map':
      return required ? {} : undefined
    case 'free':
      // A placeholder shows in YAML where the value goes.
      return required ? (node.shape === 'array' ? [] : node.shape === 'object' ? {} : '') : undefined
  }
}

/** An object with its required properties, down the tree. extra: optional ones to start with too. */
export function initialObject(source: SchemaSource, node: ObjectNode, extra: readonly string[] = []): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const name of node.properties) {
    const required = node.required.includes(name)
    if (!required && !extra.includes(name)) continue
    const value = startValue(source, propertyNode(source, node, name), required)
    if (value !== undefined) out[name] = value
  }
  return out
}

// ─── what is on screen ───────────────────────────────────────────────────────

/** The fields of an object node on screen, in schema order. */
export function rowsOf(
  source: SchemaSource, node: ObjectNode, doc: FormDoc, path: Path, owned?: Owned,
): FieldRow[] {
  const rows: FieldRow[] = []
  for (const name of node.properties) {
    const own = ownedChild(owned, name)
    if (own === true) continue
    const at = [...path, name]
    const required = node.required.includes(name)
    const value = getAt(doc.object, at)
    if (own) {
      // Partly owned: only when it holds something of its own, or was added here.
      if (!hasUnownedKeys(value, own) && !isShown(doc, at)) continue
    } else if (value === undefined && !required && !isShown(doc, at)) {
      continue
    }
    rows.push({ name, path: at, node: propertyNode(source, node, name), required, owned: own })
  }
  return rows
}

/** Optional properties the user may add: not on screen, not owned, editable. */
export function addableOf(source: SchemaSource, node: ObjectNode, doc: FormDoc, path: Path, owned?: Owned): string[] {
  const onScreen = new Set(rowsOf(source, node, doc, path, owned).map(row => row.name))
  return node.properties.filter(name =>
    !onScreen.has(name) && ownedChild(owned, name) !== true && propertyNode(source, node, name).kind !== 'free')
}

/** Shows an optional property with its start value (an object with its required fields, an enum's default). */
export function addProperty(source: SchemaSource, node: ObjectNode, doc: FormDoc, path: Path, name: string): void {
  const at = [...path, name]
  const child = propertyNode(source, node, name)
  const required = node.required.includes(name)
  showField(doc, at)
  if (getAt(doc.object, at) !== undefined) return
  const start = child.kind === 'object' ? initialObject(source, child) : startValue(source, child, required)
  if (start !== undefined) writeValue(doc, at, start)
}

/**
 * Removes a property from the form. A partly owned object keeps what its
 * owners set: only its other keys go, and the object itself only when nothing
 * is left in it.
 */
export function removeProperty(doc: FormDoc, path: Path, owned?: Owned): void {
  const value = getAt(doc.object, path)
  if (owned && owned !== true && isObjectValue(value)) {
    for (const key of Object.keys(value)) {
      const own = owned[key]
      if (own === true) continue
      if (own) removeProperty(doc, [...path, key], own)
      else removeField(doc, [...path, key])
    }
    hideField(doc, path)
    if (Object.keys(value).length === 0) removeField(doc, path)
    return
  }
  removeField(doc, path)
}

// ─── walking the fields on screen ────────────────────────────────────────────

interface Visit {
  row: FieldRow
  fieldPath: string
}

/** Every field on screen under an object node, depth first; elements of lists of objects included. */
function walk(
  source: SchemaSource, node: ObjectNode, doc: FormDoc, path: Path, owned: Owned | undefined, visit: (v: Visit) => void,
): void {
  for (const row of rowsOf(source, node, doc, path, owned)) {
    visit({ row, fieldPath: toFieldPath(row.path) })
    if (row.node.kind === 'object') {
      walk(source, row.node, doc, row.path, row.owned, visit)
    } else if (row.node.kind === 'array') {
      const list = getAt(doc.object, row.path)
      if (!Array.isArray(list)) continue
      list.forEach((_, index) => {
        const element = [...row.path, index]
        visit({ row: { ...row, path: element }, fieldPath: toFieldPath(element) })
        if (row.node.kind === 'array') walk(source, row.node.item, doc, element, undefined, visit)
      })
    }
  }
}

/** The field paths on screen: where a server error can land. */
export function pathsOnScreen(source: SchemaSource, node: ObjectNode, doc: FormDoc, path: Path, owned?: Owned): string[] {
  const paths: string[] = []
  walk(source, node, doc, path, owned, v => paths.push(v.fieldPath))
  return paths
}

/** Required scalars on screen with no value and no text being typed: "Required", by field path. */
export function requiredErrors(source: SchemaSource, node: ObjectNode, doc: FormDoc, path: Path, owned?: Owned): Record<string, string> {
  const errors: Record<string, string> = {}
  walk(source, node, doc, path, owned, ({ row, fieldPath }) => {
    if (row.node.kind !== 'scalar' || !row.required) return
    if (getAt(doc.object, row.path) === undefined) errors[fieldPath] = 'Required'
  })
  return errors
}

/** Required fields the form cannot edit: set in YAML. */
export function freeRequiredPaths(source: SchemaSource, node: ObjectNode, doc: FormDoc, path: Path, owned?: Owned): string[] {
  const paths: string[] = []
  walk(source, node, doc, path, owned, ({ row, fieldPath }) => {
    if (row.node.kind === 'free' && row.required) paths.push(fieldPath)
  })
  return paths
}

/** Paths of password fields on screen: masked in the preview. */
export function secretPaths(source: SchemaSource, node: ObjectNode, doc: FormDoc, path: Path, owned?: Owned): Path[] {
  const paths: Path[] = []
  walk(source, node, doc, path, owned, ({ row }) => {
    if (row.node.kind === 'scalar' && row.node.secret) paths.push(row.path)
  })
  return paths
}

// ─── navigating the schema ───────────────────────────────────────────────────

/**
 * The node at path under an object node (a property name steps into an
 * object, an index into a list's element), or null. The node found is
 * re-based to depth 0: an anchor deep in the object gets full depth below it.
 */
export function nodeAt(source: SchemaSource, root: ObjectNode, path: Path): SchemaNode | null {
  let node: SchemaNode = root
  for (const segment of path) {
    if (typeof segment === 'number') {
      if (node.kind !== 'array') return null
      node = node.item
    } else {
      if (node.kind !== 'object' || !node.properties.includes(segment)) return null
      node = propertyNode(source, node, segment)
    }
  }
  return node.kind === 'object' ? { ...node, depth: 0 } : node
}

/**
 * The empty objects and lists the schema requires (selector: {}, containers:
 * []), and placeholders of required fields the form cannot edit: kept when the
 * object is pruned. path is relative to root's object.
 */
export function schemaKeep(source: SchemaSource, root: ObjectNode): KeepEmpty {
  return path => {
    let parent: SchemaNode = root
    for (let i = 0; i < path.length; i++) {
      const segment = path[i]
      const last = i === path.length - 1
      if (typeof segment === 'number') {
        if (parent.kind !== 'array') return false
        parent = parent.item
        continue
      }
      if (parent.kind !== 'object' || !parent.properties.includes(segment)) return false
      if (last) return parent.required.includes(segment)
      parent = propertyNode(source, parent, segment)
    }
    return false
  }
}
