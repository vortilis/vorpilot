/**
 * xtermLogsStore — Persistent read-only terminal for log viewers.
 *
 * Parallel to xtermStore (shell/exec) but for resource logs:
 * - No PTY: no onData/onBinary handlers, no resize callback to backend.
 * - Lifecycle keyed by logical tabId (BottomPanel tab or routed-view key).
 * - Terminal element survives mount/unmount via attach/detach pattern.
 * - Theme switches reactively via watch(themeStore.theme); also re-applies
 *   highlight decorations so the colors track the new theme.
 * - Search addon for highlight mode; LogsTerminal handles filter-mode by
 *   clearing + replaying the filtered subset (props.logs is already filtered).
 * - WebGL addon loaded with silent Canvas fallback.
 * - Shared FlowControl + writeLock promise chain — identical ordering
 *   guarantees as xtermStore (extracted to lib/xtermFlowControl.ts).
 * - Clipboard keys of the read-only output (lib/logsKeyboard.ts): Cmd/Ctrl+C
 *   copies the selection, Cmd/Ctrl+A selects all; copySelection is shared with
 *   the context menu and says so when the copy failed.
 */
import { defineStore } from 'pinia'
import { ref, toRaw, watch } from 'vue'
import { Terminal, type IDisposable } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { WebLinksAddon } from '@xterm/addon-web-links'
import { Unicode11Addon } from '@xterm/addon-unicode11'
import { SearchAddon } from '@xterm/addon-search'
import { SerializeAddon } from '@xterm/addon-serialize'
import { WebglAddon } from '@xterm/addon-webgl'
import { useThemeStore } from '@/stores/themeStore'
import { getXtermTheme } from '@/config/xtermThemes'
import { FlowControl, type IFlowControl } from '@/lib/xtermFlowControl'
import { handleLogsClipboardKey } from '@/lib/logsKeyboard'
import { isMac } from '@/composables/usePlatform'
import { copyToClipboard } from '@/utils/clipboard'
import { useNotifications } from '@/composables/useNotifications'

// ═══════════════════════════════════════════════════════════════════════════
// Types
// ═══════════════════════════════════════════════════════════════════════════

interface LogsTerminalInstance {
  terminal: Terminal
  fitAddon: FitAddon
  searchAddon: SearchAddon
  serializeAddon: SerializeAddon
  webglAddon: WebglAddon | null  // null if Canvas fallback active
  resizeObserver: ResizeObserver | null
  resizeTimeoutId: ReturnType<typeof setTimeout> | null
  currentContainer: HTMLElement | null
  flowControl: IFlowControl
  initialDataBuffer: (Uint8Array | string)[]
  initialDataReleased: boolean
  writeLock: Promise<void>
  /**
   * Wrap mode. true = cols follows container width (fitAddon.fit, native
   * terminal wrap). false = cols pinned to NO_WRAP_COLS so long lines stay
   * on one row; LogsTerminal.vue gives the container `overflow-x: auto` for
   * horizontal scroll. DECAWM toggling was rejected — it silently drops
   * characters past the right margin instead of truly disabling wrap.
   */
  wrapEnabled: boolean
  /** Disposable for the onDidChangeResults subscription. */
  searchResultDisposable: IDisposable | null
}

/**
 * Per-tab search state. Reactive via `searchStatuses` ref so consumers
 * (LogsTerminal.vue) get a live count + threshold flag without polling.
 */
export interface SearchStatus {
  /** Total matches in the buffer (addon-reported). */
  count: number
  /** 0-based index of the active match. -1 means "addon threshold exceeded". */
  activeIdx: number
  /** True when count > HIGHLIGHT_LIMIT — UI shows a "too many to highlight" hint
   *  and live-research is skipped to avoid re-scanning on every log batch. */
  exceeded: boolean
}

/**
 * Cap for "no wrap" mode. ~400 chars covers virtually all log lines
 * (stack traces, JSON blobs) without blowing up the canvas / WebGL texture.
 * At 12px monospace this is ~3200 px of rendered width — wide enough to
 * never wrap a real log line, narrow enough that horizontal scrollbars
 * remain ergonomic.
 */
const NO_WRAP_COLS = 400

