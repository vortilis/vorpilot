/**
 * createPageRules.ts — the create page's decisions about keys and leaving,
 * apart from the page so they can be checked on their own. Pure.
 *
 * Keys: the page's layer sits above the global one, whose Esc and Backspace
 * go back. A key inside an open dropdown, select or popover belongs to it (Esc
 * closes the list, not the page). Esc is Cancel; Cmd/Ctrl+Enter is Create;
 * Enter alone does nothing (a form of many tabs is not sent by accident). 0 and
 * Backspace outside a text field do nothing: the quick-access key would read
 * "create" in the path as a resource type, Backspace would go back.
 *
 * Leaving: a namespace switch in the sidebar pushes the same path with another
 * ?ns=, which is not leaving. Otherwise the page asks only when something was
 * entered, and never after a create, for Open in YAML or after Cancel's own
 * question, or when its cluster has left the catalog (the cleanup moves off the
 * route; a question would hold it).
 */

export type KeyAction = 'pass' | 'cancel' | 'create' | 'swallow' | 'none'

/** An open dropdown, select or popover: it owns the keys. */
export const POPUP_SELECTOR = '[role="menu"], [role="listbox"], [data-reka-popper-content-wrapper]'

function isTextField(element: Element | null): boolean {
  if (!element) return false
  return element.tagName === 'INPUT' || element.tagName === 'TEXTAREA' || element.getAttribute('contenteditable') === 'true'
}

/** What the page does with a key, given the focused element. */
export function keyAction(event: Pick<KeyboardEvent, 'key' | 'metaKey' | 'ctrlKey'>, focused: Element | null): KeyAction {
  if (focused?.closest(POPUP_SELECTOR)) return 'pass'
  if (event.key === 'Escape') return 'cancel'
  if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) return 'create'
  if (!isTextField(focused) && (event.key === '0' || event.key === 'Backspace')) return 'swallow'
  return 'none'
}

export interface LeaveState {
  /** Set once the page is on its way out on purpose (created, Open in YAML, Cancel answered). */
  leaving: boolean
  /** The cluster is no longer in the live catalog. */
  clusterLeft: boolean
  /** Something was entered. */
  dirty: boolean
}

/** Whether leaving needs the user's word. */
export function mustAskToLeave(state: LeaveState): boolean {
  return !state.leaving && !state.clusterLeft && state.dirty
}

/** Whether a route update is leaving the page (not a namespace switch on the same path). */
export function isLeavingUpdate(to: { path: string }, from: { path: string }): boolean {
  return to.path !== from.path
}
