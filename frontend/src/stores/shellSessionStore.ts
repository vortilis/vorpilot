/**
 * ShellSessionStore - PTY session lifecycle management
 *
 * Decouples PTY sessions from UI component lifecycle.
 * Sessions survive component unmount (e.g., dock position change).
 *
 * Lifecycle:
 * - Tab open: no session yet
 * - ShellPanel mount: ensureSession() + attach()
 * - Position change: detach() → session survives → attach()
 * - Tab close: destroySession()
 *
 * TUI apps (vim, htop) survive position changes because:
 * 1. PTY stays alive during detach
 * 2. On reattach, resize triggers SIGWINCH
 * 3. TUI app redraws to new terminal size
 */
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { CreateShell, CloseShell, SendShellInput, ResizeShell } from '../../wailsjs/go/backend/ScoutBackend'
import { EventsOn, EventsOff } from '../../wailsjs/runtime/runtime'
import { nanoid } from 'nanoid'

// ═══════════════════════════════════════════════════════════════════════════
// Types
// ═══════════════════════════════════════════════════════════════════════════

export type SessionStatus = 'starting' | 'running' | 'closed' | 'error'

export interface ShellSession {
  sessionId: string
  tabId: string
  clusterName: string
  kubeContext: string
  status: SessionStatus
}

export interface SessionCallbacks {
  onData: (data: Uint8Array) => void
  onExit: () => void
  onError: (err: string) => void
}

// ═══════════════════════════════════════════════════════════════════════════
// Store
// ═══════════════════════════════════════════════════════════════════════════