/**
 * Rows of a terminal without wrap. FitAddon counts the container's whole
 * height, but the horizontal scrollbar of NO_WRAP_COLS takes the bottom of it
 * where scrollbars are not overlaid (Windows, Linux, macOS "always show"), and
 * a row under it cannot be scrolled to.
 */
export function noWrapRows(rows: number, offsetHeight: number, clientHeight: number): number {
  const scrollbar = offsetHeight - clientHeight
  if (scrollbar <= 0 || rows <= 1) return rows
  return Math.max(1, rows - Math.ceil(scrollbar / (offsetHeight / rows)))
}

/**
 * Hard cap on highlighted matches. The xterm.js search-addon scans the whole
 * scrollback and registers a terminal decoration for each match up to this
 * limit; with WebGL rendering each decoration adds per-frame overlay work,
 * so even 500-1000 simultaneous decorations visibly drop FPS on streaming
 * logs (especially on broad single-char queries like "e" or "1"). 200 keeps
 * the renderer happy while still giving useful visual density; beyond that
 * the search bar falls back to nav-only mode (↑/↓) with a "too many to
 * highlight" hint.
 */
const HIGHLIGHT_LIMIT = 200

/**
 * Synthesize the routed-view terminal key for a logs panel that was opened
 * outside the BottomPanel tab system (no tabId). Kept here so the routed
 * view (LogsView) can destroy() by the same key LogsPanel attached under.
 * `logs-` prefix keeps the namespace disjoint from xtermStore (shell/exec).
 */
export function routedLogsTerminalKey(resource: {
  clusterId: string
  namespace: string
  kind: string
  name: string
}): string {
  return `logs-${resource.clusterId}-${resource.namespace}-${resource.kind}-${resource.name}`
}

// ═══════════════════════════════════════════════════════════════════════════
// Store
// ═══════════════════════════════════════════════════════════════════════════

