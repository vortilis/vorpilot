/**
 * formDoc.ts — the state of a create form whose value is the Kubernetes object
 * itself, and the edits on it. Pure functions over a FormDoc; the create page
 * makes the doc reactive and keeps it for as long as it is open.
 *
 * The object is the one source of truth: every field — hand-made or drawn from
 * the schema — reads and writes it by path. Beside it, keyed by stable key
 * (itemIds.ts) so it follows list elements:
 *   - drafts: what the user typed. A valid text is in the object too; a text
 *     that is not valid yet stays only here, with its error, so the object
 *     never holds "replicas: 3x". Map fields keep their rows here (order,
 *     an empty row being typed, duplicate keys), lists their items.
 *   - shown: optional fields the user added that have no value yet.
 * And by field-path text, errors: the server's answer and the checks.
 *
 * A field with no draft shows what the object holds, so a value set from
 * elsewhere (a container named after the object) shows until the user types.
 */
import { getAt, setAt, deleteAt, toFieldPath, fieldPathCovers, type Path } from './objectPath'
import { stableKey, resolveStableKey, isKeyUnder } from './itemIds'
import { parseText, formatValue, type ValueRules, type ValueType } from './valueTypes'

export interface Row {
  id: number
  key: string
  value: string
}

export type Draft =
  | { kind: 'text'; text: string; error: string | null }
  | { kind: 'rows'; rows: Row[]; error: string | null }
  | { kind: 'items'; items: string[]; error: string | null }

export interface FormDoc {
  object: Record<string, unknown>
  drafts: Map<string, Draft>
  shown: Set<string>
  /** Errors by field path ("spec.replicas"): the server's and the checks'. */
  errors: Record<string, string>
}

export function createDoc(object: Record<string, unknown>): FormDoc {
  return { object, drafts: new Map(), shown: new Set(), errors: {} }
}

let rowCounter = 0
/** A new row id, for a row added in a map editor. */
export function nextRowId(): number {
  return ++rowCounter
}

// ─── errors ──────────────────────────────────────────────────────────────────

/** An edit at path answers the errors on it and on the objects holding it. */
export function clearErrorsAt(doc: FormDoc, path: Path): void {
  const at = toFieldPath(path)
  for (const key of Object.keys(doc.errors)) {
    if (fieldPathCovers(key, at)) delete doc.errors[key]
  }
}

/** Drops the errors at path and under it (a removed field, a list whose indexes shifted). */
export function clearErrorsUnder(doc: FormDoc, path: Path): void {
  const at = toFieldPath(path)
  for (const key of Object.keys(doc.errors)) {
    if (fieldPathCovers(at, key)) delete doc.errors[key]
  }
}

/** Whether the user typed into the field at path (it no longer follows a value set from elsewhere). */
export function hasDraft(doc: FormDoc, path: Path): boolean {
  return doc.drafts.has(stableKey(doc.object, path))
}

/** The error a field shows: the server's or a check's, else what is wrong with its input. */
export function fieldError(doc: FormDoc, path: Path): string | undefined {
  return doc.errors[toFieldPath(path)] ?? doc.drafts.get(stableKey(doc.object, path))?.error ?? undefined
}

// ─── scalars ─────────────────────────────────────────────────────────────────

/** The text a scalar field shows. */
export function readText(doc: FormDoc, path: Path, type: ValueType): string {
  const draft = doc.drafts.get(stableKey(doc.object, path))
  if (draft?.kind === 'text') return draft.text
  return formatValue(type, getAt(doc.object, path))
}

/**
 * What the user typed into a scalar field: kept as the draft; its value goes
 * into the object when valid, empty text removes it, invalid text leaves the
 * path empty until it is fixed.
 */
export function writeText(doc: FormDoc, path: Path, type: ValueType, text: string, rules: ValueRules = {}): void {
  const parsed = parseText(type, text, rules)
  doc.drafts.set(stableKey(doc.object, path), { kind: 'text', text, error: parsed.ok ? null : parsed.error })
  if (parsed.ok && parsed.value !== undefined) setAt(doc.object, path, parsed.value)
  else deleteAt(doc.object, path)
  clearErrorsAt(doc, path)
}

