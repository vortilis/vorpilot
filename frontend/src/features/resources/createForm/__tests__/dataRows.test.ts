/**
 * dataRows.test.ts — the data rows of ConfigMap and Secret, the file values
 * and the sizes: the API server's key rules, one key per object (repeats and
 * keys owned by a field), which rows are written and where, the size as the
 * server counts it and as the request carries it, the preview's shortening,
 * the manifest limit, text the hub cannot send as text; a file that is UTF-8
 * is text (BOM kept) unless the hub cannot send it so, any other binary; a
 * file over the limit is refused before it is read; base64 of non-Latin text.
 */
import { describe, it, expect } from 'vitest'
import {
  dataKeyError, newRow, rowErrors, rowsHaveContent, sentBytes, shortenForPreview, splitRows, textProblem, valuesBytes,
  type DataRow,
} from '../dataRows'
import { bytesToBase64, readFileValue, utf8ToBase64, valueFromBytes } from '../fileValue'
import { MAX_MANIFEST_BYTES, base64Bytes, formatSize, manifestSizeError, utf8Bytes } from '../objectSize'

const row = (key: string, text = 'v'): DataRow => newRow(key, { text, binary: null })
const fileRow = (key: string, bytes: number[]): DataRow =>
  newRow(key, { text: '', binary: { base64: bytesToBase64(new Uint8Array(bytes)), bytes: bytes.length, name: key } })

describe('data keys', () => {
  it('follow the API server’s rule for data keys', () => {
    for (const key of ['a', 'config.yaml', '.env', 'a_b-c.1', 'x'.repeat(253)]) expect(dataKeyError(key), key).toBeNull()
    expect(dataKeyError('')).toBe('Required')
    expect(dataKeyError('x'.repeat(254))).toBe('At most 253 characters')
    expect(dataKeyError('.')).toBe('Cannot be "." or ".."')
    expect(dataKeyError('..')).toBe('Cannot be "." or ".."')
    expect(dataKeyError('..data')).toBe('Cannot start with ".."')
    expect(dataKeyError('my file.txt')).toBe('Letters, digits, "-", "_" and "." only')
    expect(dataKeyError('café')).toBe('Letters, digits, "-", "_" and "." only')
  })

  it('text the hub’s YAML reader refuses or changes cannot go as text', () => {
    for (const bad of ['a\u0085b', 'a\u2028b', 'a\u2029b', 'a\u007Fb', 'a\u009Fb', 'a\uFFFEb', '\tfirst\nsecond\n']) {
      expect(textProblem(bad), JSON.stringify(bad)).toContain('From file')
    }
    for (const good of ['a\r\nb', 'a\u0000b', '\u001b[0m', 'x\n\tindented\n', '\tone line', '\uFEFFbom', 'yes', '0644']) {
      expect(textProblem(good), JSON.stringify(good)).toBeNull()
    }
    expect([...rowErrors([row('a', 'x\u2028y')]).values()][0]).toContain('From file')
  })

  it('a key is used once, across text and files, and not when a field owns it', () => {
    const rows = [row('a'), fileRow('a', [0xff]), row('tls.crt'), newRow(), row('', 'value')]
    const errors = rowErrors(rows, ['tls.crt'])
    expect([...errors.values()]).toEqual(['Used twice', 'This key has its own field above', 'Required'])
    expect(errors.has(rows[3].id)).toBe(false) // a row being added
  })
})

describe('splitRows', () => {
  it('writes text and files to their maps, the first row of a key winning; no key, no entry', () => {
    const rows = [row('a', 'one'), row('a', 'two'), fileRow('bin', [1, 2, 3]), row('', 'lost'), row('own')]
    expect(splitRows(rows, ['own'])).toEqual({ text: { a: 'one' }, binary: { bin: 'AQID' } })
  })

  it('keeps an empty value: it is a value', () => {
    expect(splitRows([row('empty', '')]).text).toEqual({ empty: '' })
  })

  it('a row with anything in it counts as entered', () => {
    expect(rowsHaveContent([newRow()])).toBe(false)
    expect(rowsHaveContent([row('', 'x')])).toBe(true)
  })
})