export const useXtermLogsStore = defineStore('xtermLogs', () => {
  const themeStore = useThemeStore()
  const terminals = ref<Map<string, LogsTerminalInstance>>(new Map())

  /**
   * Per-tab live search status, driven by searchAddon.onDidChangeResults.
   * Record (object) rather than Map so writes hit a fresh reference and Vue
   * computeds in consumers (LogsTerminal.vue search bar) re-evaluate without
   * any deep-watch dance. Missing key = no active search on that tab.
   */
  const searchStatuses = ref<Record<string, SearchStatus>>({})

  // Theme watcher — updates terminal palette + re-applies active decorations
  // so highlight colors track the new theme.
  watch(
    () => themeStore.theme,
    (newTheme) => {
      const theme = getXtermTheme(newTheme)
      for (const inst of terminals.value.values()) {
        inst.terminal.options.theme = theme
      }
      // Search decorations carry theme-coupled colors at the time findNext()
      // is invoked. We don't try to retint them automatically — the next call
      // through openSearch / findNext / findPrevious will pick up the new
      // theme. Stale tints on an already-open search bar are visually fine
      // (selectionBackground is similar across our themes).
    }
  )

  // ─────────────────────────────────────────────────────────────────────────
  // Terminal Creation
  // ─────────────────────────────────────────────────────────────────────────

  /** Copy selected log text; a failure is told, as Copy All tells it. */
  async function copySelection(text: string): Promise<void> {
    if (!(await copyToClipboard(text))) useNotifications().error('Failed to copy logs to clipboard')
  }

  function createTerminal(tabId: string): LogsTerminalInstance {
    const terminal = new Terminal({
      cursorBlink: false,         // read-only — no blinking cursor
      cursorStyle: 'underline',   // visually de-emphasise vs the shell terminal
      disableStdin: true,         // read-only safety
      fontSize: 12,
      fontFamily: 'Menlo, Monaco, "Courier New", monospace',
      theme: getXtermTheme(themeStore.theme),
      scrollback: 5000,
      allowProposedApi: true,
      reflowCursorLine: true,
      rightClickSelectsWord: true,
      convertEol: true,           // some log sources emit lone \n
    })

    const fitAddon = new FitAddon()
    const searchAddon = new SearchAddon({ highlightLimit: HIGHLIGHT_LIMIT })
    const serializeAddon = new SerializeAddon()

    terminal.loadAddon(fitAddon)
    terminal.loadAddon(new WebLinksAddon())
    terminal.loadAddon(new Unicode11Addon())
    terminal.loadAddon(searchAddon)
    terminal.loadAddon(serializeAddon)
    terminal.unicode.activeVersion = '11'
    const mac = isMac()
    terminal.attachCustomKeyEventHandler((event) =>
      handleLogsClipboardKey(event, terminal, mac, (text) => void copySelection(text)))

    // WebGL is loaded after open() inside attach() — needs a rendered element.

    const instance: LogsTerminalInstance = {
      terminal,
      fitAddon,
      searchAddon,
      serializeAddon,
      webglAddon: null,
      resizeObserver: null,
      resizeTimeoutId: null,
      currentContainer: null,
      flowControl: new FlowControl(terminal),
      initialDataBuffer: [],
      initialDataReleased: false,
      writeLock: Promise.resolve(),
      wrapEnabled: true,
      searchResultDisposable: null,
    }

    // Mirror addon-reported result count + active index into our reactive
    // searchStatuses record.
    //
    // The addon's actual exceeded-signal (per inspecting addon-search.mjs):
    //   updateResults(matches, n) { this._searchResults = matches.slice(0, n) }
    //   _highlightAllMatches stops searching when i.length >= this._highlightLimit
    //
    // So `resultCount` is silently CAPPED at highlightLimit and `resultIndex`
    // is just "no active match in the capped slice", NOT "threshold exceeded"
    // (typings are misleading on that point). The only reliable cue we have
    // is `resultCount >= HIGHLIGHT_LIMIT` — the addon almost certainly bailed
    // out at the cap and the true match set is larger. Treat that as exceeded
    // so the bar shows "N+ matches" and live re-search is short-circuited.
    instance.searchResultDisposable = searchAddon.onDidChangeResults((evt) => {
      searchStatuses.value = {
        ...searchStatuses.value,
        [tabId]: {
          count: evt.resultCount,
          activeIdx: evt.resultIndex,
          exceeded: evt.resultCount >= HIGHLIGHT_LIMIT,
        },
      }
    })

    terminals.value.set(tabId, instance)
    console.log(`[XtermLogsStore] Created terminal: ${tabId}`)
    return instance
  }

  /** Release buffered data through writeLock → FlowControl (called on first successful fit). */
  function releaseInitialBuffer(inst: LogsTerminalInstance): void {
    if (inst.initialDataReleased) return
    inst.initialDataReleased = true
    const buffer = inst.initialDataBuffer
    inst.initialDataBuffer = []
    for (const chunk of buffer) {
      inst.writeLock = inst.writeLock
        .then(() => inst.flowControl.write(chunk))
        .catch(err => {
          console.error('[XtermLogsStore] Initial buffer write error (recovered):', err)
        })
    }
    if (buffer.length > 0) {
      console.log(`[XtermLogsStore] Released initial buffer: ${buffer.length} chunks`)
    }
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Attach / Detach / Destroy
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Attach terminal to container (create if needed). Return shape mirrors
   * xtermStore.attach() for parity:
   *   { terminal, isReconnect }
   * LogsTerminal.vue consumer destructures isReconnect only; exposing the
   * terminal ref makes the store testable in isolation.
   */
  function attach(tabId: string, container: HTMLElement): { terminal: Terminal; isReconnect: boolean } {
    let instance = terminals.value.get(tabId)
    const isReconnect = !!instance

    if (!instance) {
      instance = createTerminal(tabId)
    }

    const { terminal, fitAddon } = instance

    // First-time open or re-parent on dock-position / KeepAlive change.
    if (!terminal.element) {
      terminal.open(container)
      console.log(`[XtermLogsStore] Opened terminal in container: ${tabId}`)
      // WebGL load: silent Canvas fallback on context-loss or throw.
      try {
        const webgl = new WebglAddon()
        webgl.onContextLoss(() => {
          webgl.dispose()
          instance!.webglAddon = null
          console.debug('[XtermLogsStore] WebGL context lost, falling back to Canvas')
        })
        terminal.loadAddon(webgl)
        instance.webglAddon = webgl
      } catch (err) {
        console.debug('[XtermLogsStore] WebGL unavailable, using Canvas:', err)
        instance.webglAddon = null
      }
    } else if (terminal.element.parentElement !== container) {
      container.appendChild(terminal.element)
      console.log(`[XtermLogsStore] Moved terminal to new container: ${tabId}`)
    }

    instance.currentContainer = container

    // Helper: fit only if dimensions actually changed. Same retry pattern as
    // xtermStore because char-measurement service has not
    // run yet on first open — proposeDimensions() returns 80×24 default.
    //
    // Wrap-aware: when wrap is disabled we keep cols pinned at NO_WRAP_COLS
    // and only react to height changes; otherwise fitAddon.fit() resizes both.
    function fitIfNeeded(force = false): boolean {
      const proposed = fitAddon.proposeDimensions()
      if (!proposed) return false

      if (!instance!.wrapEnabled) {
        const targetCols = NO_WRAP_COLS
        const targetRows = noWrapRows(proposed.rows, container.offsetHeight, container.clientHeight)
        if (
          !force &&
          targetCols === terminal.cols &&
          targetRows === terminal.rows
        ) {
          return false
        }
        terminal.resize(targetCols, targetRows)
        releaseInitialBuffer(instance!)
        return true
      }

      if (
        !force &&
        Math.abs(proposed.cols - terminal.cols) <= 0 &&
        Math.abs(proposed.rows - terminal.rows) <= 0
      ) {
        return false
      }
      fitAddon.fit()
      releaseInitialBuffer(instance!)
      return true
    }

    fitIfNeeded(true)

    const retryDelaysMs = [0, 16, 50, 150, 400, 1000]
    retryDelaysMs.forEach((delay) => {
      setTimeout(() => {
        if (!instance!.currentContainer) return
        fitIfNeeded(true)
      }, delay)
    })

    // Resize observer with 100ms debounce (mirrors xtermStore).
    if (instance.resizeObserver) {
      instance.resizeObserver.disconnect()
    }
    if (instance.resizeTimeoutId) {
      clearTimeout(instance.resizeTimeoutId)
      instance.resizeTimeoutId = null
    }
    instance.resizeObserver = new ResizeObserver(() => {
      if (!instance!.currentContainer) return
      if (instance!.resizeTimeoutId) {
        clearTimeout(instance!.resizeTimeoutId)
      }
      instance!.resizeTimeoutId = setTimeout(() => {
        instance!.resizeTimeoutId = null
        if (instance!.currentContainer) {
          fitIfNeeded()
        }
      }, 100)
    })
    instance.resizeObserver.observe(container)

    // Safety: release buffer after 2s even if fitIfNeeded never fired
    // (collapsed panel / zero-dim container).
    if (!instance.initialDataReleased) {
      setTimeout(() => {
        if (!instance!.initialDataReleased) {
          console.warn(`[XtermLogsStore] Force-releasing initial buffer (fit timeout): ${tabId}`)
          releaseInitialBuffer(instance!)
        }
      }, 2000)
    }

    return { terminal, isReconnect }
  }

  /**
   * Detach terminal from DOM (keeps instance alive). Disconnects ResizeObserver
   * and clears any pending resize timeout (leak fix — without this,
   * repeated attach/detach cycles leak observers).
   */
  function detach(tabId: string): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return

    console.log(`[XtermLogsStore] Detaching terminal: ${tabId}`)

    if (instance.resizeObserver) {
      instance.resizeObserver.disconnect()
      instance.resizeObserver = null
    }
    if (instance.resizeTimeoutId) {
      clearTimeout(instance.resizeTimeoutId)
      instance.resizeTimeoutId = null
    }

    instance.flowControl.flush()
    instance.currentContainer = null
  }

  /**
   * Destroy terminal completely. Disposes addons, decorations, flowControl,
   * and the Terminal itself. Only called from BottomPanel / LogsView teardown
   * — never from LogsTerminal.onUnmounted (which is detach-only).
   */
  function destroy(tabId: string): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return

    console.log(`[XtermLogsStore] Destroying terminal: ${tabId}`)

    detach(tabId)

    // Dispose addons before the terminal — order matters for WebGL.
    if (instance.webglAddon) {
      try { instance.webglAddon.dispose() } catch { /* idempotent */ }
      instance.webglAddon = null
    }
    if (instance.searchResultDisposable) {
      try { instance.searchResultDisposable.dispose() } catch { /* idempotent */ }
      instance.searchResultDisposable = null
    }
    try { instance.searchAddon.dispose() } catch { /* idempotent */ }
    try { instance.serializeAddon.dispose() } catch { /* idempotent */ }
    try { instance.fitAddon.dispose() } catch { /* idempotent */ }

    instance.flowControl.dispose()
    instance.terminal.dispose()
    terminals.value.delete(tabId)
    // Drop the per-tab search status entry — keep the record from growing
    // unbounded across pod re-opens.
    if (tabId in searchStatuses.value) {
      const next = { ...searchStatuses.value }
      delete next[tabId]
      searchStatuses.value = next
    }
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Operations
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Write data through writeLock → FlowControl. Buffers until first successful
   * fit (initialDataBuffer). Returns the promise so callers can `await` for
   * ordered downstream operations.
   */
  function write(tabId: string, data: string | Uint8Array): Promise<void> {
    const instance = terminals.value.get(tabId)
    if (!instance) return Promise.resolve()

    if (!instance.initialDataReleased) {
      instance.initialDataBuffer.push(data)
      return Promise.resolve()
    }

    const next = instance.writeLock
      .then(() => instance.flowControl.write(data))
      .catch(err => {
        console.error('[XtermLogsStore] Write chain error (recovered):', err)
      })
    instance.writeLock = next
    return next
  }

  /**
   * Reset terminal contents and flow-control state.
   *   1. terminal.clear() — wipes scrollback + viewport
   *   2. flowControl.flush() — drains pending writes; unblocks waiters
   *   3. writeLock = Promise.resolve() — reset the serialization chain so the
   *      next write() starts from a clean slate (otherwise queued writes for
   *      the OLD buffer state could land in the cleared terminal)
   *   4. searchAddon.clearDecorations() — drop any active search highlights
   */
  function clear(tabId: string): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return
    instance.terminal.clear()
    instance.flowControl.flush()
    instance.writeLock = Promise.resolve()
    try { instance.searchAddon.clearDecorations() } catch { /* idempotent */ }
  }

  function scrollToBottom(tabId: string): void {
    const instance = terminals.value.get(tabId)
    instance?.terminal.scrollToBottom()
  }

  /**
   * Toggle line wrap. xterm.js 6 does NOT expose a `wordWrap` ITerminalOptions
   * field (verified against `@xterm/xterm/typings/xterm.d.ts`). Instead, we emit
   * the DECAWM autowrap-mode escape sequence so the terminal switches at the protocol layer:
   *   - `\x1b[?7h` — DEC private mode 7 SET   → autowrap ON (xterm default)
   *   - `\x1b[?7l` — DEC private mode 7 RESET → autowrap OFF (lines clip at right)
   *
   * The control sequence is written through the same FlowControl + writeLock
   * chain as log lines so it lands in the correct order relative to nearby
   * writes. Buffered chunks (initialDataBuffer) still capture it via write().
   */
  function setWordWrap(tabId: string, enabled: boolean): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return
    if (instance.wrapEnabled === enabled) return
    instance.wrapEnabled = enabled
    // Re-fit (or pin to NO_WRAP_COLS) immediately. fitIfNeeded branches on
    // wrapEnabled and force=true skips its no-op short-circuit.
    const proposed = instance.fitAddon.proposeDimensions()
    if (!proposed) return
    if (enabled) {
      instance.fitAddon.fit()
    } else {
      instance.terminal.resize(NO_WRAP_COLS, proposed.rows)
    }
  }

  /**
   * Build the decoration options block — colours come from the active theme so
   * matches stay visible across light/dark themes. The active-match colour
   * shares selectionBackground for an "extends the text-selection metaphor"
   * affordance; a future palette refinement can split the two.
   */
  function searchOptions(opts: {
    regex: boolean
    caseSensitive: boolean
    incremental: boolean
  }): {
    regex: boolean
    caseSensitive: boolean
    incremental: boolean
    decorations: {
      matchBackground: string
      activeMatchBackground: string
      matchOverviewRuler: string
      activeMatchColorOverviewRuler: string
    }
  } {
    const theme = getXtermTheme(themeStore.theme)
    const base = theme.selectionBackground ?? '#264f78'
    return {
      regex: opts.regex,
      caseSensitive: opts.caseSensitive,
      incremental: opts.incremental,
      decorations: {
        matchBackground: base,
        activeMatchBackground: base,
        matchOverviewRuler: base,
        activeMatchColorOverviewRuler: base,
      },
    }
  }

  /**
   * Advance to the next match of `query` (or first match on fresh open).
   *
   * `incremental` should be true while the user is still typing — searchAddon
   * keeps the active match anchored if it still matches the longer pattern,
   * preventing the viewport from jumping on every keystroke. Pass false when
   * the user explicitly presses Enter / clicks the down-arrow to navigate.
   */
  function findNext(
    tabId: string,
    query: string,
    opts: { regex?: boolean; caseSensitive?: boolean; incremental?: boolean } = {},
  ): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return
    // Empty query: drop the highlight set, do not call findNext (it would
    // either no-op or, depending on addon version, decorate every cell).
    if (!query) {
      try { instance.searchAddon.clearDecorations() } catch { /* idempotent */ }
      return
    }
    // For non-empty queries we DO NOT clearDecorations() first: doing so
    // resets searchAddon's internal "current match" cursor, after which
    // `incremental: true` has nothing to anchor on and the next findNext()
    // call scrolls back to the very first match in the buffer. Letting the
    // addon overwrite its own decoration set on each findNext keeps the
    // active-match position stable while the user types.
    try {
      instance.searchAddon.findNext(
        query,
        searchOptions({
          regex: !!opts.regex,
          caseSensitive: !!opts.caseSensitive,
          incremental: !!opts.incremental,
        }),
      )
    } catch (err) {
      console.debug('[XtermLogsStore] findNext failed:', err)
    }
  }

  /** Step back to the previous match of `query`. Never incremental. */
  function findPrevious(
    tabId: string,
    query: string,
    opts: { regex?: boolean; caseSensitive?: boolean } = {},
  ): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return
    if (!query) {
      try { instance.searchAddon.clearDecorations() } catch { /* idempotent */ }
      return
    }
    // Same cursor-preservation rationale as findNext — addon overwrites its
    // own decoration set, no explicit clear needed.
    try {
      instance.searchAddon.findPrevious(
        query,
        searchOptions({
          regex: !!opts.regex,
          caseSensitive: !!opts.caseSensitive,
          incremental: false,
        }),
      )
    } catch (err) {
      console.debug('[XtermLogsStore] findPrevious failed:', err)
    }
  }

  /** Drop all match decorations — called when the search bar closes. */
  function clearSearch(tabId: string): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return
    try { instance.searchAddon.clearDecorations() } catch { /* idempotent */ }
    // Mirror the cleared addon state in our reactive record so the search bar
    // count badge resets immediately (addon doesn't fire onDidChangeResults
    // for clearDecorations()).
    if (tabId in searchStatuses.value) {
      const next = { ...searchStatuses.value }
      delete next[tabId]
      searchStatuses.value = next
    }
  }

  /**
   * Serialize the entire terminal buffer (including ANSI SGR) to a string.
   * Loaded as a capability hook for future "copy with formatting" features.
   * NOT used by the LogsPanel toolbar Copy All button — that path uses the
   * data-side formatLogsForCopy() helper which strips ANSI for plain-text
   * paste targets.
   */
  function serialize(tabId: string): string {
    const instance = terminals.value.get(tabId)
    if (!instance) return ''
    return instance.serializeAddon.serialize()
  }

  /** Internal/test helper — returns the underlying Terminal for assertions. */
  /**
   * The raw terminal, not the reactive proxy the map's ref wraps it in: a read
   * of a large selection through the proxy would build one per buffer line.
   */
  function getTerminal(tabId: string): Terminal | null {
    const terminal = terminals.value.get(tabId)?.terminal
    return terminal ? toRaw(terminal) : null
  }

  function has(tabId: string): boolean {
    return terminals.value.has(tabId)
  }

  /** Cleanup all terminals (called from app teardown). */
  function cleanup(): void {
    console.log(`[XtermLogsStore] Cleanup: ${terminals.value.size} terminals`)
    for (const tabId of Array.from(terminals.value.keys())) {
      destroy(tabId)
    }
  }

  return {
    // State
    terminals,
    searchStatuses,
    // Lifecycle
    attach,
    detach,
    destroy,
    // Operations
    write,
    clear,
    scrollToBottom,
    setWordWrap,
    // Search (xterm.js search-addon facade)
    findNext,
    findPrevious,
    clearSearch,
    serialize,
    copySelection,
    // Introspection
    getTerminal,
    has,
    // Cleanup
    cleanup,
  }
})
