/**
 * reloadGuard — the browser asks before a reload or a closed tab while an
 * operation is under way.
 *
 * Why: on Server a bulk action (scale, restart, image, delete…) runs on the
 * request's stream, so a reload stops it half-way, some objects changed and the
 * rest not; a drain and a Helm operation run on in Scout, but the page loses
 * their progress and result. Desktop keeps every operation going whatever the
 * window does, so the question is installed on Server only (App.vue).
 *
 * Operations hold the guard for their whole run (holdReload) and release it in
 * every outcome. Browsers show their own generic "Leave site?" text: a page's
 * message is no longer displayed. The create page keeps its own listener — its
 * condition is "something was typed", not a running operation.
 */

let holds = 0
let installed = false

/**
 * Hold the guard until the returned release is called. The release is
 * idempotent, so a caller may call it from several exits.
 */
export function holdReload(): () => void {
  holds++
  let released = false
  return () => {
    if (released) return
    released = true
    holds--
  }
}

/** Whether an operation holds the guard now. */
export function reloadHeld(): boolean {
  return holds > 0
}

function onBeforeUnload(event: BeforeUnloadEvent): void {
  if (holds === 0) return
  event.preventDefault()
  // Older browsers ask only when returnValue is set.
  event.returnValue = ''
}

/**
 * Install the one beforeunload listener; a second install is a no-op. Returns
 * the uninstall (for tests; the app keeps it for its life).
 */
export function installReloadGuard(): () => void {
  if (installed) return () => {}
  installed = true
  window.addEventListener('beforeunload', onBeforeUnload)
  return () => {
    window.removeEventListener('beforeunload', onBeforeUnload)
    installed = false
  }
}