/** A value set by a choice or a toggle; undefined removes it. The draft at path goes. */
export function writeValue(doc: FormDoc, path: Path, value: unknown): void {
  doc.drafts.delete(stableKey(doc.object, path))
  if (value === undefined) deleteAt(doc.object, path)
  else setAt(doc.object, path, value)
  clearErrorsAt(doc, path)
}

// ─── maps ────────────────────────────────────────────────────────────────────

/**
 * The rows a map field shows. Without a draft they come from the object, with
 * ids by position (negative), so they stay stable until the first edit.
 */
export function readRows(doc: FormDoc, path: Path): Row[] {
  const draft = doc.drafts.get(stableKey(doc.object, path))
  if (draft?.kind === 'rows') return draft.rows
  const map = getAt(doc.object, path)
  if (typeof map !== 'object' || map === null || Array.isArray(map)) return []
  return Object.entries(map).map(([key, value], index) => ({ id: -(index + 1), key, value: formatValue('string', value) }))
}

/** The map of a field's rows and what is wrong with them. */
export function rowsToMap(rows: Row[], valueType: ValueType = 'string'): { map: Record<string, unknown>; error: string | null } {
  const map: Record<string, unknown> = {}
  let error: string | null = null
  for (const row of rows) {
    const key = row.key.trim()
    if (!key) {
      if (row.value.trim() !== '' && !error) error = 'Every value needs a key'
      continue
    }
    if (key in map) {
      error ??= 'Keys must be unique'
      continue
    }
    if (valueType === 'string') {
      // Map values are written as typed: "" is a valid label value.
      map[key] = row.value
      continue
    }
    const parsed = parseText(valueType, row.value)
    if (!parsed.ok || parsed.value === undefined) {
      error ??= `${key}: ${parsed.ok ? 'required' : parsed.error.toLowerCase()}`
      continue
    }
    map[key] = parsed.value
  }
  return { map, error }
}

/**
 * The rows of a map field after an edit: kept as the draft; the object gets the
 * map of the valid rows (the first of duplicate keys). An empty map is removed
 * unless keepEmpty.
 */
export function writeRows(
  doc: FormDoc, path: Path, rows: Row[], options: { valueType?: ValueType; keepEmpty?: boolean } = {},
): void {
  const { map, error } = rowsToMap(rows, options.valueType)
  doc.drafts.set(stableKey(doc.object, path), { kind: 'rows', rows, error })
  if (Object.keys(map).length > 0 || options.keepEmpty) setAt(doc.object, path, map)
  else deleteAt(doc.object, path)
  clearErrorsAt(doc, path)
}

/**
 * One key of a map field set from outside the field (a level choice, a
 * switch) through its rows, so the field's draft and the object never
 * disagree: the row keeps its place, undefined removes it, and the keys in
 * drop go too (another spelling of the same mark).
 */
export function setMapKey(doc: FormDoc, path: Path, key: string, value: string | undefined, drop: readonly string[] = []): void {
  const gone = [key, ...drop]
  const rows = readRows(doc, path)
  const at = rows.findIndex(row => row.key.trim() === key)
  const next = rows.filter(row => !gone.includes(row.key.trim()))
  const place = at >= 0 ? rows.slice(0, at).filter(row => !gone.includes(row.key.trim())).length : next.length
  if (value !== undefined) next.splice(place, 0, { id: nextRowId(), key, value })
  writeRows(doc, path, next)
}

/**
 * Rows for the keys of a map that have no field of their own (resources other
 * than cpu and memory): the reserved keys are edited elsewhere and left alone.
 * The rows' draft is kept at the map's path plus "*".
 */
export function readExtraRows(doc: FormDoc, mapPath: Path, reserved: readonly string[]): Row[] {
  const draft = doc.drafts.get(stableKey(doc.object, [...mapPath, '*']))
  if (draft?.kind === 'rows') return draft.rows
  const map = getAt(doc.object, mapPath)
  if (typeof map !== 'object' || map === null || Array.isArray(map)) return []
  return Object.entries(map)
    .filter(([key]) => !reserved.includes(key))
    .map(([key, value], index) => ({ id: -(index + 1), key, value: formatValue('string', value) }))
}

