/**
 * clipboard - Clipboard utilities
 *
 * copyToClipboard never throws: callers run it from click handlers, and an
 * uncaught rejection there reaches AppErrorBoundary and replaces the whole app
 * with the error screen (the async Clipboard API rejects with
 * NotAllowedError in embedded browsers whose document is "not focused").
 * When the async API is unavailable or refused it falls back to the legacy
 * selection copy, which still works inside the user's click.
 *
 * Desktop writes through Wails' native clipboard first: the webview's own
 * copy paths depend on focus, the user gesture and the engine (copying log
 * text by key did not work in WKWebView).
 */
import { ClipboardSetText } from '../../wailsjs/runtime/runtime'

function isDesktop(): boolean {
  return typeof window !== 'undefined' && 'go' in window
}

export async function copyToClipboard(text: string): Promise<boolean> {
  if (isDesktop()) {
    try {
      if (await ClipboardSetText(text)) return true
    } catch {
      // The native clipboard refused: try the webview's paths below.
    }
  }
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // Refused (focus, permissions policy): try the selection fallback below.
  }
  return copyWithSelection(text)
}

/**
 * Legacy execCommand copy through a transient, off-screen textarea.
 *
 * The textarea goes inside the open dialog when the click came from one: a
 * modal's focus trap refuses focus outside it, and execCommand would then copy
 * whatever else was selected on the page while reporting success (seen
 * in the Connect dialog). If focus still does not land on the textarea, report
 * failure rather than copy the wrong text.
 */
function copyWithSelection(text: string): boolean {
  if (typeof document === 'undefined' || typeof document.execCommand !== 'function') return false
  const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  const host = previousFocus?.closest<HTMLElement>('[role="dialog"]') ?? document.body
  const textarea = document.createElement('textarea')
  textarea.value = text
  textarea.setAttribute('readonly', '')
  textarea.style.position = 'fixed'
  textarea.style.top = '-1000px'
  textarea.style.opacity = '0'
  host.appendChild(textarea)
  try {
    textarea.focus()
    textarea.setSelectionRange(0, text.length)
    if (document.activeElement !== textarea) return false
    return document.execCommand('copy')
  } catch {
    return false
  } finally {
    textarea.remove()
    // No scroll: a terminal keeps its focus at the cursor cell, column 0 after
    // each line, and would jump back there in a horizontally scrolled view.
    previousFocus?.focus({ preventScroll: true })
  }
}