export const useShellSessionStore = defineStore('shellSession', () => {
  // Session storage: tabId → session
  const sessions = ref<Map<string, ShellSession>>(new Map())

  // Attached callbacks: tabId → callbacks
  const attachedCallbacks = ref<Map<string, SessionCallbacks>>(new Map())

  // Global event listener cleanup
  let globalListenersSetup = false

  // ─────────────────────────────────────────────────────────────────────────
  // Global Event Handlers
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Setup global Wails event listeners (once)
   * Routes events to appropriate callbacks by sessionId
   */
  function setupGlobalListeners() {
    if (globalListenersSetup) return
    globalListenersSetup = true

    // Handle PTY output
    EventsOn('shell:output', (event: { sessionId: string; data: number[] }) => {
      const session = findSessionById(event.sessionId)
      if (!session) return

      const callbacks = attachedCallbacks.value.get(session.tabId)
      if (callbacks) {
        const data = new Uint8Array(event.data)
        callbacks.onData(data)
      }
    })

    // Handle PTY exit
    EventsOn('shell:exit', (event: { sessionId: string }) => {
      const session = findSessionById(event.sessionId)
      if (!session) return

      session.status = 'closed'
      // Trigger Vue reactivity
      sessions.value.set(session.tabId, { ...session })
      const callbacks = attachedCallbacks.value.get(session.tabId)
      if (callbacks) {
        callbacks.onExit()
      }
    })

    // Handle PTY error
    EventsOn('shell:error', (event: { sessionId: string; error: string }) => {
      const session = findSessionById(event.sessionId)
      if (!session) return

      session.status = 'error'
      // Trigger Vue reactivity
      sessions.value.set(session.tabId, { ...session })
      const callbacks = attachedCallbacks.value.get(session.tabId)
      if (callbacks) {
        callbacks.onError(event.error)
      }
    })

    console.log('[ShellSessionStore] Global event listeners setup')
  }

  /**
   * Find session by Go sessionId
   */
  function findSessionById(sessionId: string): ShellSession | undefined {
    for (const session of sessions.value.values()) {
      if (session.sessionId === sessionId) {
        return session
      }
    }
    return undefined
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Session Management
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Ensure session exists for tab, create if needed
   */
  async function ensureSession(
    tabId: string,
    clusterName: string,
    kubeContext: string,
    size: { rows: number; cols: number },
    shell?: string
  ): Promise<ShellSession> {
    // Setup global listeners on first use
    setupGlobalListeners()

    // Check if session already exists
    const existing = sessions.value.get(tabId)
    if (existing && existing.status !== 'closed' && existing.status !== 'error') {
      console.log(`[ShellSessionStore] Session exists for tab ${tabId}: ${existing.sessionId}`)
      return existing
    }

    // Create new session
    const sessionId = nanoid()
    console.log(`[ShellSessionStore] Creating session for tab ${tabId}: ${sessionId}`)

    const session: ShellSession = {
      sessionId,
      tabId,
      clusterName,
      kubeContext,
      status: 'starting',
    }
    sessions.value.set(tabId, session)

    try {
      const resp = await CreateShell({
        sessionId,
        clusterName,
        kubeContext,
        shell: shell ?? '',
        rows: size.rows,
        cols: size.cols,
      })

      if (!resp.success) {
        session.status = 'error'
        // Trigger Vue reactivity by re-setting in Map
        sessions.value.set(tabId, { ...session })
        throw new Error(resp.error ?? 'Failed to create shell')
      }

      session.status = 'running'
      // Trigger Vue reactivity by re-setting in Map
      sessions.value.set(tabId, { ...session })
      console.log(`[ShellSessionStore] Session started: ${sessionId}`)
      return session
    } catch (err) {
      session.status = 'error'
      // Trigger Vue reactivity by re-setting in Map
      sessions.value.set(tabId, { ...session })
      console.error(`[ShellSessionStore] Failed to start session:`, err)
      throw err
    }
  }

  /**
   * Attach callbacks to receive session events
   * Call this when ShellPanel mounts
   */
  function attach(tabId: string, callbacks: SessionCallbacks): void {
    attachedCallbacks.value.set(tabId, callbacks)
    console.log(`[ShellSessionStore] Attached to tab ${tabId}`)
  }

  /**
   * Detach callbacks (session stays alive)
   * Call this when ShellPanel unmounts
   */
  function detach(tabId: string): void {
    attachedCallbacks.value.delete(tabId)
    console.log(`[ShellSessionStore] Detached from tab ${tabId}`)
  }

  /**
   * Check if session exists and is running
   */
  function hasActiveSession(tabId: string): boolean {
    const session = sessions.value.get(tabId)
    return session?.status === 'running'
  }

  /**
   * Get session for tab
   */
  function getSession(tabId: string): ShellSession | undefined {
    return sessions.value.get(tabId)
  }

  /**
   * Destroy session (close PTY)
   * Call this when tab is closed
   */
  async function destroySession(tabId: string): Promise<void> {
    const session = sessions.value.get(tabId)
    if (!session) return

    console.log(`[ShellSessionStore] Destroying session for tab ${tabId}: ${session.sessionId}`)

    // Remove from maps first
    sessions.value.delete(tabId)
    attachedCallbacks.value.delete(tabId)

    // Close PTY in Go
    if (session.sessionId && session.status === 'running') {
      try {
        await CloseShell(session.sessionId)
      } catch (err) {
        console.error(`[ShellSessionStore] Error closing session:`, err)
      }
    }
  }

  // ─────────────────────────────────────────────────────────────────────────
  // PTY Input / Resize
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Send input to PTY immediately.
   * No batching: PTY input must be low-latency for interactive TUI apps.
   * Batching caused vim cursor key lag and could split escape sequences.
   */
  function sendInput(tabId: string, data: Uint8Array): void {
    const session = sessions.value.get(tabId)
    if (!session || session.status !== 'running') return

    SendShellInput(session.sessionId, Array.from(data)).catch(err => {
      console.error(`[ShellSessionStore] Error sending input:`, err)
    })
  }

  /**
   * Resize PTY (triggers SIGWINCH)
   */
  async function resize(tabId: string, rows: number, cols: number): Promise<void> {
    const session = sessions.value.get(tabId)
    if (!session || session.status !== 'running') return

    try {
      await ResizeShell(session.sessionId, rows, cols)
    } catch (err) {
      console.error(`[ShellSessionStore] Error resizing:`, err)
    }
  }

  /**
   * Cleanup all sessions (app shutdown)
   */
  async function cleanup(): Promise<void> {
    console.log(`[ShellSessionStore] Cleanup: ${sessions.value.size} sessions`)

    const promises: Promise<void>[] = []
    for (const tabId of sessions.value.keys()) {
      promises.push(destroySession(tabId))
    }
    await Promise.all(promises)

    // Remove global listeners
    if (globalListenersSetup) {
      EventsOff('shell:output')
      EventsOff('shell:exit')
      EventsOff('shell:error')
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
    hasActiveSession,
    getSession,
    destroySession,

    // PTY operations
    sendInput,
    resize,

    // Cleanup
    cleanup,
  }
})