export function writeExtraRows(
  doc: FormDoc, mapPath: Path, rows: Row[], valueType: ValueType, reserved: readonly string[],
): void {
  const { map, error } = rowsToMap(rows.filter(row => !reserved.includes(row.key.trim())), valueType)
  const clash = rows.find(row => reserved.includes(row.key.trim()))
  doc.drafts.set(stableKey(doc.object, [...mapPath, '*']), {
    kind: 'rows', rows, error: error ?? (clash ? `${clash.key.trim()} has its own field` : null),
  })
  const current = getAt(doc.object, mapPath)
  const kept: Record<string, unknown> = {}
  if (typeof current === 'object' && current !== null && !Array.isArray(current)) {
    for (const [key, value] of Object.entries(current)) if (reserved.includes(key)) kept[key] = value
  }
  const next = { ...kept, ...map }
  if (Object.keys(next).length > 0) setAt(doc.object, mapPath, next)
  else deleteAt(doc.object, mapPath)
  // The rows' own error (at "*") and the map's and its parents'.
  clearErrorsAt(doc, [...mapPath, '*'])
}

/**
 * Rows written as a list of {name, value} objects (a probe's HTTP headers),
 * where a name may repeat. Without a draft they come from the list.
 */
export function readPairs(doc: FormDoc, path: Path): Row[] {
  const draft = doc.drafts.get(stableKey(doc.object, path))
  if (draft?.kind === 'rows') return draft.rows
  const list = getAt(doc.object, path)
  if (!Array.isArray(list)) return []
  return list.map((item, index) => ({
    id: -(index + 1),
    key: formatValue('string', (item as Record<string, unknown>)?.name),
    value: formatValue('string', (item as Record<string, unknown>)?.value),
  }))
}

export function writePairs(doc: FormDoc, path: Path, rows: Row[]): void {
  const pairs = rows.filter(row => row.key.trim()).map(row => ({ name: row.key.trim(), value: row.value }))
  const orphan = rows.some(row => !row.key.trim() && row.value.trim() !== '')
  doc.drafts.set(stableKey(doc.object, path), { kind: 'rows', rows, error: orphan ? 'Every value needs a name' : null })
  if (pairs.length > 0) setAt(doc.object, path, pairs)
  else deleteAt(doc.object, path)
  clearErrorsAt(doc, path)
}

// ─── scalar lists ────────────────────────────────────────────────────────────

export function readItems(doc: FormDoc, path: Path, type: ValueType): string[] {
  const draft = doc.drafts.get(stableKey(doc.object, path))
  if (draft?.kind === 'items') return draft.items
  const list = getAt(doc.object, path)
  return Array.isArray(list) ? list.map(item => formatValue(type, item)) : []
}

/** The items of a list field after an edit; empty items are left out of the object. */
export function writeItems(
  doc: FormDoc, path: Path, items: string[], type: ValueType, options: { keepEmpty?: boolean } = {},
): void {
  const values: unknown[] = []
  let error: string | null = null
  for (const item of items) {
    const parsed = parseText(type, item)
    if (!parsed.ok) {
      error ??= `${item.trim()}: ${parsed.error.toLowerCase()}`
      continue
    }
    if (parsed.value !== undefined) values.push(parsed.value)
  }
  doc.drafts.set(stableKey(doc.object, path), { kind: 'items', items, error })
  if (values.length > 0 || options.keepEmpty) setAt(doc.object, path, values)
  else deleteAt(doc.object, path)
  clearErrorsAt(doc, path)
}

// ─── structure ───────────────────────────────────────────────────────────────

/** Drops the drafts and shown marks at path and under it. */
export function dropStateUnder(doc: FormDoc, path: Path): void {
  const key = stableKey(doc.object, path)
  for (const draftKey of [...doc.drafts.keys()]) if (isKeyUnder(key, draftKey)) doc.drafts.delete(draftKey)
  for (const shownKey of [...doc.shown]) if (isKeyUnder(key, shownKey)) doc.shown.delete(shownKey)
}

/** Shows an optional field that has no value yet. */
export function showField(doc: FormDoc, path: Path): void {
  doc.shown.add(stableKey(doc.object, path))
}

