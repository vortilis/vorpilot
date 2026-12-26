/**
 * XtermStore - Persistent terminal instance management
 *
 * Keeps Terminal instances alive across component mount/unmount cycles.
 * Solves the "blank screen" problem when dock position changes.
 *
 * Lifecycle:
 * - attach(tabId, container): create or re-attach terminal to container
 * - detach(tabId): remove from DOM but keep instance alive
 * - destroy(tabId): dispose terminal completely (tab close)
 *
 * Key insight: Terminal.element can be moved between containers
 * without losing scrollback buffer. It is fitted once the new place has its
 * final size, never while the panel still slides open.
 *
 * Performance optimizations:
 * - Flow control: backpressure watermarks prevent unbounded render queue
 * - Resize debounce: 100ms debounce prevents rapid reflow
 * - fitIfNeeded: skip fit() if dimensions unchanged
 */
import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { WebLinksAddon } from '@xterm/addon-web-links'
import { ClipboardAddon } from '@xterm/addon-clipboard'
import { Unicode11Addon } from '@xterm/addon-unicode11'
import { useThemeStore } from '@/stores/themeStore'
import { getXtermTheme } from '@/config/xtermThemes'
import { isMac } from '@/composables/usePlatform'
import { FlowControl, type IFlowControl } from '@/lib/xtermFlowControl'

// ═══════════════════════════════════════════════════════════════════════════
// Types
// ═══════════════════════════════════════════════════════════════════════════

export interface TerminalCallbacks {
  onData?: (data: string) => void
  onBinary?: (data: string) => void   // raw binary escape sequences
  onResize?: (cols: number, rows: number) => void
  /** Called on double-tap Escape (for closing panel) */
  onDoubleEscape?: () => void
}

// Double-tap Escape detection
const DOUBLE_TAP_THRESHOLD = 300 // ms

// ═══════════════════════════════════════════════════════════════════════════
// Terminal Query Stripping
// ═══════════════════════════════════════════════════════════════════════════

/**
 * Strip terminal queries that cause race conditions in Wails WKWebView.
 *
 * vim 9.x sends DA2 (\e[>c) and DSR (\e[6n) at startup and waits for responses.
 * Response round-trip: xterm.js → onData → JS→Go (WKWebView) → PTY → vim.
 * In WKWebView production mode the latency is variable — when the response
 * arrives after vim's timeout, it's interpreted as phantom keystrokes,
 * breaking vim's UI. htop/nano don't send these queries and are unaffected.
 *
 * Fix: strip queries from PTY output before they reach xterm.js.
 * xterm.js never sees them → never responds → no race condition.
 * Same effect as vim's `set t_RV= t_u7=`.
 */
function stripTerminalQueries(data: Uint8Array): Uint8Array {
  // Fast path: no ESC byte → no queries possible
  if (data.indexOf(0x1b) === -1) return data

  // Scan for DA2 (\e[>c) or DSR (\e[6n)
  let hasQuery = false
  for (let i = 0; i <= data.length - 4; i++) {
    if (data[i] === 0x1b && data[i + 1] === 0x5b &&
        ((data[i + 2] === 0x3e && data[i + 3] === 0x63) ||   // \e[>c (DA2)
         (data[i + 2] === 0x36 && data[i + 3] === 0x6e))) {  // \e[6n (DSR)
      hasQuery = true
      break
    }
  }
  if (!hasQuery) return data

  // Copy bytes, skipping matched 4-byte sequences
  const result = new Uint8Array(data.length)
  let w = 0
  for (let i = 0; i < data.length; i++) {
    if (i <= data.length - 4 &&
        data[i] === 0x1b && data[i + 1] === 0x5b &&
        ((data[i + 2] === 0x3e && data[i + 3] === 0x63) ||
         (data[i + 2] === 0x36 && data[i + 3] === 0x6e))) {
      i += 3 // skip 4 bytes (loop increments i)
      continue
    }
    result[w++] = data[i]
  }
  return result.subarray(0, w)
}

// ═══════════════════════════════════════════════════════════════════════════
// TerminalInstance
// ═══════════════════════════════════════════════════════════════════════════

interface TerminalInstance {
  terminal: Terminal
  fitAddon: FitAddon
  resizeObserver: ResizeObserver | null
  resizeTimeoutId: ReturnType<typeof setTimeout> | null
  currentContainer: HTMLElement | null
  onDataDisposable: { dispose: () => void } | null
  onBinaryDisposable: { dispose: () => void } | null
  flowControl: IFlowControl
  /** Buffer PTY output until first successful fit (Tabby initialDataBuffer pattern). */
  initialDataBuffer: (Uint8Array | string)[]
  initialDataReleased: boolean
  /** Serialize writes through Promise chain (Tabby frontendWriteLock pattern). */
  writeLock: Promise<void>
  /** Per-instance double-tap Escape timestamp (prevents cross-terminal false triggers). */
  lastEscapeTime: number
}

