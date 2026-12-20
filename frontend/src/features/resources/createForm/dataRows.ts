/**
 * dataRows.ts — the keys and values of a ConfigMap's or Secret's data as the
 * create page edits them: one list of rows, each holding text or a binary
 * file, written into the object's text map (ConfigMap data, Secret
 * stringData) or binary map (binaryData, Secret data, base64). Pure.
 *
 * The rows live beside the object, in the page's form: the object holds only
 * what can be sent (a row with no key, or a key taken by an earlier row, is
 * not written), the rows keep what the user is typing. Keys follow the API
 * server's rule for data keys: letters, digits, "-", "_" and "."; not "." or
 * "..", not starting with ".."; at most 253; one key in both maps together.
 */
import { nextRowId } from './formDoc'
import { base64Bytes, formatSize, utf8Bytes } from './objectSize'

/** A binary value from a file: base64, its size in bytes and the file's name. */
export interface BinaryValue {
  base64: string
  bytes: number
  name: string
}

/** A value: text, or a binary file (then the text is unused). */
export interface DataValue {
  text: string
  binary: BinaryValue | null
}

export interface DataRow extends DataValue {
  id: number
  key: string
}

export function emptyValue(): DataValue {
  return { text: '', binary: null }
}

export function newRow(key = '', value: DataValue = emptyValue()): DataRow {
  return { id: nextRowId(), key, ...value }
}

export function hasValue(value: DataValue): boolean {
  return value.binary !== null || value.text !== ''
}

const KEY = /^[-._a-zA-Z0-9]+$/

/** What is wrong with a data key, or null. */
export function dataKeyError(key: string): string | null {
  if (!key) return 'Required'
  if (key.length > 253) return 'At most 253 characters'
  if (key === '.' || key === '..') return 'Cannot be "." or ".."'
  if (key.startsWith('..')) return 'Cannot start with ".."'
  if (!KEY.test(key)) return 'Letters, digits, "-", "_" and "." only'
  return null
}

/**
 * Characters the hub's YAML reader refuses in a text value or changes on the
 * way (checked against Scout's decoder): DEL and the C1 controls (U+0085
 * arrives as a space), the line and paragraph separators, U+FFFE and U+FFFF.
 */
const UNREADABLE = /[\u007F-\u009F\u2028\u2029\uFFFE\uFFFF]/

/**
 * Why a text cannot go as text, or null: unreadable characters, or several
 * lines the first of which starts with a tab (the block it is written as is
 * refused). Such a file is read as binary instead (fileValue.ts); typed text
 * gets this error.
 */
export function textProblem(text: string): string | null {
  if (UNREADABLE.test(text) || (text.startsWith('\t') && text.includes('\n'))) {
    return 'The hub cannot send this text as is: use "From file" to send it as binary.'
  }
  return null
}

/**
 * The rows' errors by row id: a bad key, a key used twice (on the later row),
 * a key another field of the form holds (reserved), text the hub cannot send.
 * A row with neither key nor value is not an error: it is a row being added.
 */
export function rowErrors(rows: readonly DataRow[], reserved: readonly string[] = []): Map<number, string> {
  const errors = new Map<number, string>()
  const seen = new Set<string>(reserved)
  for (const row of rows) {
    if (!row.key && !hasValue(row)) continue
    const error = dataKeyError(row.key) ?? (row.binary ? null : textProblem(row.text))
    if (error) errors.set(row.id, error)
    else if (seen.has(row.key)) errors.set(row.id, reserved.includes(row.key) ? 'This key has its own field above' : 'Used twice')
    seen.add(row.key)
  }
  return errors
}

/** The maps the rows write: text and binary (base64), each key once (the first row wins), rows without a key left out. */
export function splitRows(rows: readonly DataRow[], reserved: readonly string[] = []): {
  text: Record<string, string>
  binary: Record<string, string>
} {
  const text: Record<string, string> = {}
  const binary: Record<string, string> = {}
  const seen = new Set<string>(reserved)
  for (const row of rows) {
    if (!row.key || seen.has(row.key)) continue
    seen.add(row.key)
    if (row.binary) binary[row.key] = row.binary.base64
    else text[row.key] = row.text
  }
  return { text, binary }
}

/** The size of the values as the API server counts it: text in UTF-8, binary as decoded bytes; keys not counted. */
export function valuesBytes(text: Record<string, string>, binary: Record<string, string>): number {
  let total = 0
  for (const value of Object.values(text)) total += utf8Bytes(value)
  for (const value of Object.values(binary)) total += base64Bytes(value)
  return total
}

/**
 * About what the values take in the manifest: text in UTF-8, binary as its
 * base64 text. Never below valuesBytes, so against 1 MiB it is the stricter
 * of the two limits (the hub's on the manifest, the API server's on values);
 * the exact manifest is checked before the call.
 */
export function sentBytes(text: Record<string, string>, binary: Record<string, string>): number {
  let total = 0
  for (const value of Object.values(text)) total += utf8Bytes(value)
  for (const value of Object.values(binary)) total += value.length
  return total
}

/** Values longer than this show in the preview as their size, not their text. */
export const PREVIEW_LIMIT = 2048

/**
 * Shortens a map's long values in the preview's copy, in place: a file's
 * content would bury the rest of the object. binary: the map holds base64.
 */
export function shortenForPreview(map: unknown, binary: boolean): void {
  if (typeof map !== 'object' || map === null) return
  const values = map as Record<string, unknown>
  for (const [key, value] of Object.entries(values)) {
    if (typeof value !== 'string') continue
    if (binary) values[key] = `<binary, ${formatSize(base64Bytes(value))}>`
    else if (value.length > PREVIEW_LIMIT) values[key] = `<text, ${formatSize(utf8Bytes(value))}>`
  }
}

/** A map of the object as string values ({} when unset). */
export function stringMap(value: unknown): Record<string, string> {
  return typeof value === 'object' && value !== null ? (value as Record<string, string>) : {}
}

/** The choice of immutable on a ConfigMap or Secret: unset means No. */
export const IMMUTABLE_OPTIONS = [{ value: '', label: 'No' }, { value: 'true', label: 'Yes' }] as const

/** Whether any row holds something. */
export function rowsHaveContent(rows: readonly DataRow[]): boolean {
  return rows.some(row => row.key !== '' || hasValue(row))
}