/** Takes back the mark of an added field (its value, if any, stays). */
export function hideField(doc: FormDoc, path: Path): void {
  doc.shown.delete(stableKey(doc.object, path))
}

export function isShown(doc: FormDoc, path: Path): boolean {
  return doc.shown.has(stableKey(doc.object, path))
}

/** Removes a field: its value, its drafts and marks, its errors. */
export function removeField(doc: FormDoc, path: Path): void {
  dropStateUnder(doc, path)
  deleteAt(doc.object, path)
  clearErrorsUnder(doc, path)
}

/** Appends an element to a list (created when missing); returns its index. */
export function addElement(doc: FormDoc, listPath: Path, element: unknown): number {
  let list = getAt(doc.object, listPath)
  if (!Array.isArray(list)) {
    setAt(doc.object, listPath, [])
    list = getAt(doc.object, listPath)
  }
  ;(list as unknown[]).push(element)
  clearErrorsAt(doc, listPath)
  return (list as unknown[]).length - 1
}

/**
 * Removes the element at index. Indexes after it shift, so every error under
 * the list goes; the element's own drafts go with it, the others stay (keyed by
 * their elements' ids). An emptied list is removed unless keepEmpty.
 */
export function removeElement(doc: FormDoc, listPath: Path, index: number, options: { keepEmpty?: boolean } = {}): void {
  dropStateUnder(doc, [...listPath, index])
  deleteAt(doc.object, [...listPath, index])
  clearErrorsUnder(doc, listPath)
  const list = getAt(doc.object, listPath)
  if (Array.isArray(list) && list.length === 0 && !options.keepEmpty) deleteAt(doc.object, listPath)
}

/**
 * Moves an element to the end of another list (a container becoming an init
 * container): the same object moves, so it keeps its id; its drafts and marks
 * are re-keyed to the new place. Errors under both lists go.
 */
export function moveElement(doc: FormDoc, fromList: Path, index: number, toList: Path): number {
  const list = getAt(doc.object, fromList)
  if (!Array.isArray(list) || index >= list.length) return -1
  const oldKey = stableKey(doc.object, [...fromList, index])
  const element = list[index]
  list.splice(index, 1)
  if (list.length === 0) deleteAt(doc.object, fromList)
  const to = addElement(doc, toList, element)
  const newKey = stableKey(doc.object, [...toList, to])
  rekey(doc, oldKey, newKey)
  clearErrorsUnder(doc, fromList)
  clearErrorsUnder(doc, toList)
  return to
}

function rekey(doc: FormDoc, oldKey: string, newKey: string): void {
  for (const [key, draft] of [...doc.drafts]) {
    if (!isKeyUnder(oldKey, key)) continue
    doc.drafts.delete(key)
    doc.drafts.set(newKey + key.slice(oldKey.length), draft)
  }
  for (const key of [...doc.shown]) {
    if (!isKeyUnder(oldKey, key)) continue
    doc.shown.delete(key)
    doc.shown.add(newKey + key.slice(oldKey.length))
  }
}

// ─── checks ──────────────────────────────────────────────────────────────────

export interface InvalidInput {
  path: Path
  error: string
}

/**
 * The fields whose input is not valid, where they are now. A draft whose field
 * is gone (its element removed) is dropped on the way.
 */
export function invalidInputs(doc: FormDoc): InvalidInput[] {
  const found: InvalidInput[] = []
  for (const [key, draft] of [...doc.drafts]) {
    const path = resolveStableKey(doc.object, key)
    if (!path) {
      doc.drafts.delete(key)
      continue
    }
    if (draft.error) found.push({ path, error: draft.error })
  }
  return found
}

/**
 * Writes the text of invalid scalar and list drafts into a copy of the object,
 * as typed: Open in YAML carries what the user typed instead of losing it.
 */
export function overlayInvalidDrafts(doc: FormDoc, copy: Record<string, unknown>): void {
  for (const [key, draft] of doc.drafts) {
    if (!draft.error || draft.kind === 'rows') continue
    const path = resolveStableKey(doc.object, key)
    if (!path || path.length === 0) continue
    setAt(copy, path, draft.kind === 'text' ? draft.text.trim() : draft.items.filter(item => item.trim() !== ''))
  }
}
