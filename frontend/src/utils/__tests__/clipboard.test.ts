/**
 * clipboard.test.ts — copyToClipboard never throws: a refused async
 * Clipboard API (NotAllowedError in an unfocused embedded browser) falls back
 * to the selection copy, and a total failure is `false`, not an exception that
 * would reach AppErrorBoundary.
 */
import { describe, it, expect, afterEach, vi } from 'vitest'

const nativeClipboard = vi.hoisted(() => ({ result: true as boolean | 'throw', texts: [] as string[] }))
vi.mock('../../../wailsjs/runtime/runtime', () => ({
  ClipboardSetText: async (text: string) => {
    nativeClipboard.texts.push(text)
    if (nativeClipboard.result === 'throw') throw new Error('no clipboard')
    return nativeClipboard.result
  },
}))

import { copyToClipboard } from '../clipboard'

const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')

function setClipboard(writeText: ((text: string) => Promise<void>) | undefined): void {
  Object.defineProperty(navigator, 'clipboard', {
    configurable: true,
    value: writeText ? { writeText } : undefined,
  })
}

function setExecCommand(result: boolean | 'throw'): ReturnType<typeof vi.fn> {
  const exec = vi.fn(() => {
    if (result === 'throw') throw new Error('unsupported')
    return result
  })
  Object.defineProperty(document, 'execCommand', { configurable: true, value: exec })
  return exec
}

describe('copyToClipboard', () => {
  afterEach(() => {
    if (originalClipboard) Object.defineProperty(navigator, 'clipboard', originalClipboard)
    else setClipboard(undefined)
    vi.restoreAllMocks()
  })

  it('uses the async Clipboard API when it is allowed', async () => {
    const writeText = vi.fn(async () => {})
    setClipboard(writeText)
    const exec = setExecCommand(true)
    expect(await copyToClipboard('text')).toBe(true)
    expect(writeText).toHaveBeenCalledWith('text')
    expect(exec).not.toHaveBeenCalled()
  })

  describe('on Desktop', () => {
    afterEach(() => {
      delete (window as unknown as Record<string, unknown>).go
      nativeClipboard.result = true
      nativeClipboard.texts = []
    })

    it("writes through Wails' native clipboard, not the webview's", async () => {
      ;(window as unknown as Record<string, unknown>).go = {}
      const writeText = vi.fn(async () => {})
      setClipboard(writeText)
      expect(await copyToClipboard('log line')).toBe(true)
      expect(nativeClipboard.texts).toEqual(['log line'])
      expect(writeText).not.toHaveBeenCalled()
    })

    it.each([false, 'throw'] as const)('falls back to the webview when the native clipboard answers %s', async (result) => {
      ;(window as unknown as Record<string, unknown>).go = {}
      nativeClipboard.result = result
      const writeText = vi.fn(async () => {})
      setClipboard(writeText)
      expect(await copyToClipboard('log line')).toBe(true)
      expect(writeText).toHaveBeenCalledWith('log line')
    })
  })

  it('leaves the native clipboard alone in the browser', async () => {
    setClipboard(vi.fn(async () => {}))
    await copyToClipboard('text')
    expect(nativeClipboard.texts).toEqual([])
  })

  it('falls back to the selection copy when the API refuses', async () => {
    setClipboard(async () => { throw new DOMException('Document is not focused.', 'NotAllowedError') })
    const exec = setExecCommand(true)
    expect(await copyToClipboard('text')).toBe(true)
    expect(exec).toHaveBeenCalledWith('copy')
    expect(document.querySelector('textarea')).toBeNull()
  })

  it('selects inside the open dialog so a focus trap cannot redirect the copy', async () => {
    setClipboard(async () => { throw new DOMException('Write permission denied.', 'NotAllowedError') })
    const dialog = document.createElement('div')
    dialog.setAttribute('role', 'dialog')
    const button = document.createElement('button')
    dialog.appendChild(button)
    document.body.appendChild(dialog)
    button.focus()
    let hostOfSelection: Element | null = null
    let selected = ''
    setExecCommand(true).mockImplementation(() => {
      const active = document.activeElement as HTMLTextAreaElement
      hostOfSelection = active.parentElement
      selected = active.value.slice(active.selectionStart, active.selectionEnd)
      return true
    })
    expect(await copyToClipboard('values text')).toBe(true)
    expect(hostOfSelection).toBe(dialog)
    expect(selected).toBe('values text')
    expect(document.activeElement).toBe(button)
    dialog.remove()
  })

  it('reports failure when focus cannot reach the textarea', async () => {
    setClipboard(async () => { throw new DOMException('denied', 'NotAllowedError') })
    const exec = setExecCommand(true)
    const trap = (event: FocusEvent) => {
      if (event.target instanceof HTMLTextAreaElement) (event.target as HTMLTextAreaElement).blur()
    }
    document.addEventListener('focusin', trap)
    try {
      expect(await copyToClipboard('text')).toBe(false)
      expect(exec).not.toHaveBeenCalled()
    } finally {
      document.removeEventListener('focusin', trap)
    }
  })

  it('returns false instead of throwing when nothing can copy', async () => {
    setClipboard(async () => { throw new DOMException('denied', 'NotAllowedError') })
    setExecCommand('throw')
    await expect(copyToClipboard('text')).resolves.toBe(false)
    setExecCommand(false)
    await expect(copyToClipboard('text')).resolves.toBe(false)
    expect(document.querySelector('textarea')).toBeNull()
  })
})
