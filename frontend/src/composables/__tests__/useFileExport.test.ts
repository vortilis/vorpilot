/**
 * useFileExport.test.ts — a saved file is announced with its path and, on
 * Desktop, "Show in folder"; a refused save and a text that cannot be made
 * are reported as errors, never thrown.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'

const client: { saveTextFile?: ReturnType<typeof vi.fn>; revealInFinder?: ReturnType<typeof vi.fn> } = {}
const notify = { success: vi.fn(), error: vi.fn() }
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => client }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => notify }))

import { useFileExport } from '../useFileExport'

const titles = { done: 'Saved', failed: 'Export failed' }

describe('useFileExport', () => {
  beforeEach(() => {
    notify.success.mockClear()
    notify.error.mockClear()
    client.saveTextFile = vi.fn(async () => ({ path: '/Users/me/Downloads/report.md', error: '' }))
    client.revealInFinder = vi.fn(async () => {})
  })

  it('names the saved path and offers to show it', async () => {
    const { saveFile } = useFileExport()
    expect(await saveFile('report.md', () => '# x\n', titles)).toBe(true)
    expect(client.saveTextFile).toHaveBeenCalledWith('report.md', '# x\n')
    const [title, message, action] = notify.success.mock.calls[0]
    expect([title, message, action.label]).toEqual(['Saved', '/Users/me/Downloads/report.md', 'Show in folder'])
    action.handler()
    expect(client.revealInFinder).toHaveBeenCalledWith('/Users/me/Downloads/report.md')
  })

  it('in a browser: the download named, no path, nothing to show in a folder', async () => {
    delete client.saveTextFile
    delete client.revealInFinder
    Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:x'), revokeObjectURL: vi.fn() })
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    const { saveFile, canReveal } = useFileExport()
    expect(canReveal).toBe(false)
    expect(await saveFile('report.md', () => 'x', titles)).toBe(true)
    expect(click).toHaveBeenCalledTimes(1)
    expect(notify.success).toHaveBeenCalledWith('Saved', '', undefined)
    click.mockRestore()
  })

  it('save only returns the result, for a dialog to show', async () => {
    const { save, canReveal } = useFileExport()
    expect(await save('report.md', () => 'x')).toEqual({ ok: true, path: '/Users/me/Downloads/report.md' })
    expect(await save('report.md', () => { throw new Error('too big') })).toEqual({ ok: false, error: 'too big' })
    expect(canReveal).toBe(true)
    expect(notify.success).not.toHaveBeenCalled()
    expect(notify.error).not.toHaveBeenCalled()
  })

  it('reports a refused save and a text that cannot be made', async () => {
    client.saveTextFile = vi.fn(async () => ({ path: '', error: 'disk full' }))
    const { saveFile } = useFileExport()
    expect(await saveFile('report.md', () => 'x', titles)).toBe(false)
    expect(notify.error).toHaveBeenLastCalledWith('Export failed', 'disk full')
    expect(await saveFile('report.md', () => { throw new Error('too big') }, titles)).toBe(false)
    expect(notify.error).toHaveBeenLastCalledWith('Export failed', 'too big')
    expect(notify.success).not.toHaveBeenCalled()
  })
})