// ═══════════════════════════════════════════════════════════════════════════
// Store
// ═══════════════════════════════════════════════════════════════════════════

export const useXtermStore = defineStore('xterm', () => {
  const themeStore = useThemeStore()
  const terminals = ref<Map<string, TerminalInstance>>(new Map())

  // Watch theme changes and update all terminals
  watch(
    () => themeStore.theme,
    (newTheme) => {
      const theme = getXtermTheme(newTheme)
      for (const instance of terminals.value.values()) {
        instance.terminal.options.theme = theme
      }
    }
  )

  // ─────────────────────────────────────────────────────────────────────────
  // Terminal Creation
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Create new Terminal instance (internal)
   */
  function createTerminal(tabId: string): TerminalInstance {
    const terminal = new Terminal({
      cursorBlink: true,
      cursorStyle: 'block',
      fontSize: 12,
      fontFamily: 'Menlo, Monaco, "Courier New", monospace',
      theme: getXtermTheme(themeStore.theme),
      scrollback: 5000,
      allowProposedApi: true,
      reflowCursorLine: true,
      rightClickSelectsWord: true,
      // TODO: Windows PTY backend selection (conpty vs winpty).
      // When pty_windows.go ConPTY support is implemented, add:
      // windowsPty: { backend: 'conpty', buildNumber: getWindowsBuild() }
    })

    const fitAddon = new FitAddon()
    terminal.loadAddon(fitAddon)
    terminal.loadAddon(new WebLinksAddon())
    terminal.loadAddon(new ClipboardAddon())
    terminal.loadAddon(new Unicode11Addon())
    terminal.unicode.activeVersion = '11'

    // macOS: Option key sends Meta escape sequences instead of special characters.
    // Required for Alt-based shortcuts in vim, emacs, tmux.
    // On Linux/Windows, Alt already works as Meta natively.
    if (isMac()) {
      terminal.options.macOptionIsMeta = true
    }

    const flowControl = new FlowControl(terminal)

    const instance: TerminalInstance = {
      terminal,
      fitAddon,
      resizeObserver: null,
      resizeTimeoutId: null,
      currentContainer: null,
      onDataDisposable: null,
      onBinaryDisposable: null,
      flowControl,
      initialDataBuffer: [],
      initialDataReleased: false,
      writeLock: Promise.resolve(),
      lastEscapeTime: 0,
    }

    terminals.value.set(tabId, instance)
    console.log(`[XtermStore] Created terminal: ${tabId}`)
    return instance
  }

  /** Release buffered data through writeLock → FlowControl (called on first successful fit). */
  function releaseInitialBuffer(inst: TerminalInstance): void {
    if (inst.initialDataReleased) return
    inst.initialDataReleased = true
    const buffer = inst.initialDataBuffer
    inst.initialDataBuffer = []
    // Chain buffered chunks through writeLock (same as normal writes).
    // Ensures ordering: buffered data is written BEFORE any subsequent write() calls.
    for (const chunk of buffer) {
      inst.writeLock = inst.writeLock
        .then(() => inst.flowControl.write(chunk))
        .catch(err => {
          console.error('[XtermStore] Initial buffer write error (recovered):', err)
        })
    }
    if (buffer.length > 0) {
      console.log(`[XtermStore] Released initial buffer: ${buffer.length} chunks`)
    }
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Attach / Detach
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Attach terminal to container (create if needed)
   * Returns true if this is a reconnect (terminal already existed)
   */
  function attach(
    tabId: string,
    container: HTMLElement,
    callbacks: TerminalCallbacks
  ): { terminal: Terminal; isReconnect: boolean } {
    let instance = terminals.value.get(tabId)
    const isReconnect = !!instance

    if (!instance) {
      instance = createTerminal(tabId)
    }

    const { terminal, fitAddon } = instance

    // Check if terminal needs to be opened or moved
    const opens = !terminal.element
    if (!terminal.element) {
      // First time - open terminal in container
      terminal.open(container)
      console.log(`[XtermStore] Opened terminal in container: ${tabId}`)
    } else if (terminal.element.parentElement !== container) {
      // Move to new container (dock position changed)
      container.appendChild(terminal.element)
      console.log(`[XtermStore] Moved terminal to new container: ${tabId}`)
    }

    instance.currentContainer = container

    // Helper: fit only if dimensions actually changed
    // Prevents unnecessary expensive reflow operations.
    // `force=true` skips the equality check — required for the initial fit
    // right after terminal.open(), where terminal.cols still holds the
    // xterm default (80) and proposeDimensions() may coincidentally equal
    // it while the real container is a completely different width.
    function fitIfNeeded(force = false): boolean {
      const proposed = fitAddon.proposeDimensions()
      if (!proposed) return false

      if (
        !force &&
        Math.abs(proposed.cols - terminal.cols) <= 0 &&
        Math.abs(proposed.rows - terminal.rows) <= 0
      ) {
        return false
      }

      fitAddon.fit()
      callbacks.onResize?.(terminal.cols, terminal.rows)
      // Release initial data buffer — terminal now has correct dimensions
      releaseInitialBuffer(instance!)
      return true
    }

    // Synchronous initial fit: caller (ShellPanel/ExecPanel) reads getSize()
    // immediately after attach() to start the PTY with the right dimensions.
    // Without this, PTY boots with xterm's 80×24 default while the container
    // is actually 120+ cols wide → cursor desync after paste.
    //
    // Caveat: on the very first open(), xterm's char-measurement service
    // has not run yet, so proposeDimensions() returns the 80×24 default no
    // matter how wide the container actually is. Schedule escalating retries
    // and re-fit as soon as metrics start reporting something different —
    // reproduces the "window resize heals it" behaviour automatically on
    // first connect. Stops as soon as the fit actually takes.
    //
    // Only when it opens. Later (it moved, or a new session starts in it) the
    // terminal has a size, and keeps it until the observer below sees its place
    // stop changing. The dock panel slides open for 200 ms, and a fit on the
    // way would tell the shell a width of a few columns: it then redraws its
    // prompt over the output above. A session that starts meanwhile starts with
    // the size there is; its panel sends the new one.
    if (opens) {
      fitIfNeeded(true)

      const retryDelaysMs = [0, 16, 50, 150, 400, 1000]
      retryDelaysMs.forEach((delay) => {
        setTimeout(() => {
          // Detached, or moved on: the new place has its own observer.
          if (instance!.currentContainer !== container) return
          fitIfNeeded(true)
        }, delay)
      })
    }

    // Setup resize observer with debounce (new for each attach)
    // Debounce prevents rapid resize events during dock position changes
    if (instance.resizeObserver) {
      instance.resizeObserver.disconnect()
    }
    if (instance.resizeTimeoutId) {
      clearTimeout(instance.resizeTimeoutId)
      instance.resizeTimeoutId = null
    }
    instance.resizeObserver = new ResizeObserver(() => {
      if (!instance!.currentContainer) return

      // Debounce: cancel previous pending fit, schedule new one
      if (instance!.resizeTimeoutId) {
        clearTimeout(instance!.resizeTimeoutId)
      }
      instance!.resizeTimeoutId = setTimeout(() => {
        instance!.resizeTimeoutId = null
        if (instance!.currentContainer) {
          fitIfNeeded()
        }
      }, 100) // 100ms debounce for smoother transitions
    })
    instance.resizeObserver.observe(container)

    // Setup data handlers (new for each attach)
    if (instance.onDataDisposable) {
      instance.onDataDisposable.dispose()
    }
    if (instance.onBinaryDisposable) {
      instance.onBinaryDisposable.dispose()
    }
    instance.onDataDisposable = terminal.onData((data) => {
      callbacks.onData?.(data)
    })
    // Wire onBinary for mouse events and raw binary escape sequences
    instance.onBinaryDisposable = terminal.onBinary((data) => {
      callbacks.onBinary?.(data)
    })

    // Custom key event handler: Ctrl remapping + Escape double-tap.
    // Always attached — Ctrl+/ and Ctrl+@ mappings are unconditional.
    terminal.attachCustomKeyEventHandler((event) => {
      // Ctrl+/ → send \x1f (Unit Separator, standard ANSI Ctrl+/ mapping)
      // xterm.js doesn't map this by default on all platforms
      if (event.type === 'keydown' && event.key === '/' && event.ctrlKey && !event.metaKey) {
        callbacks.onData?.('\x1f')
        return false
      }

      // Ctrl+@ → send \x00 (Null character, standard ANSI Ctrl+@ mapping)
      if (event.type === 'keydown' && event.key === '@' && event.ctrlKey && !event.metaKey) {
        callbacks.onData?.('\x00')
        return false
      }

      // Escape double-tap detection for closing panel (per-instance timing)
      if (callbacks.onDoubleEscape && event.key === 'Escape' && event.type === 'keydown') {
        const now = Date.now()
        if (now - instance!.lastEscapeTime < DOUBLE_TAP_THRESHOLD && instance!.lastEscapeTime > 0) {
          instance!.lastEscapeTime = 0
          callbacks.onDoubleEscape()
          return false
        }
        instance!.lastEscapeTime = now
      }

      return true // Let xterm handle all other keys
    })

    // Safety: release buffer after 2s even if fitIfNeeded never fired
    // (e.g. container has zero dimensions, collapsed panel).
    // Prevents data being buffered forever → blank terminal.
    if (!instance.initialDataReleased) {
      setTimeout(() => {
        if (!instance!.initialDataReleased) {
          console.warn(`[XtermStore] Force-releasing initial buffer (fit timeout): ${tabId}`)
          releaseInitialBuffer(instance!)
        }
      }, 2000)
    }

    return { terminal, isReconnect }
  }

  /**
   * Detach terminal from DOM (keeps instance alive)
   * Call this on component unmount
   */
  function detach(tabId: string): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return

    console.log(`[XtermStore] Detaching terminal: ${tabId}`)

    // Stop resize observer and pending timeout
    if (instance.resizeObserver) {
      instance.resizeObserver.disconnect()
      instance.resizeObserver = null
    }
    if (instance.resizeTimeoutId) {
      clearTimeout(instance.resizeTimeoutId)
      instance.resizeTimeoutId = null
    }

    // Dispose data handlers
    if (instance.onDataDisposable) {
      instance.onDataDisposable.dispose()
      instance.onDataDisposable = null
    }
    if (instance.onBinaryDisposable) {
      instance.onBinaryDisposable.dispose()
      instance.onBinaryDisposable = null
    }

    // Flush flow control: reset state and resolve blocked waiters
    instance.flowControl.flush()

    // DON'T remove terminal.element from DOM (Tabby alignment).
    // Let Vue remove the container naturally. xterm.js internals
    // (IntersectionObserver, rAF loop) handle gradual detach better
    // than explicit element.remove().

    instance.currentContainer = null
  }

  /**
   * Destroy terminal completely (tab closed)
   */
  function destroy(tabId: string): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return

    console.log(`[XtermStore] Destroying terminal: ${tabId}`)

    detach(tabId)                      // flushes (harmless, terminal still alive at this point)
    instance.flowControl.dispose()     // discard remaining state for GC
    instance.terminal.dispose()
    terminals.value.delete(tabId)
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Terminal Operations
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Write data to terminal with flow control backpressure.
   *
   * Buffers data until first successful fit (initialDataBuffer).
   * Serializes writes through Promise chain (writeLock).
   * FlowControl applies backpressure under heavy PTY output.
   */
  function write(tabId: string, data: Uint8Array | string): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return

    // Strip vim DA2/DSR queries before they reach xterm.js (see stripTerminalQueries)
    if (data instanceof Uint8Array) {
      data = stripTerminalQueries(data)
      if (data.length === 0) return
    }

    if (!instance.initialDataReleased) {
      instance.initialDataBuffer.push(data)
      return
    }
    // Serialize writes through Promise chain (Tabby frontendWriteLock pattern).
    // .catch() is CRITICAL: without it, a single terminal.write() error breaks
    // the entire chain permanently — all subsequent writes silently fail.
    instance.writeLock = instance.writeLock
      .then(() => instance.flowControl.write(data))
      .catch(err => {
        console.error('[XtermStore] Write chain error (recovered):', err)
      })
  }

  /**
   * Write data to terminal immediately, bypassing flow control.
   *
   * Releases initial buffer, flushes flow control, then writes directly.
   * Use for status messages written by the app itself (exit notices, errors).
   */
  function writeImmediate(tabId: string, data: Uint8Array | string): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return
    releaseInitialBuffer(instance)
    instance.flowControl.flush()
    instance.terminal.write(data as any)
  }

  /**
   * Clear terminal screen
   */
  function clear(tabId: string): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return
    instance.flowControl.flush()
    instance.terminal.clear()
  }

  /**
   * Focus terminal (deferred to next tick, Tabby pattern).
   * Ensures all DOM updates from Vue re-renders complete first.
   */
  function focus(tabId: string): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return
    setTimeout(() => instance.terminal.focus())
  }

  /**
   * Fit terminal to container
   */
  function fit(tabId: string): void {
    const instance = terminals.value.get(tabId)
    instance?.fitAddon.fit()
  }

  /**
   * Get terminal size
   */
  function getSize(tabId: string): { cols: number; rows: number } | null {
    const instance = terminals.value.get(tabId)
    if (!instance) return null
    return { cols: instance.terminal.cols, rows: instance.terminal.rows }
  }

  /**
   * Check if terminal exists
   */
  function has(tabId: string): boolean {
    return terminals.value.has(tabId)
  }

  /**
   * Cleanup all terminals
   */
  function cleanup(): void {
    console.log(`[XtermStore] Cleanup: ${terminals.value.size} terminals`)
    for (const tabId of terminals.value.keys()) {
      destroy(tabId)
    }
  }

  return {
    // State
    terminals,

    // Lifecycle
    attach,
    detach,
    destroy,

    // Operations
    write,
    writeImmediate,
    clear,
    focus,
    fit,
    getSize,
    has,

    // Cleanup
    cleanup,
  }
})
