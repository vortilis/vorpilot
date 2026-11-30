/**
 * useKeyboardManager.test.ts — a focused textarea keeps the keys it owns, even a
 * read-only one: the log output and the manifest in view mode copy, select and
 * scroll natively, and the table underneath must not take those keys. Drives the
 * real manager with real events.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { createApp, defineComponent, h } from 'vue'
import { provideKeyboardManager, useKeyboardManager } from '../useKeyboardManager'
import { buildKeyId, hotkeyRegistry } from '../hotkeyRegistry'

const tableCopy = vi.fn(() => true)
const wildcard = vi.fn(() => false)

const Child = defineComponent({
  setup() {
    const copy = hotkeyRegistry.find((hotkey) => hotkey.id === 'table.copy')!
    const manager = useKeyboardManager()
    manager.registerLayer({
      id: 'table',
      priority: 10,
      enabled: true,
      handlers: new Map([[buildKeyId(copy), tableCopy]]),
    })
    manager.registerLayer({
      id: 'yaml-editor',
      priority: 20,
      enabled: true,
      handlers: new Map([['*', wildcard]]),
    })
    return () => null
  },
})
const Root = defineComponent({
  setup() {
    provideKeyboardManager()
    return () => h(Child)
  },
})

function pressCopy(): KeyboardEvent {
  const copy = hotkeyRegistry.find((hotkey) => hotkey.id === 'table.copy')!
  const event = new KeyboardEvent('keydown', {
    code: copy.keys[0],
    ctrlKey: copy.modifiers?.ctrl,
    shiftKey: copy.modifiers?.shift,
    altKey: copy.modifiers?.alt,
    bubbles: true,
    cancelable: true,
  })
  document.activeElement!.dispatchEvent(event)
  return event
}

function focusTextarea(readOnly: boolean): void {
  const textarea = document.createElement('textarea')
  textarea.readOnly = readOnly
  document.body.appendChild(textarea)
  textarea.focus()
}

describe('useKeyboardManager — focus in a textarea', () => {
  let app: ReturnType<typeof createApp>

  beforeEach(() => {
    tableCopy.mockClear()
    wildcard.mockClear()
    const host = document.createElement('div')
    document.body.appendChild(host)
    app = createApp(Root)
    app.mount(host)
  })

  afterEach(() => {
    app.unmount()
    document.body.innerHTML = ''
  })

  it('leaves copy to a read-only textarea', () => {
    focusTextarea(true)
    const event = pressCopy()
    expect(tableCopy).not.toHaveBeenCalled()
    expect(event.defaultPrevented).toBe(false)
  })

  it('leaves copy to a writable textarea', () => {
    focusTextarea(false)
    pressCopy()
    expect(tableCopy).not.toHaveBeenCalled()
  })

  it('gives the table its copy when no field has the focus', () => {
    pressCopy()
    expect(tableCopy).toHaveBeenCalledOnce()
  })
})
