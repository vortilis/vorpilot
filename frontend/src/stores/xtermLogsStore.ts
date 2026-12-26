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
 * - WebGL addon loaded with a silent fallback to xterm's DOM renderer.
 * - Shared FlowControl + writeLock promise chain — identical ordering
 *   guarantees as xtermStore (extracted to lib/xtermFlowControl.ts).
 * - Clipboard keys of the read-only output (lib/logsKeyboard.ts): Cmd/Ctrl+C
 *   copies the selection, Cmd/Ctrl+A selects all; copySelection is shared with
 *   the context menu and says so when the copy failed.
 */
import { defineStore } from 'pinia'
import { ref, shallowRef, watch } from 'vue'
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
import { MAX_ROWS, noWrapColumns } from '@/lib/logLine'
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
  webglAddon: WebglAddon | null  // null if the DOM renderer draws
  resizeObserver: ResizeObserver | null
  resizeTimeoutId: ReturnType<typeof setTimeout> | null
  currentContainer: HTMLElement | null
  flowControl: IFlowControl
  initialDataBuffer: (Uint8Array | string)[]
  initialDataReleased: boolean
  writeLock: Promise<void>
  /**
   * Wrap mode. true = cols follows container width (fitAddon.fit, native
   * terminal wrap). false = one row per line: cols follows `columns`, and
   * LogsTerminal.vue gives the container `overflow-x: auto` for horizontal
   * scroll. DECAWM toggling was rejected — it silently drops characters past
   * the right margin instead of truly disabling wrap.
   */
  wrapEnabled: boolean
  /** Columns the longest line needs (setColumns); used without wrap. */
  columns: number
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
 * A full reset: an empty buffer, no colour or mode a log has left behind, and
 * the end is followed again. Erasing does not do the last: once xterm takes the
 * view for scrolled up by the reader, only a real way down ends that, and in an
 * empty buffer there is none.
 */
const RESET = '\x1bc'

/** The size of a terminal, and how many columns it could have. */
export interface TerminalSize {
  cols: number
  /** Without wrap a longer line has to be cut (columnLimit). */
  limit: number
}

/**
 * The most columns without wrap, where the canvas would allow more (a screen
 * of usual density): every line of the buffer takes 12 bytes per column,
 * however short it is.
 */
const MAX_COLUMNS = 2000
/** The same without WebGL: xterm's DOM renderer is slow with wide coloured rows. */
const MAX_COLUMNS_DOM = 1000
/** Until the terminal has measured its font. */
const UNMEASURED_COLUMNS = 400
/** No browser we run in draws a wider canvas, whatever WebGL says. */
const MAX_CANVAS_PIXELS = 16384

let canvasPixels = 0

/** The widest canvas WebGL draws without scaling it down, in device pixels. */
function maxCanvasPixels(): number {
  if (canvasPixels) return canvasPixels
  canvasPixels = MAX_CANVAS_PIXELS
  const gl = document.createElement('canvas').getContext('webgl2')
  if (gl) {
    canvasPixels = Math.min(
      canvasPixels,
      gl.getParameter(gl.MAX_TEXTURE_SIZE) as number,
      gl.getParameter(gl.MAX_RENDERBUFFER_SIZE) as number,
      (gl.getParameter(gl.MAX_VIEWPORT_DIMS) as Int32Array)[0]!,
    )
    gl.getExtension('WEBGL_lose_context')?.loseContext() // a page has only a few
  }
  return canvasPixels
}

/**
 * How many columns stay sharp. The terminal draws on a canvas of its whole
 * width; a browser gives it only so many pixels and stretches the picture
 * beyond that. It depends on the density of the screen and on the zoom.
 */
export function columnLimit(cell: number | undefined, canvas: number | null): number {
  if (canvas === null) return MAX_COLUMNS_DOM
  if (!cell) return UNMEASURED_COLUMNS
  return Math.min(MAX_COLUMNS, Math.floor(canvas / cell))
}

/** The width of a cell in device pixels. FitAddon reads the same private place. */
function cellPixels(terminal: Terminal): number | undefined {
  const { _core } = terminal as unknown as {
    _core?: { _renderService?: { dimensions?: { device?: { cell?: { width?: number } } } } }
  }
  return _core?._renderService?.dimensions?.device?.cell?.width
}

