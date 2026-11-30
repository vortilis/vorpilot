/**
 * logsKeyboard.ts — which keys the logs panel may take for itself, and the
 * clipboard keys of its read-only terminal.
 *
 * The panel's presets sit on Shift+1..8, which are also the characters !@#$%^&*.
 * The keyboard manager's isInputFocused cannot tell them apart: it is true for
 * the log output, whose xterm keeps the focus in a read-only textarea, and for
 * a checkbox, and the presets must work from both.
 */

/** The part of an xterm Terminal the clipboard keys use. */
export interface SelectableTerminal {
  hasSelection(): boolean
  getSelection(): string
  selectAll(): void
}

/**
 * The letter a shortcut names: the layout's letter, as native shortcuts and
 * xterm read it (C on AZERTY or Dvorak is where the layout puts it); the
 * physical key when the layout's character is no Latin letter (Cyrillic).
 */
function shortcutLetter(event: KeyboardEvent): string {
  const key = event.key.toLowerCase()
  if (/^[a-z]$/.test(key)) return key
  return event.code.startsWith('Key') ? event.code.slice(3).toLowerCase() : ''
}

/**
 * Copy and select-all for the read-only log output: Cmd+C (also Cmd+Shift+C) /
 * Cmd+A on macOS, Ctrl+C (also Ctrl+Shift+C) / Ctrl+A elsewhere. For xterm's
 * custom key handler, which sees keydown, keypress and keyup; returns false
 * when the key is handled here. Returning false does not cancel the event, so
 * preventDefault stops the browser's own copy and select-all.
 *
 * xterm leaves copying to the browser's copy event, which did not arrive in
 * Desktop's WKWebView, and turns Ctrl+C / Ctrl+A into terminal control
 * characters that a read-only terminal drops. So the selection is copied here.
 * Ctrl+C without a selection still goes to xterm, as in any terminal.
 */
export function handleLogsClipboardKey(
  event: KeyboardEvent,
  terminal: SelectableTerminal,
  mac: boolean,
  copy: (text: string) => unknown,
): boolean {
  if (event.type !== 'keydown' || event.altKey) return true
  const modifier = mac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey
  if (!modifier) return true

  const letter = shortcutLetter(event)
  if (letter === 'c' && terminal.hasSelection()) {
    event.preventDefault()
    copy(terminal.getSelection())
    return false
  }
  if (letter === 'a' && !event.shiftKey) {
    event.preventDefault()
    terminal.selectAll()
    return false
  }
  return true
}

/** Inputs that hold the focus after a click but take no text. */
const NON_TEXT_INPUTS = new Set(['checkbox', 'radio', 'range'])

/**
 * Whether Shift+1..8 on this element means characters rather than presets.
 * The manifest in view mode counts: its textarea is read-only, but the user is
 * in the editor, not in the logs.
 */
export function takesCharacters(element: Element | null): boolean {
  if (element instanceof HTMLTextAreaElement) {
    return !(element.readOnly && element.closest('.xterm'))
  }
  if (element instanceof HTMLInputElement) {
    return !NON_TEXT_INPUTS.has(element.type)
  }
  return element?.getAttribute('contenteditable') === 'true'
}
