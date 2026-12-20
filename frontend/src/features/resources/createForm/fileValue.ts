/**
 * fileValue.ts — a local file read into a ConfigMap's or Secret's value, in
 * the browser (nothing is uploaded until Create). A file that decodes as
 * UTF-8 is text (it goes into the text map as is, a leading BOM kept), unless
 * the hub cannot send it as text (dataRows.textProblem); any other is binary
 * (base64, into the binary map) — the bytes arrive the same either way. A file over the API
 * server's 1 MiB limit is refused before it is read. The value lives only in
 * the page's memory.
 */
import { MAX_DATA_BYTES, formatSize } from './objectSize'
import { textProblem, type DataValue } from './dataRows'

export type FileRead = { ok: true; value: DataValue } | { ok: false; error: string }

const CHUNK = 0x8000

/** base64 of bytes (chunked: a large file does not overflow the call stack). */
export function bytesToBase64(bytes: Uint8Array): string {
  let binary = ''
  for (let i = 0; i < bytes.length; i += CHUNK) binary += String.fromCharCode(...bytes.subarray(i, i + CHUNK))
  return btoa(binary)
}

/** base64 of a text's UTF-8 bytes (btoa alone fails on any character past Latin-1). */
export function utf8ToBase64(text: string): string {
  return bytesToBase64(new TextEncoder().encode(text))
}

/** The value bytes hold: text when they are valid UTF-8 the hub can send as text, else binary. */
export function valueFromBytes(bytes: Uint8Array, name: string): DataValue {
  const binary: DataValue = { text: '', binary: { base64: bytesToBase64(bytes), bytes: bytes.length, name } }
  try {
    const text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes)
    return textProblem(text) ? binary : { text, binary: null }
  } catch {
    return binary
  }
}

function readBytes(file: Blob): Promise<Uint8Array> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(new Uint8Array(reader.result as ArrayBuffer))
    reader.onerror = () => reject(reader.error ?? new Error('The file could not be read.'))
    reader.readAsArrayBuffer(file)
  })
}

/** Reads a file into a value, or says why not (too large, unreadable). */
export async function readFileValue(file: File): Promise<FileRead> {
  if (file.size > MAX_DATA_BYTES) {
    return { ok: false, error: `${file.name} is ${formatSize(file.size)}: the limit is ${formatSize(MAX_DATA_BYTES)}.` }
  }
  try {
    return { ok: true, value: valueFromBytes(await readBytes(file), file.name) }
  } catch {
    return { ok: false, error: `${file.name} could not be read.` }
  }
}
