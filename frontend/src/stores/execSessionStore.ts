/**
 * execSessionStore - Manages container exec session lifecycle
 *
 * Pattern from shellSessionStore (local-shell feature).
 * Sessions survive component unmount to handle dock position changes.
 *
 * Key concepts:
 * - ensureSession(): Creates session if needed, reuses existing
 * - attach(): Registers callbacks for events
 * - detach(): Unregisters callbacks, session stays alive
 * - destroySession(): Actually closes the exec session (on tab close)
 * - disconnectSession(): Closes backend session, resets to 'idle' (tab preserved)
 *
 * Shell choice: the default, Auto, runs /bin/sh choosing bash where
 * present, in one session. A missing shell (a "no such file" error, or exit
 * 126/127 of an explicit /bin/bash) within the first seconds reconnects once
 * with fallbackShell: Auto → /bin/bash, /bin/bash → /bin/sh. One fallback per
 * open: an image with no shell at all ends in an error after two sessions.
 *
 * Performance optimizations:
 * - shallowRef for Maps: prevents Vue deep reactivity overhead
 * - sessionIdToTabId: O(1) reverse lookup instead of O(n) iteration
 * - In-place status updates: avoids object spread on every status change
 */
import { defineStore } from 'pinia'
import { shallowRef, markRaw, triggerRef } from 'vue'
import { useScoutClient, isWailsMode } from '@/services/scoutClient'
import { useNotificationStore } from '@/stores/notificationStore'
import type {
  ExecOutput,
  TerminalSize,
  ExitEvent,
  ExecErrorEvent,
} from '@/services/adapters/types'
import type { ResourceRef } from '@/stores/bottomPanelStore'
import { ExecInputQueue } from './execInputQueue'

// ═══════════════════════════════════════════════════════════════════════════
// Types
// ═══════════════════════════════════════════════════════════════════════════

export type ExecSessionStatus = 'idle' | 'connecting' | 'connected' | 'closed' | 'error'

/**
 * The default exec shell: bash where the image has it, sh otherwise,
 * chosen inside one session. Trying /bin/bash and then /bin/sh opened, closed
 * and reopened a session on every image without bash.
 */
export const AUTO_SHELL = 'auto'
// `exec /bin/sh`, not `exec sh`: /bin/sh exists (it runs this), while PATH
// may not lead to it.
const AUTO_SHELL_COMMAND = ['/bin/sh', '-c', 'command -v bash >/dev/null 2>&1 && exec bash || exec /bin/sh']

/** The command a shell choice runs in the container. */
export function shellCommand(shell: string): string[] {
  return shell === AUTO_SHELL ? [...AUTO_SHELL_COMMAND] : [shell]
}

/**
 * The shell to try when a choice is missing from the image: Auto needs /bin/sh,
 * so bash; bash, sh. None for any other choice.
 */
export function fallbackShell(shell: string): string | null {
  if (shell === AUTO_SHELL) return '/bin/bash'
  if (shell === '/bin/bash') return '/bin/sh'
  return null
}

export interface ExecSession {
  tabId: string
  sessionId: string
  status: ExecSessionStatus
  resource: ResourceRef
  shell: string
  error?: string
  createdAt?: number
  /** This open already fell back to another shell; it does not fall back again. */
  fellBack?: boolean
}

export interface ExecSessionCallbacks {
  onData: (data: Uint8Array) => void
  onExit?: (event: ExitEvent) => void
  onError?: (event: ExecErrorEvent) => void
  onStateChange?: (status: string) => void
}

// ═══════════════════════════════════════════════════════════════════════════
// Store
// ═══════════════════════════════════════════════════════════════════════════

