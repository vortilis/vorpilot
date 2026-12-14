/**
 * saveTextFile.test.ts — Desktop hands the text to the saveTextFile binding and
 * reports its path or error; a browser downloads a Blob through a temporary link.
 */
import { describe, it, expect, vi, afterEach } from 'vitest'
import { saveTextFile } from '../saveTextFile'

afterEach(() => vi.restoreAllMocks())

describe('saveTextFile', () => {
  it('saves through the Desktop adapter as text and reports the path', async () => {
    const saveTextFileBinding = vi.fn(async () => ({ path: '/Users/me/Downloads/pods.csv', error: '' }))
    const text = `${String.fromCharCode(0xfeff)}ä`
    const result = await saveTextFile({ saveTextFile: saveTextFileBinding }, 'pods.csv', text)
    expect(saveTextFileBinding).toHaveBeenCalledWith('pods.csv', text)
    expect(result).toEqual({ ok: true, path: '/Users/me/Downloads/pods.csv' })
    const failing = vi.fn(async () => ({ path: '', error: 'disk full' }))
    expect(await saveTextFile({ saveTextFile: failing }, 'pods.csv', 'x')).toEqual({ ok: false, error: 'disk full' })
  })

  it('downloads a Blob in a browser', async () => {
    const createObjectURL = vi.fn(() => 'blob:csv')
    const revokeObjectURL = vi.fn()
    Object.assign(URL, { createObjectURL, revokeObjectURL })
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    expect(await saveTextFile({}, 'pods.csv', 'a,b')).toEqual({ ok: true })
    expect(click).toHaveBeenCalledTimes(1)
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:csv')
  })

  it('gives each download the media type of its extension', async () => {
    const types: string[] = []
    Object.assign(URL, { createObjectURL: vi.fn((blob: Blob) => { types.push(blob.type); return 'blob:x' }), revokeObjectURL: vi.fn() })
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    for (const name of ['report.md', 'rows.CSV', 'rows.json', 'notes.txt']) await saveTextFile({}, name, 'x')
    expect(types).toEqual(['text/markdown;charset=utf-8', 'text/csv;charset=utf-8', 'application/json', 'text/plain;charset=utf-8'])
  })
})