/**
 * Rows of a terminal without wrap. FitAddon counts the container's whole
 * height, but the horizontal scrollbar takes the bottom of it where scrollbars
 * are not overlaid (Windows, Linux, macOS "always show"), and a row under it
 * cannot be scrolled to.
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
  // shallowRef: xterm must not work through Vue's proxies. A search or a resize
  // reads every cell of the buffer, and through a proxy that takes seconds.
  const terminals = shallowRef<Map<string, LogsTerminalInstance>>(new Map())

  /**
   * Per-tab live search status, driven by searchAddon.onDidChangeResults.
   * Record (object) rather than Map so writes hit a fresh reference and Vue
   * computeds in consumers (LogsTerminal.vue search bar) re-evaluate without
   * any deep-watch dance. Missing key = no active search on that tab.
   */
  const searchStatuses = ref<Record<string, SearchStatus>>({})

  /** Per-tab size after the last fit: LogsTerminal draws the lines for it. */
  const sizes = ref<Record<string, TerminalSize>>({})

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
      columns: 0,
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

  /**
   * Gives the terminal the size of its container; without wrap the width comes
   * from the lines instead. Does nothing while the size stays the same, unless
   * forced. proposeDimensions() has no answer until the font was measured.
   */
  function fit(tabId: string, instance: LogsTerminalInstance, force = false): boolean {
    const { terminal, fitAddon, currentContainer: container } = instance
    const proposed = fitAddon.proposeDimensions()
    if (!container || !proposed) return false

    const limit = columnLimit(cellPixels(terminal), instance.webglAddon ? maxCanvasPixels() : null)
    const cols = instance.wrapEnabled ? proposed.cols : noWrapColumns(instance.columns, proposed.cols, limit)
    const rows = instance.wrapEnabled
      ? proposed.rows
      : noWrapRows(proposed.rows, container.offsetHeight, container.clientHeight)
    const changed = force || cols !== terminal.cols || rows !== terminal.rows
    if (changed) {
      const reading = linesFromTop(tabId)
      if (cols < terminal.cols) {
        // Narrower rows are more rows, and xterm drops at once those over its
        // limit, the reader's line with them. LogsTerminal sets the limit anew.
        const rowsOfOne = Math.ceil(terminal.cols / cols)
        setScrollback(tabId, Math.min(MAX_ROWS, (terminal.options.scrollback ?? 0) * rowsOfOne))
      }
      if (instance.wrapEnabled) fitAddon.fit()
      else terminal.resize(cols, rows)
      // Another width wraps the lines anew. xterm then keeps the number of the
      // row at the top, where another line is now.
      if (reading !== null && linesFromTop(tabId) !== reading) scrollToLine(tabId, reading)
    }
    const known = sizes.value[tabId]
    if (known?.cols !== cols || known.limit !== limit) {
      sizes.value = { ...sizes.value, [tabId]: { cols, limit } }
    }
    if (changed) releaseInitialBuffer(instance)
    return changed
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Attach / Detach / Destroy
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Attach terminal to container (create if needed). Return shape mirrors
   * xtermStore.attach() for parity:
   *   { terminal, isReconnect }
   * LogsTerminal.vue needs neither, it writes the lines anew on every mount;
   * they make the store testable in isolation.
   */
  function attach(tabId: string, container: HTMLElement): { terminal: Terminal; isReconnect: boolean } {
    let instance = terminals.value.get(tabId)
    const isReconnect = !!instance

    if (!instance) {
      instance = createTerminal(tabId)
    }

    const { terminal } = instance

    // First-time open or re-parent on dock-position / KeepAlive change.
    if (!terminal.element) {
      terminal.open(container)
      console.log(`[XtermLogsStore] Opened terminal in container: ${tabId}`)
      // WebGL load: silent fallback to the DOM renderer on context-loss or throw.
      try {
        const webgl = new WebglAddon()
        webgl.onContextLoss(() => {
          webgl.dispose()
          instance!.webglAddon = null
          console.debug('[XtermLogsStore] WebGL context lost, falling back to the DOM renderer')
          fit(tabId, instance!) // which has another limit of columns
        })
        terminal.loadAddon(webgl)
        instance.webglAddon = webgl
      } catch (err) {
        console.debug('[XtermLogsStore] WebGL unavailable, using the DOM renderer:', err)
        instance.webglAddon = null
      }
    } else if (terminal.element.parentElement !== container) {
      container.appendChild(terminal.element)
      console.log(`[XtermLogsStore] Moved terminal to new container: ${tabId}`)
    }

    instance.currentContainer = container

    fit(tabId, instance, true)

    // Same retry pattern as xtermStore: the font may not be measured yet on the
    // first open.
    const retryDelaysMs = [0, 16, 50, 150, 400, 1000]
    retryDelaysMs.forEach((delay) => {
      setTimeout(() => {
        fit(tabId, instance!, true)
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
        fit(tabId, instance!)
      }, 100)
    })
    instance.resizeObserver.observe(container)

    // Safety: release buffer after 2s even if the terminal was never fitted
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
    if (tabId in sizes.value) {
      const next = { ...sizes.value }
      delete next[tabId]
      sizes.value = next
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
   * Empties the terminal, in the order of the writes: xterm parses what it is
   * given later, and terminal.clear(), which works at once, would let the text
   * still waiting come after it. A reader who had scrolled up follows the end
   * again. The highlights of an open search go, but not its words: the addon
   * searches them again in what is written next.
   */
  function clear(tabId: string): void {
    const instance = terminals.value.get(tabId)
    if (!instance) return
    // The argument (keep the words) is missing in the addon's typings.
    const search = instance.searchAddon as { clearDecorations(keepTerm: boolean): void }
    try { search.clearDecorations(true) } catch { /* idempotent */ }
    if (!instance.initialDataReleased) {
      instance.initialDataBuffer = []
      return
    }
    const { terminal } = instance
    inWriteOrder(tabId, instance, () => terminal.write(RESET))
  }

  /** Runs after the writes so far were given to the terminal, and before the next. */
  function inWriteOrder(tabId: string, instance: LogsTerminalInstance, action: () => void): void {
    instance.writeLock = instance.writeLock
      .then(() => { if (terminals.value.get(tabId) === instance) action() })
      .catch(err => {
        console.error('[XtermLogsStore] Write chain error (recovered):', err)
      })
  }

  function scrollToBottom(tabId: string): void {
    const instance = terminals.value.get(tabId)
    instance?.terminal.scrollToBottom()
  }

  /**
   * Toggle line wrap. xterm.js 6 has no option for it: the terminal wraps at its
   * own width, so without wrap it is made as wide as the lines (setColumns).
   * What is written already stays as it was written: a line that was cut has to
   * be written again.
   */
  function setWordWrap(tabId: string, enabled: boolean): void {
    const instance = terminals.value.get(tabId)
    if (!instance || instance.wrapEnabled === enabled) return
    instance.wrapEnabled = enabled
    fit(tabId, instance)
  }

  /** The columns the longest line needs: the width of a terminal without wrap. */
  function setColumns(tabId: string, columns: number): void {
    const instance = terminals.value.get(tabId)
    if (!instance || instance.columns === columns) return
    instance.columns = columns
    if (!instance.wrapEnabled) fit(tabId, instance)
  }

  /** Fits again after a change no ResizeObserver sees: another screen's density. */
  function refit(tabId: string): void {
    const instance = terminals.value.get(tabId)
    if (instance) fit(tabId, instance, true)
  }

  /** Rows kept above the view. */
  function setScrollback(tabId: string, rows: number): void {
    const terminal = getTerminal(tabId)
    if (terminal && terminal.options.scrollback !== rows) terminal.options.scrollback = rows
  }

  /** Calls back when everything written so far is in the terminal's buffer. */
  function whenWritten(tabId: string, callback: () => void): void {
    const instance = terminals.value.get(tabId)
    if (instance?.initialDataReleased) inWriteOrder(tabId, instance, () => instance.terminal.write('', callback))
  }

  // One log line is one row and the wrapped rows after it. Every line ends with
  // a line break, so the row of the cursor is an empty one below the last line.

  /** How many log lines the terminal still holds from their beginning. */
  function linesHeld(tabId: string): number {
    const terminal = getTerminal(tabId)
    return terminal ? countLines(terminal, 0) : 0
  }

  /**
   * Where the reader is: how many lines there are from the top of the view to
   * the end. Null at the bottom, where new lines are followed.
   */
  function linesFromTop(tabId: string): number | null {
    const terminal = getTerminal(tabId)
    if (!terminal) return null
    const { active } = terminal.buffer
    if (active.viewportY >= active.baseY) return null
    return countLines(terminal, active.viewportY) + (active.getLine(active.viewportY)?.isWrapped ? 1 : 0)
  }

  /** Puts the line that has `count` lines from it to the end at the top of the view. */
  function scrollToLine(tabId: string, count: number): void {
    const terminal = getTerminal(tabId)
    if (!terminal) return
    const { active } = terminal.buffer
    let row = active.baseY + active.cursorY
    for (let left = count; left > 0 && row > 0;) {
      if (!active.getLine(--row)?.isWrapped) left--
    }
    scrollToRow(terminal, Math.min(row, active.baseY))
  }

  /**
   * terminal.scrollToLine() moves by the difference from where xterm's viewport
   * believes to be, and right after a resize that is the place and the height of
   * before. Any move makes it look again, so the next one is exact.
   */
  function scrollToRow(terminal: Terminal, row: number): void {
    const { active } = terminal.buffer
    for (let tries = 0; tries < 4 && active.viewportY !== row; tries++) {
      const before = active.viewportY
      terminal.scrollToLine(row)
      if (active.viewportY === before) terminal.scrollLines(before > 0 ? -1 : 1) // it was at its old end
    }
  }

  function countLines(terminal: Terminal, fromRow: number): number {
    const { active } = terminal.buffer
    let lines = 0
    for (let row = fromRow; row < active.baseY + active.cursorY; row++) {
      if (!active.getLine(row)?.isWrapped) lines++
    }
    return lines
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

  function getTerminal(tabId: string): Terminal | null {
    return terminals.value.get(tabId)?.terminal ?? null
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
    sizes,
    // Lifecycle
    attach,
    detach,
    destroy,
    // Operations
    write,
    clear,
    scrollToBottom,
    setWordWrap,
    setColumns,
    setScrollback,
    refit,
    whenWritten,
    linesHeld,
    linesFromTop,
    scrollToLine,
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
