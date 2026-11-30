/**
 * wails-listeners.ts — removing Wails runtime event listeners safely.
 *
 * The runtime's notifyListeners (Wails v2.11.0,
 * internal/frontend/runtime/desktop/events.js) snapshots a channel's listener
 * list before dispatching an event and writes the snapshot back afterwards. A
 * listener removed while that channel is being dispatched — a summary or error
 * handler finishing its own operation, a consumer unsubscribing from inside
 * onStreamEnd — is therefore put back, and lives for the rest of the process.
 * On a shared channel (node actions; scout:exec:output, which
 * the file browser's listFiles / deleteFiles end from their own exit event) it
 * also fires again for every later event — a finished operation's callbacks,
 * or a dead listing's handler on every terminal's output.
 *
 * The adapters (wails-actions, wails-sessions, wails-discovery, wails-files)
 * remove per-call listeners through cancelListenersLater (one microtask after
 * the dispatch) and keep a flag that makes their handlers ignore what arrives
 * before the deferred removal. watchClusters defers its onStreamEnd instead;
 * watchResources defers EventsOff the same way. Store-level listeners that
 * live for the whole app (execSessionStore, shellSessionStore) never detach.
 */

/** Remove listeners (EventsOn cancel functions) once the current dispatch is over. */
export function cancelListenersLater(...cancels: Array<() => void>): void {
  queueMicrotask(() => {
    for (const cancel of cancels) cancel()
  })
}
