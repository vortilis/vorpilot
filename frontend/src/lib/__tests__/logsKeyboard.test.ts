/**
 * logsKeyboard.test.ts — the logs presets leave every place that takes text
 * alone, and keep working from the log output and from a checkbox.
 */
import { describe, it, expect, vi } from 'vitest'
import { handleLogsClipboardKey, takesCharacters } from '../logsKeyboard'

function terminal(selection: string) {
  return {
    hasSelection: () => selection !== '',
    getSelection: () => selection,
    selectAll: vi.fn(),
  }
}

function press(code: string, init: KeyboardEventInit, selection: string, mac: boolean) {
  const event = new KeyboardEvent('keydown', { code, cancelable: true, ...init })
  const term = terminal(selection)
  const copy = vi.fn()
  const passed = handleLogsClipboardKey(event, term, mac, copy)
  return { passed, copy, selectAll: term.selectAll, prevented: event.defaultPrevented }
}

describe('handleLogsClipboardKey', () => {
  it.each([
    ['Cmd+C on macOS', { metaKey: true }, true],
    ['Ctrl+C elsewhere', { ctrlKey: true }, false],
    ['Ctrl+Shift+C elsewhere', { ctrlKey: true, shiftKey: true }, false],
  ])('copies the selection on %s', (_name, init, mac) => {
    const { passed, copy, prevented } = press('KeyC', init, 'line 1\nline 2', mac)
    expect(copy).toHaveBeenCalledWith('line 1\nline 2')
    expect(passed).toBe(false)
    expect(prevented).toBe(true)
  })

  it('leaves Ctrl+C without a selection to the terminal', () => {
    const { passed, copy, prevented } = press('KeyC', { ctrlKey: true }, '', false)
    expect(copy).not.toHaveBeenCalled()
    expect(passed).toBe(true)
    expect(prevented).toBe(false)
  })

  it.each([
    ['Cmd+A on macOS', { metaKey: true }, true],
    ['Ctrl+A elsewhere', { ctrlKey: true }, false],
  ])('selects all on %s', (_name, init, mac) => {
    const { passed, selectAll, prevented } = press('KeyA', init, '', mac)
    expect(selectAll).toHaveBeenCalledOnce()
    expect(passed).toBe(false)
    expect(prevented).toBe(true)
  })

  it.each([
    ['Ctrl on macOS', 'KeyC', { ctrlKey: true }, true],
    ['Cmd elsewhere', 'KeyC', { metaKey: true }, false],
    ['Alt', 'KeyC', { ctrlKey: true, altKey: true }, false],
    ['another letter', 'KeyV', { ctrlKey: true }, false],
    ['Ctrl+Shift+A', 'KeyA', { ctrlKey: true, shiftKey: true }, false],
  ])('ignores %s', (_name, code, init, mac) => {
    const { passed, copy, selectAll } = press(code, init, 'text', mac)
    expect(passed).toBe(true)
    expect(copy).not.toHaveBeenCalled()
    expect(selectAll).not.toHaveBeenCalled()
  })

  it.each(['keyup', 'keypress'])('ignores %s events', (type) => {
    const term = terminal('text')
    const copy = vi.fn()
    const event = new KeyboardEvent(type, { code: 'KeyC', key: 'c', ctrlKey: true })
    expect(handleLogsClipboardKey(event, term, false, copy)).toBe(true)
    expect(copy).not.toHaveBeenCalled()
  })

  it.each([
    ['AZERTY Ctrl+A, on the key QWERTY calls Q', 'KeyQ', 'a', 'selectAll'],
    ['Dvorak Ctrl+C, on the key QWERTY calls I', 'KeyI', 'c', 'copy'],
    ['a Cyrillic layout, by the physical key', 'KeyC', 'с', 'copy'],
  ])('reads the layout: %s', (_name, code, key, expected) => {
    const { copy, selectAll } = press(code, { key, ctrlKey: true }, 'text', false)
    expect(expected === 'copy' ? copy : selectAll).toHaveBeenCalled()
  })

  it('does not take AZERTY Ctrl+Q, on the key QWERTY calls A', () => {
    const { passed, selectAll } = press('KeyA', { key: 'q', ctrlKey: true }, 'text', false)
    expect(passed).toBe(true)
    expect(selectAll).not.toHaveBeenCalled()
  })
})

function inXterm(textarea: HTMLTextAreaElement): HTMLTextAreaElement {
  const xterm = document.createElement('div')
  xterm.className = 'xterm'
  xterm.appendChild(textarea)
  return textarea
}

function readOnlyTextarea(): HTMLTextAreaElement {
  const textarea = document.createElement('textarea')
  textarea.readOnly = true
  return textarea
}

describe('takesCharacters', () => {
  it('is true for text fields: the log filter, the Find bar', () => {
    expect(takesCharacters(document.createElement('input'))).toBe(true)
  })

  it('is true for the editor, in edit mode and in view mode', () => {
    expect(takesCharacters(document.createElement('textarea'))).toBe(true)
    expect(takesCharacters(readOnlyTextarea())).toBe(true)
  })

  it('is true for an interactive shell, whose textarea is writable', () => {
    expect(takesCharacters(inXterm(document.createElement('textarea')))).toBe(true)
  })

  it('is true for contenteditable elements', () => {
    const div = document.createElement('div')
    div.setAttribute('contenteditable', 'true')
    expect(takesCharacters(div)).toBe(true)
  })

  it('is false for the log output', () => {
    expect(takesCharacters(inXterm(readOnlyTextarea()))).toBe(false)
  })

  it.each(['checkbox', 'range'])('is false for a %s input: Wrap, the Zoom slider', (type) => {
    const input = document.createElement('input')
    input.type = type
    expect(takesCharacters(input)).toBe(false)
  })

  it('is false when nothing takes text', () => {
    expect(takesCharacters(document.createElement('button'))).toBe(false)
    expect(takesCharacters(null)).toBe(false)
  })
})