describe('sizes', () => {
  it('counts values as the server does: UTF-8 bytes, decoded binary, no keys', () => {
    expect(valuesBytes({ long_key_name: 'é' }, { b: 'AQID' })).toBe(2 + 3)
    // In the request a binary value takes its base64 text: the stricter count.
    expect(sentBytes({ long_key_name: 'é' }, { b: 'AQID' })).toBe(2 + 4)
    expect(base64Bytes('AQ==')).toBe(1)
    expect(base64Bytes('AQI=')).toBe(2)
    expect(utf8Bytes('日本')).toBe(6)
  })

  it('formats sizes for people', () => {
    expect(formatSize(812)).toBe('812 B')
    expect(formatSize(12.4 * 1024)).toBe('12.4 KiB')
    expect(formatSize(1024 * 1024)).toBe('1.00 MiB')
    // Just over the limit must not read as the limit itself.
    expect(formatSize(1.04 * 1024 * 1024)).toBe('1.04 MiB')
  })

  it('refuses a manifest over the hub’s limit', () => {
    expect(manifestSizeError('x'.repeat(MAX_MANIFEST_BYTES))).toBeNull()
    expect(manifestSizeError('x'.repeat(MAX_MANIFEST_BYTES + 1))).toContain('too large to send')
  })

  it('shortens long and binary values in the preview only', () => {
    const copy = { data: { short: 'hi', long: 'x'.repeat(5000) }, binaryData: { b: 'AQID' } }
    shortenForPreview(copy.data, false)
    shortenForPreview(copy.binaryData, true)
    expect(copy).toEqual({ data: { short: 'hi', long: '<text, 4.9 KiB>' }, binaryData: { b: '<binary, 3 B>' } })
  })
})

describe('file values', () => {
  it('UTF-8 is text, a BOM kept; anything else is binary', () => {
    expect(valueFromBytes(new TextEncoder().encode('a: 1\n'), 'c.yaml')).toEqual({ text: 'a: 1\n', binary: null })
    const bom = valueFromBytes(new Uint8Array([0xef, 0xbb, 0xbf, 0x61]), 'bom.txt')
    expect(bom.text).toBe('\uFEFFa')
    expect(valueFromBytes(new Uint8Array([0xff, 0x00, 0x80]), 'blob.bin'))
      .toEqual({ text: '', binary: { base64: '/wCA', bytes: 3, name: 'blob.bin' } })
  })

  it('UTF-8 the hub cannot send as text is read as binary, the same bytes', () => {
    const makefile = new TextEncoder().encode('\tbuild\nall: build\n')
    expect(valueFromBytes(makefile, 'Makefile').binary).toEqual({ base64: bytesToBase64(makefile), bytes: makefile.length, name: 'Makefile' })
    expect(valueFromBytes(new TextEncoder().encode('a\u2028b'), 'ls.txt').binary).not.toBeNull()
  })

  it('reads a file, and refuses one over the limit before reading it', async () => {
    const read = await readFileValue(new File(['hello'], 'greeting.txt'))
    expect(read).toEqual({ ok: true, value: { text: 'hello', binary: null } })
    const big = new File(['x'], 'big.bin')
    Object.defineProperty(big, 'size', { value: 2 * 1024 * 1024 })
    const refused = await readFileValue(big)
    expect(refused).toEqual({ ok: false, error: 'big.bin is 2.00 MiB: the limit is 1.00 MiB.' })
  })

  it('base64 of text goes through UTF-8 (btoa alone fails past Latin-1)', () => {
    expect(utf8ToBase64('pässwörd')).toBe('cMOkc3N3w7ZyZA==')
    expect(bytesToBase64(new Uint8Array(100_000)).length).toBe(133_336)
  })
})