export const useExecSessionStore = defineStore('execSession', () => {
  const client = useScoutClient()
  const notify = useNotificationStore()

  // FIX #4: Use shallowRef instead of ref for Maps
  // Reason: ref() makes Map deeply reactive, triggering updates on any nested change.
  // shallowRef only tracks .value replacement, reducing reactivity overhead.
  // We manually call triggerRef() when we need Vue to see changes.
  const sessions = shallowRef<Map<string, ExecSession>>(new Map())

  // FIX #4: shallowRef for callbacks Map (same reason)
  const attachedCallbacks = shallowRef<Map<string, ExecSessionCallbacks>>(new Map())

  // FIX #1: Reverse lookup Map for O(1) sessionId → tabId resolution
  // Reason: findTabBySessionId() was iterating all sessions on every output event.
  // With high-frequency terminal output, this caused main thread blocking.
  const sessionIdToTabId = new Map<string, string>()

  // Unsubscribe functions: sessionId → cleanup
  const unsubscribeFns = new Map<string, () => void>()
  const inputQueues = new Map<string, ExecInputQueue>()

  // Shell fallback: max session age (ms) to consider exit 127 as "shell not found"
  const SHELL_FALLBACK_MAX_AGE = 5000
  const EXEC_CLOSE_TIMEOUT_MS = 7000

  let globalListenersSetup = false

  // FIX #5: Cache Wails runtime module reference
  // Reason: Dynamic import() in hot path (event handler) caused async delays.
  // We cache the module after first import for synchronous access.
  let wailsRuntime: { EventsOn: typeof import('../../wailsjs/runtime/runtime').EventsOn; EventsOff: typeof import('../../wailsjs/runtime/runtime').EventsOff } | null = null

  // ─────────────────────────────────────────────────────────────────────────
  // Global Event Listeners (Wails mode)
  // ─────────────────────────────────────────────────────────────────────────

  function setupGlobalListeners() {
    if (globalListenersSetup || !isWailsMode) return
    globalListenersSetup = true

    // FIX #5: Import once and cache for later use
    // Reason: Avoids repeated dynamic import() calls in cleanup()
    import('../../wailsjs/runtime/runtime').then((runtime) => {
      wailsRuntime = runtime

      // Route output events to appropriate callbacks
      runtime.EventsOn('scout:exec:output', (event: { sessionId: string; output: ExecOutput }) => {
        // FIX #1: O(1) lookup instead of O(n) iteration
        const tabId = sessionIdToTabId.get(event.sessionId)
        if (!tabId || !isCurrentSession(tabId, event.sessionId)) return

        // A detached tab (collapsed panel) has no callbacks, but its session
        // status must still follow the stream: a stale `connected` would be
        // reused over a dead session when the panel opens again.
        const callbacks = attachedCallbacks.value.get(tabId)
        const output = event.output

        // FIX #2: Convert []int (from Go JSON) to Uint8Array
        // Wails serializes Go's []int as number[], but types.ts declares Uint8Array.
        // We need explicit cast through unknown to satisfy TypeScript.
        if (output.stdout) {
          // output.stdout comes as number[] from Go's []int JSON serialization
          callbacks?.onData(Uint8Array.from(output.stdout as unknown as number[]))
        }
        if (output.stderr) {
          callbacks?.onData(Uint8Array.from(output.stderr as unknown as number[]))
        }
        if (output.exit) {
          // Shell fallback: detect "command not found" early and auto-reconnect
          if (shouldFallbackShell(tabId, output.exit.exitCode)) {
            handleShellFallback(tabId).catch(console.error)
            return // Don't propagate exit — reconnecting with fallback shell
          }
          updateSessionStatus(tabId, 'closed')
          callbacks?.onExit?.(output.exit)
        }
        if (output.error) {
          // Shell fallback: detect "bash not found" from inline error events
          if (!output.error.recoverable &&
              isShellNotFoundError(output.error.message) &&
              isEligibleForShellFallback(tabId)) {
            handleShellFallback(tabId).catch(console.error)
            return
          }
          // Scout ends the output stream after any ErrorEvent.
          // `recoverable` only hints that a new session may work, so the
          // session leaves `connected` and offers Reconnect either way.
          updateSessionStatus(tabId, 'error', output.error.message)
          callbacks?.onError?.(output.error)
        }
        if (output.state) {
          callbacks?.onStateChange?.(output.state.status)
        }
      })

      runtime.EventsOn('scout:exec:error', (event: { sessionId: string; error: string }) => {
        // FIX #1: O(1) lookup
        const tabId = sessionIdToTabId.get(event.sessionId)
        if (!tabId || !isCurrentSession(tabId, event.sessionId)) return
        // The end of a stream whose session already ended (exit or error
        // event) is not a new failure: it must not turn `closed` into `error`.
        if (sessions.value.get(tabId)?.status !== 'connected') return

        // Shell fallback: detect "bash not found" from exec stream errors
        if (isShellNotFoundError(event.error) && isEligibleForShellFallback(tabId)) {
          handleShellFallback(tabId).catch(console.error)
          return
        }

        updateSessionStatus(tabId, 'error', event.error)
        const callbacks = attachedCallbacks.value.get(tabId)
        callbacks?.onError?.({
          errorCode: 'STREAM_INTERRUPTED',
          message: event.error,
          recoverable: false,
        })
      })
    })

    console.log('[ExecSessionStore] Global event listeners setup')
  }

  // FIX #4: In-place mutation with manual trigger instead of object spread
  // Reason: {...session, status} creates new object on every status change.
  // With shallowRef, we mutate in place and call triggerRef() only when needed.
  //
  // Trigger Vue reactivity for ALL state changes (not just connecting/connected/error).
  // 'closed' and 'idle' also affect UI button visibility (e.g. Disconnect button).
  function updateSessionStatus(tabId: string, status: ExecSessionStatus, error?: string) {
    const session = sessions.value.get(tabId)
    if (!session) return

    if (status !== 'connected') closeInputQueue(session.sessionId)

    // Mutate in place - no new object allocation
    session.status = status
    session.error = error

    // Trigger Vue reactivity for all UI-visible state changes
    triggerRef(sessions)
  }

  // sessionIdToTabId keeps entries of ended sessions until the tab closes, so a
  // late event of a replaced session is matched against the tab's current
  // session before it touches that session's state.
  function isCurrentSession(tabId: string, sessionId: string): boolean {
    return sessions.value.get(tabId)?.sessionId === sessionId
  }

  function closeInputQueue(sessionId: string) {
    const queue = inputQueues.get(sessionId)
    if (!queue) return
    queue.close()
    inputQueues.delete(sessionId)
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Shell Fallback
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Check if session is eligible for shell fallback (a shell with a fallback, young session).
   */
  function isEligibleForShellFallback(tabId: string): boolean {
    const session = sessions.value.get(tabId)
    if (!session) return false
    if (session.status !== 'connected' || !session.sessionId) return false
    if (session.fellBack || fallbackShell(session.shell) === null) return false
    if (!session.createdAt || (Date.now() - session.createdAt > SHELL_FALLBACK_MAX_AGE)) return false
    return true
  }

  /**
   * Check if exit code indicates "command not found".
   */
  function shouldFallbackShell(tabId: string, exitCode: number): boolean {
    // Only an explicit /bin/bash: under Auto the code comes from inside the
    // shell (a user's quick exit), not from a missing binary.
    return (exitCode === 127 || exitCode === 126) &&
      sessions.value.get(tabId)?.shell === '/bin/bash' &&
      isEligibleForShellFallback(tabId)
  }

  /**
   * Check if error message indicates shell not found (OCI/K8s errors).
   */
  function isShellNotFoundError(error: string): boolean {
    const lower = error.toLowerCase()
    return lower.includes('no such file or directory') ||
           lower.includes('executable file not found') ||
           lower.includes('not found in $path')
  }

  /**
   * Handle shell fallback: close the session, reconnect with the fallback shell.
   * Called reactively when the shell is missing (exit 127, "no such file")
   * shortly after creation.
   */
  async function handleShellFallback(tabId: string): Promise<void> {
    const session = sessions.value.get(tabId)
    if (!session || !isEligibleForShellFallback(tabId)) return
    const nextShell = fallbackShell(session.shell)
    if (!nextShell) return

    console.log(`[ExecSessionStore] Shell fallback: ${session.shell} → ${nextShell} for tab ${tabId}`)

    // Make fallback ineligible before awaiting Close: two exit/error callbacks
    // must not create two replacement sessions.
    const oldSessionId = session.sessionId
    session.sessionId = ''
    session.status = 'connecting'
    session.shell = nextShell
    session.fellBack = true
    triggerRef(sessions)
    closeInputQueue(oldSessionId)
    sessionIdToTabId.delete(oldSessionId)
    const oldUnsub = unsubscribeFns.get(oldSessionId)
    if (oldUnsub) {
      unsubscribeFns.delete(oldSessionId)
    }
    try {
      let closed
      try {
        closed = await closeBackendSession(oldSessionId)
      } finally {
        // A watch cancellation unregisters the Scout session. Close it first
        // so fallback cannot turn a valid shell exit into a NotFound failure.
        oldUnsub?.()
      }
      if (!closed?.success) {
        throw new Error(closed?.message || 'Failed to close previous exec session')
      }
      if (!ownsConnectingSession(tabId, session)) return

      const resp = await client.createExecSession?.({
        clusterId: session.resource.clusterId,
        namespace: session.resource.namespace,
        podName: session.resource.name,
        container: session.resource.container,
        command: shellCommand(nextShell),
        tty: true,
        initialSize: { rows: 24, cols: 80 },
      })

      if (!ownsConnectingSession(tabId, session)) {
        if (resp?.status === 'READY' && resp.sessionId) {
          await closeUnclaimedSession(resp.sessionId)
        }
        return
      }

      if (!resp || resp.status === 'ERROR') {
        const message = resp?.message ?? 'No shell available in container'
        updateSessionStatus(tabId, 'error', message)
        notify.addNotification({
          id: crypto.randomUUID(),
          type: 'error',
          title: 'Exec connection failed',
          message,
          createdAt: Date.now(),
          dismissed: false,
        })
        return
      }

      // Start watching before exposing the session to UI state. Defensive: an
      // adapter whose watch fails synchronously gets the new session closed
      // and never shown (neither adapter throws here today; a gRPC-Web watch
      // fails asynchronously, as a STREAM_INTERRUPTED event).
      try {
        startWatchingOutput(tabId, resp.sessionId)
      } catch (error) {
        await closeUnclaimedSession(resp.sessionId)
        throw error
      }

      // Update session with new sessionId
      session.sessionId = resp.sessionId
      session.status = 'connected'
      session.createdAt = Date.now()
      sessionIdToTabId.set(resp.sessionId, tabId)
      triggerRef(sessions)

      console.log(`[ExecSessionStore] Fallback connected: ${resp.sessionId} (${nextShell})`)
    } catch (err) {
      if (!ownsConnectingSession(tabId, session)) return
      const message = err instanceof Error ? err.message : 'Fallback shell failed'
      updateSessionStatus(tabId, 'error', message)
      notify.addNotification({
        id: crypto.randomUUID(),
        type: 'error',
        title: 'Exec fallback failed',
        message,
        createdAt: Date.now(),
        dismissed: false,
      })
    }
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Output Watching
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Start watching output for a session.
   * Wails mode: starts backend watcher, events routed through global handler.
   * gRPC-Web mode: subscribes to output stream with per-session callback.
   */
  function startWatchingOutput(tabId: string, sessionId: string) {
    if (isWailsMode) {
      // FIX #5: One-time import per session, not per event
      import('../../wailsjs/go/backend/ScoutBackend').then(({ WatchExecOutput }) => {
        WatchExecOutput(sessionId).catch(console.error)
      })
    } else {
      const unsubscribe = client.watchExecOutput?.(sessionId, (output) => {
        if (!isCurrentSession(tabId, sessionId)) return
        // Status follows the stream even for a detached tab (see the Wails
        // handler above); only delivery needs attached callbacks.
        const callbacks = attachedCallbacks.value.get(tabId)

        if (output.stdout) callbacks?.onData(output.stdout)
        if (output.stderr) callbacks?.onData(output.stderr)
        if (output.exit) {
          // Shell fallback detection (same logic as Wails global handler)
          if (shouldFallbackShell(tabId, output.exit.exitCode)) {
            handleShellFallback(tabId).catch(console.error)
            return
          }
          updateSessionStatus(tabId, 'closed')
          callbacks?.onExit?.(output.exit)
        }
        if (output.error) {
          if (!output.error.recoverable &&
              isShellNotFoundError(output.error.message) &&
              isEligibleForShellFallback(tabId)) {
            handleShellFallback(tabId).catch(console.error)
            return
          }
          // Terminal regardless of `recoverable`; see the Wails handler above.
          updateSessionStatus(tabId, 'error', output.error.message)
          callbacks?.onError?.(output.error)
        }
        if (output.state) {
          callbacks?.onStateChange?.(output.state.status)
        }
      })
      if (unsubscribe) {
        unsubscribeFns.set(sessionId, unsubscribe)
      }
    }
  }

  async function closeBackendSession(sessionId: string): Promise<{ success: boolean; message?: string }> {
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    const timeout = new Promise<never>((_, reject) => {
      timer = setTimeout(() => {
        reject(new Error('Exec session close timed out'))
        controller.abort()
      }, EXEC_CLOSE_TIMEOUT_MS)
    })
    try {
      const closing = client.closeExecSession?.(sessionId, controller.signal)
      if (!closing) throw new Error('Exec session close is unavailable')
      return await Promise.race([closing, timeout])
    } finally {
      if (timer) clearTimeout(timer)
    }
  }

  async function closeUnclaimedSession(sessionId: string): Promise<void> {
    try {
      const closed = await closeBackendSession(sessionId)
      if (!closed?.success) {
        console.warn('[ExecSessionStore] Unclaimed exec session was not closed:', closed?.message)
      }
    } catch (error) {
      console.warn('[ExecSessionStore] Failed to close unclaimed exec session:', error)
    }
  }

  function ownsConnectingSession(tabId: string, session: ExecSession): boolean {
    return sessions.value.get(tabId) === session && session.status === 'connecting'
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Session Management
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Ensure session exists for tab, create if needed.
   * Returns existing session or creates new one.
   *
   * Shell fallback (fallbackShell: Auto → bash, bash → sh) works at two levels:
   * 1. createExecSession ERROR (OCI "no such file or directory") → retry loop
   * 2. exit 127 in output stream (if create succeeded) → reactive fallback
   * Auto picks bash or sh inside one session, so a fallback means the image
   * has no /bin/sh at all.
   */
  async function ensureSession(
    tabId: string,
    resource: ResourceRef,
    shell: string,
    initialSize?: TerminalSize
  ): Promise<ExecSession | null> {
    setupGlobalListeners()

    // Check for existing connected session
    const existing = sessions.value.get(tabId)
    if (existing && existing.status === 'connected') {
      return existing
    }

    // Shell fallback list: the requested shell, then its fallback if it has one
    const next = fallbackShell(shell)
    const shellsToTry = next ? [shell, next] : [shell]

    // Create new session (status: connecting)
    const session: ExecSession = {
      tabId,
      sessionId: '',
      status: 'connecting',
      resource,
      shell,
      createdAt: Date.now(),
    }
    sessions.value.set(tabId, session)
    triggerRef(sessions) // Manual trigger for shallowRef

    try {
      let lastError: string | undefined

      for (let i = 0; i < shellsToTry.length; i++) {
        const tryShell = shellsToTry[i]
        const isLastShell = i === shellsToTry.length - 1

        const resp = await client.createExecSession?.({
          clusterId: resource.clusterId,
          namespace: resource.namespace,
          podName: resource.name,
          container: resource.container,
          command: shellCommand(tryShell),
          tty: true,
          initialSize: initialSize ?? { rows: 24, cols: 80 },
        })

        if (!ownsConnectingSession(tabId, session)) {
          if (resp?.status === 'READY' && resp.sessionId) {
            await closeUnclaimedSession(resp.sessionId)
          }
          return null
        }

        if (!resp || resp.status === 'ERROR') {
          lastError = resp?.message ?? 'Failed to create session'
          if (!isLastShell) {
            console.log(`[ExecSessionStore] ${tryShell} not available, trying fallback...`)
            continue
          }
          // Last shell failed — report error
          updateSessionStatus(tabId, 'error', lastError)
          notify.addNotification({
            id: crypto.randomUUID(),
            type: 'error',
            title: 'Exec connection failed',
            message: lastError,
            createdAt: Date.now(),
            dismissed: false,
          })
          return null
        }

        // Start watching before exposing the session to UI state. Defensive:
        // an adapter whose watch fails synchronously gets the new session
        // closed and never shown (neither adapter throws here today). Watch
        // registration is synchronous, so nothing interleaves with the
        // following store updates on this JS turn.
        try {
          startWatchingOutput(tabId, resp.sessionId)
        } catch (error) {
          await closeUnclaimedSession(resp.sessionId)
          throw error
        }

        // Success — register session
        // FIX #1: Register reverse lookup for O(1) access
        sessionIdToTabId.set(resp.sessionId, tabId)

        // Update session in place (already in Map)
        session.sessionId = resp.sessionId
        session.status = 'connected'
        session.shell = tryShell
        session.fellBack = i > 0
        session.createdAt = Date.now()
        triggerRef(sessions) // Manual trigger for shallowRef

        console.log(`[ExecSessionStore] Session connected: ${resp.sessionId} (${tryShell})`)
        return session
      }

      // Should not reach here, but handle gracefully
      updateSessionStatus(tabId, 'error', lastError ?? 'No shell available')
      return null
    } catch (err) {
      if (!ownsConnectingSession(tabId, session)) return null
      const message = err instanceof Error ? err.message : 'Unknown error'
      updateSessionStatus(tabId, 'error', message)
      notify.addNotification({
        id: crypto.randomUUID(),
        type: 'error',
        title: 'Exec connection failed',
        message,
        createdAt: Date.now(),
        dismissed: false,
      })
      return null
    }
  }

  /**
   * Attach callbacks for session events.
   * Called on component mount.
   */
  function attach(tabId: string, callbacks: ExecSessionCallbacks) {
    attachedCallbacks.value.set(tabId, markRaw(callbacks))
    // No triggerRef needed - callbacks Map is internal, not rendered
    console.log(`[ExecSessionStore] Attached to tab ${tabId}`)
  }

  /**
   * Detach callbacks without closing session.
   * Called on component unmount (e.g., dock position change).
   */
  function detach(tabId: string) {
    attachedCallbacks.value.delete(tabId)
    console.log(`[ExecSessionStore] Detached from tab ${tabId}`)
    // Don't close session! It survives unmount.
  }

  /**
   * Destroy session completely.
   * Called only when tab is closed.
   */
  async function destroySession(tabId: string) {
    const session = sessions.value.get(tabId)
    if (!session) return

    console.log(`[ExecSessionStore] Destroying session for tab ${tabId}: ${session.sessionId}`)

    // Clear callbacks
    attachedCallbacks.value.delete(tabId)

    // FIX #1: Remove reverse lookup entry
    if (session.sessionId) {
      sessionIdToTabId.delete(session.sessionId)
      closeInputQueue(session.sessionId)
    }

    // Keep the watch alive until Close reaches Scout: cancelling the watch
    // unregisters the backend session and would make Close return NotFound.
    const unsubscribe = unsubscribeFns.get(session.sessionId)
    if (unsubscribe) {
      unsubscribeFns.delete(session.sessionId)
    }

    // Remove ownership before awaiting Close so pending Create/fallback cannot
    // revive this tab while its backend teardown is still in flight.
    if (sessions.value.get(tabId) === session) {
      sessions.value.delete(tabId)
      triggerRef(sessions)
    }

    // Close session on backend
    if (session.sessionId) {
      try {
        const closed = await closeBackendSession(session.sessionId)
        if (!closed?.success) throw new Error(closed?.message || 'Exec session close failed')
      } catch (error) {
        console.warn('[ExecSessionStore] Failed to close exec session during tab removal:', error)
      } finally {
        unsubscribe?.()
      }
    } else {
      unsubscribe?.()
    }
  }

  /**
   * Disconnect from active session while preserving the session entry in the map.
   *
   * Unlike destroySession (which removes from the map), this resets status to
   * 'idle' so the user can change container/shell and reconnect. Terminal output
   * is preserved in the xterm buffer for reference.
   *
   * Called by the explicit "Disconnect" button in ExecPanel toolbar.
   */
  async function disconnectSession(tabId: string, writeToTerminal?: (msg: string) => void) {
    const session = sessions.value.get(tabId)
    if (!session) return

    console.log(`[ExecSessionStore] Disconnecting session for tab ${tabId}: ${session.sessionId}`)

    const sessionId = session.sessionId
    closeInputQueue(sessionId)

    // Remove reverse lookup so no further output events reach this tab
    if (sessionId) {
      sessionIdToTabId.delete(sessionId)
    }

    // Do not cancel the gRPC-Web output stream before Close: Scout unregisters
    // the session when its watch is cancelled.
    const unsubscribe = unsubscribeFns.get(sessionId)
    if (unsubscribe) {
      unsubscribeFns.delete(sessionId)
    }

    // Invalidate the local session before awaiting backend Close. A delayed
    // fallback/Create response must not reconnect an explicitly idle tab.
    session.sessionId = ''
    updateSessionStatus(tabId, 'idle')

    // Close backend session
    let closeError: string | undefined
    if (sessionId) {
      try {
        const closed = await closeBackendSession(sessionId)
        if (!closed?.success) throw new Error(closed?.message || 'Exec session close failed')
      } catch (e) {
        console.error('[execSessionStore] Failed to close exec session:', e)
        closeError = e instanceof Error ? e.message : 'Exec session close failed'
      } finally {
        unsubscribe?.()
      }
    } else {
      unsubscribe?.()
    }

    if (sessions.value.get(tabId) !== session || session.status !== 'idle') return
    if (closeError) {
      updateSessionStatus(tabId, 'error', closeError)
      writeToTerminal?.(`\r\n[Disconnect failed: ${closeError}]\r\n`)
      return
    }

    // Write separator message to terminal so the user sees the disconnect boundary
    if (writeToTerminal) {
      writeToTerminal('\r\n[Disconnected]\r\n')
    }

    // The idle entry keeps resource/shell intact for an explicit reconnect.
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Input Operations
  // ─────────────────────────────────────────────────────────────────────────

  function getInputQueue(tabId: string, sessionId: string): ExecInputQueue {
    let queue = inputQueues.get(sessionId)
    if (queue) return queue

    queue = new ExecInputQueue(
      sessionId,
      (request, signal) => {
        if (!client.sendExecInput) throw new Error('Exec input is unavailable')
        return client.sendExecInput(request, signal)
      },
      (message) => {
        inputQueues.delete(sessionId)
        const current = sessions.value.get(tabId)
        if (!current || current.sessionId !== sessionId) return

        sessionIdToTabId.delete(sessionId)
        const unsubscribe = unsubscribeFns.get(sessionId)
        unsubscribeFns.delete(sessionId)
        current.sessionId = ''
        updateSessionStatus(tabId, 'error', message)
        attachedCallbacks.value.get(tabId)?.onError?.({
          errorCode: 'STREAM_INTERRUPTED',
          message,
          recoverable: false,
        })
        notify.addNotification({
          id: crypto.randomUUID(),
          type: 'error',
          title: 'Exec input failed',
          message,
          createdAt: Date.now(),
          dismissed: false,
        })
        void closeBackendSession(sessionId)
          .catch((error: unknown) => {
            console.error('[ExecSessionStore] Failed to close exec session after input error:', error)
          })
          .finally(() => unsubscribe?.())
      },
    )
    inputQueues.set(sessionId, queue)
    return queue
  }

  /** Queue unary requests in terminal order, with bounded buffering. */
  function sendData(tabId: string, data: Uint8Array) {
    const session = sessions.value.get(tabId)
    if (!session || session.status !== 'connected') return
    getInputQueue(tabId, session.sessionId).enqueueData(data)
  }

  /**
   * Send terminal resize event.
   */
  function sendResize(tabId: string, size: TerminalSize) {
    const session = sessions.value.get(tabId)
    if (!session || session.status !== 'connected') return

    getInputQueue(tabId, session.sessionId).enqueueResize(size)
  }

  /**
   * Send control signal (SIGINT, etc.)
   */
  function sendSignal(tabId: string, signal: 'SIGINT' | 'SIGTERM' | 'SIGKILL') {
    const session = sessions.value.get(tabId)
    if (!session || session.status !== 'connected') return

    getInputQueue(tabId, session.sessionId).enqueueSignal(signal)
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Query Methods
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Get session for tab.
   */
  function getSession(tabId: string): ExecSession | undefined {
    return sessions.value.get(tabId)
  }

  /**
   * Check if session exists and is connected.
   */
  function hasActiveSession(tabId: string): boolean {
    const session = sessions.value.get(tabId)
    return session?.status === 'connected'
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Cleanup
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Cleanup all sessions (app shutdown).
   */
  async function cleanup(): Promise<void> {
    console.log(`[ExecSessionStore] Cleanup: ${sessions.value.size} sessions`)

    const promises: Promise<void>[] = []
    for (const tabId of sessions.value.keys()) {
      promises.push(destroySession(tabId))
    }
    await Promise.all(promises)

    // FIX #1: Clear reverse lookup map
    sessionIdToTabId.clear()
    for (const queue of inputQueues.values()) queue.close()
    inputQueues.clear()

    // FIX #5: Use cached runtime reference instead of dynamic import
    if (globalListenersSetup && isWailsMode && wailsRuntime) {
      wailsRuntime.EventsOff('scout:exec:output')
      wailsRuntime.EventsOff('scout:exec:error')
      wailsRuntime = null
      globalListenersSetup = false
    }
  }

  return {
    // State (readonly)
    sessions,

    // Session management
    ensureSession,
    attach,
    detach,
    destroySession,
    disconnectSession,
    hasActiveSession,
    getSession,

    // Input operations
    sendData,
    sendResize,
    sendSignal,

    // Cleanup
    cleanup,
  }
})
