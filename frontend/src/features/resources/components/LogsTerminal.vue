<template>
  <!-- min-h-0: a flex item, it would not shrink below the terminal it holds.
       The terminal then gets no new height and the bottom lines are cut off
       when the panel gets smaller. -->
  <div class="logs-terminal-wrapper relative h-full min-h-0 w-full">
    <div
      ref="terminalRef"
      class="logs-terminal h-full w-full overflow-y-hidden"
      :class="wrapLines ? 'overflow-x-hidden' : 'overflow-x-auto'"
      @contextmenu="onContextMenu"
    />

    <!-- Right-click context menu: single Copy action. -->
    <div
      v-if="ctxMenu"
      ref="ctxMenuRef"
      class="absolute z-50 min-w-32 rounded-md border border-border bg-popover text-popover-foreground shadow-md"
      :style="{ top: ctxMenu.y + 'px', left: ctxMenu.x + 'px' }"
      @click.stop
    >
      <button
        type="button"
        class="block w-full px-3 py-1.5 text-left text-sm hover:bg-accent disabled:opacity-50 disabled:hover:bg-transparent"
        :disabled="!ctxMenu.selection"
        @click="copyFromMenu"
      >
        Copy{{ ctxMenu.selection ? '' : ' (no selection)' }}
      </button>
    </div>

    <!-- Find bar (opened by Ctrl/Cmd+F or toolbar "Find" button).
         Backed by xterm.js search-addon: findNext / findPrevious cycle
         through matches and the addon manages decoration lifetime, so
         performance scales with scrollback size (one find pass per query
         change) rather than every log batch. Live re-search runs on
         delta-writes only while the bar is open. -->
    <div
      v-if="searchOpen"
      class="absolute top-2 right-2 z-40 flex items-center gap-1 rounded-md border border-border bg-popover text-popover-foreground shadow-md px-2 py-1"
    >
      <input
        ref="searchInputRef"
        v-model="searchQuery"
        type="text"
        placeholder="Find in logs..."
        class="h-6 w-48 bg-transparent text-xs outline-none placeholder:text-muted-foreground"
        @keydown.enter.prevent="onSearchEnter"
        @keydown.escape.prevent="closeSearch"
      />
      <!-- Live counter: "3 / 47", ">200, highlights off", or empty when no
           active query. Min-width keeps the bar from jumping as the count
           grows; muted text de-emphasizes vs the controls. -->
      <span
        v-if="searchStatusLabel"
        class="text-[11px] text-muted-foreground tabular-nums min-w-20 text-right select-none"
        :class="searchStatus?.exceeded ? 'text-amber-500' : ''"
        :title="searchStatus?.exceeded ? 'Too many matches to highlight — use ↑/↓ to navigate' : ''"
      >{{ searchStatusLabel }}</span>
      <button
        type="button"
        class="h-6 px-1.5 text-xs rounded text-muted-foreground hover:bg-accent"
        :class="useCaseSensitive ? 'bg-accent text-foreground' : ''"
        :title="useCaseSensitive ? 'Match case (on)' : 'Match case (off)'"
        @click="toggleCaseSensitive"
      >Aa</button>
      <button
        type="button"
        class="h-6 px-1.5 text-xs rounded text-muted-foreground hover:bg-accent"
        :class="useRegex ? 'bg-accent text-foreground' : ''"
        :title="useRegex ? 'Regex mode (on)' : 'Regex mode (off)'"
        @click="toggleRegex"
      >.*</button>
      <button
        type="button"
        class="h-6 px-1.5 text-xs rounded hover:bg-accent disabled:opacity-50"
        :disabled="!searchQuery"
        title="Previous (Shift+Enter)"
        @click="findPrev"
      >&#8593;</button>
      <button
        type="button"
        class="h-6 px-1.5 text-xs rounded hover:bg-accent disabled:opacity-50"
        :disabled="!searchQuery"
        title="Next (Enter)"
        @click="findNext"
      >&#8595;</button>
      <button
        type="button"
        class="h-6 px-1.5 text-xs rounded hover:bg-accent text-muted-foreground"
        title="Close (Esc)"
        @click="closeSearch"
      >&times;</button>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * LogsTerminal — Read-only xterm.js wrapper for resource log streaming.
 *
 * Mirrors ShellPanel.vue lifecycle (attach/detach via xtermLogsStore) but
 * without PTY input wiring. Consumed by LogsPanel.vue.
 *
 * Lifecycle:
 * - onMounted: attach (creates or re-attaches terminal); replay all logs.
 * - onDeactivated: detach (instance stays alive in xtermLogsStore);
 *   onActivated: attach again, the scrollback is intact.
 * - onUnmounted: detach (panel mode). Routed-view mode destroys the
 *   terminal on tab close via xtermLogsStore.destroy() called from the
 *   BottomPanel / LogsView teardown — NOT from here.
 *
 * Delta-write watcher: writes only the new tail of props.logs since the
 * last write. Full re-render via clear()+replay when props.logs is rebuilt
 * (pod switch, container switch, filter regex change) or Wrap is toggled.
 *
 * Without wrap one log line is one row: the terminal is as wide as the longest
 * line, up to what the store says can be drawn sharp, and a longer line is cut
 * with an ellipsis (lib/logLine.ts). What is cut is told by the `view` event;
 * the data the panel copies and filters is always whole.
 */
import { ref, computed, watch, toRaw, onMounted, onUnmounted, onActivated, onDeactivated, nextTick } from 'vue'
import { useDebounceFn, useDevicePixelRatio } from '@vueuse/core'
// LogEntry is re-exported from the adapter types barrel
// (src/services/adapters/types.ts `export * from './types-sessions'`);
// types-sessions.ts holds the canonical interface.
import type { LogEntry } from '@/services/adapters/types'
import { useXtermLogsStore } from '@/stores/xtermLogsStore'
import { formatLog, type FormatLogOpts } from '@/lib/formatLog'
import { fitLine, MAX_ROWS, rowsOf, type FittedLine } from '@/lib/logLine'
import type { LogsTerminalView } from '../utils/logsFooter'
import '@xterm/xterm/css/xterm.css'

const props = withDefaults(defineProps<{
  /**
   * Stable terminal key — `tabId` from BottomPanel in panel mode, or a
   * synthetic `logs-<cluster>-<ns>-<kind>-<name>` from LogsPanel in routed-view
   * mode. Must be stable across the component's lifetime so KeepAlive re-uses
   * the same terminal instance from xtermLogsStore.
   */
  tabId: string
  logs: LogEntry[]
  showPodName: boolean
  showContainerName: boolean
  wrapLines: boolean
  /**
   * Monotonic counter from useResourceLogs.replayKey. Bumps on STRUCTURAL
   * buffer rebuilds (filter on/off, filter pattern change, subscribePod,
   * clear). The delta watcher below cannot detect those on its own because
   * the previously written `lastWritten` entry usually still lives in the
   * new buffer — it just no longer represents "the end of what xterm has
   * shown". A change here forces a clear + full replay.
   *
   * Optional (default 0) so legacy callers / tests that don't wire the
   * composable's replayKey through still work — they just lose the
   * invalidation signal.
   */
  replayKey?: number
  /** The most lines `logs` holds: the terminal keeps no more rows than it needs. */
  maxLines?: number
}>(), {
  replayKey: 0,
  maxLines: 5000,
})

const emit = defineEmits<{
  /** What of the lines the terminal does not show, after every write. */
  view: [view: LogsTerminalView]
}>()

const xtermLogs = useXtermLogsStore()
const terminalRef = ref<HTMLElement | null>(null)

/**
 * Right-click context menu state. Stored as a ref so the template can mount
 * the popover at the click coordinates. Null = hidden.
 *
 * `selection` is captured at the moment of the contextmenu event so a later
 * left click in the terminal (which clears the selection) cannot strand the
 * menu with empty text. It is xterm's own selection: the renderer draws text
 * on a canvas, so window.getSelection() is always empty here. xterm's own
 * contextmenu listener (rightClickSelectsWord, on a child element) selects the
 * word under the cursor before ours runs, so a bare right-click yields a
 * non-empty selection if any character lies beneath.
 */
interface CtxMenu { x: number; y: number; selection: string }
const ctxMenu = ref<CtxMenu | null>(null)
const ctxMenuRef = ref<HTMLElement | null>(null)

function onContextMenu(event: MouseEvent): void {
  event.preventDefault()
  if (!terminalRef.value) return
  const rect = terminalRef.value.parentElement?.getBoundingClientRect()
  if (!rect) return
  // One frame later, so the menu also sees a selection xterm applies late.
  requestAnimationFrame(() => {
    const sel = xtermLogs.getTerminal(props.tabId)?.getSelection() ?? ''
    ctxMenu.value = {
      x: event.clientX - rect.left,
      y: event.clientY - rect.top,
      selection: sel,
    }
  })
}

async function copyFromMenu(): Promise<void> {
  const text = ctxMenu.value?.selection
  ctxMenu.value = null
  if (!text) return
  await xtermLogs.copySelection(text)
}

function hideCtxMenu(): void {
  ctxMenu.value = null
}

/**
 * Hide the menu on a click outside it. A capture listener on window runs before
 * the menu's own button, so a click inside the menu must be let through or the
 * button finds the menu already gone and copies nothing.
 */
function onWindowClick(event: MouseEvent): void {
  if (event.target instanceof Node && ctxMenuRef.value?.contains(event.target)) return
  hideCtxMenu()
}

function onWindowEsc(event: KeyboardEvent): void {
  if (event.key === 'Escape' && ctxMenu.value) hideCtxMenu()
}

// ── Native xterm search (replaces the old regex highlight/filter modes).
// findNext/findPrevious use the search-addon; xterm-decorated matches stay
// in the scrollback until clearDecorations() is called (on close).
const searchOpen = ref(false)
const searchQuery = ref('')
const useRegex = ref(false)
const useCaseSensitive = ref(false)
const searchInputRef = ref<HTMLInputElement | null>(null)

/**
 * Live search status from xtermLogsStore (count, active index, exceeded flag).
 * Undefined when no search has been run on this terminal yet. Drives the
 * search-bar counter badge and the live-research short-circuit further down.
 */
const searchStatus = computed(() => xtermLogs.searchStatuses[props.tabId])

const searchStatusLabel = computed(() => {
  const s = searchStatus.value
  if (!s || s.count === 0) return ''
  // Addon caps results at highlightLimit so when count == limit we don't know
  // the real total; show "N+" as an honest signal that the visible decoration
  // set is the prefix of a larger match set.
  if (s.exceeded) {
    if (s.activeIdx < 0) return `${s.count}+ matches`
    return `${s.activeIdx + 1} / ${s.count}+`
  }
  if (s.activeIdx < 0) return `${s.count} matches`
  return `${s.activeIdx + 1} / ${s.count}`
})

function openSearch(): void {
  searchOpen.value = true
  // Focus the input on the next frame — Vue needs to mount it first.
  nextTick(() => searchInputRef.value?.focus())
}

function closeSearch(): void {
  searchOpen.value = false
  searchQuery.value = ''
  xtermLogs.clearSearch(props.tabId)
}

function toggleRegex(): void {
  useRegex.value = !useRegex.value
  // Re-run with the new mode immediately so the user sees the effect.
  runIncrementalSearch()
}

function toggleCaseSensitive(): void {
  useCaseSensitive.value = !useCaseSensitive.value
  runIncrementalSearch()
}

/**
 * Incremental search: runs as the user types. searchAddon's `incremental`
 * flag keeps the active match anchored if it still matches the longer
 * pattern, so the viewport does not jump on every keystroke. clearDecorations
 * happens inside the store call so old highlights from a previous pattern
 * are dropped before the new pass.
 */
function runIncrementalSearch(): void {
  xtermLogs.findNext(props.tabId, searchQuery.value, {
    regex: useRegex.value,
    caseSensitive: useCaseSensitive.value,
    incremental: true,
  })
}

function findNext(): void {
  if (!searchQuery.value) return
  xtermLogs.findNext(props.tabId, searchQuery.value, {
    regex: useRegex.value,
    caseSensitive: useCaseSensitive.value,
  })
}

function findPrev(): void {
  if (!searchQuery.value) return
  xtermLogs.findPrevious(props.tabId, searchQuery.value, {
    regex: useRegex.value,
    caseSensitive: useCaseSensitive.value,
  })
}

function onSearchEnter(event: KeyboardEvent): void {
  if (event.shiftKey) findPrev()
  else findNext()
}

// Auto-search while the user types. Debounced so we do not re-run on every
// keystroke; 200ms feels responsive without thrashing the addon's match
// walker on large scrollbacks. Empty query clears decorations (handled by
// findNext's early-return path inside the store).
const debouncedIncrementalSearch = useDebounceFn(runIncrementalSearch, 200)
watch(searchQuery, () => {
  if (searchOpen.value) debouncedIncrementalSearch()
})
/**
 * The lines as last written. The last of them is an identity-based cursor into
 * props.logs (instead of a numeric index): useResourceLogs trims the array down
 * to maxLines via slice(-N), which keeps the array length pinned at the cap
 * while contents shift forward. A numeric index would report "no change" and
 * freeze live tailing the moment the ring buffer filled up. Re-locating the
 * last entry via lastIndexOf survives the trim: if the entry is still in the
 * window we resume after it, if it rolled off entirely we clear + replay.
 */
let shown: LogEntry[] = []

/** How a line was written: its columns, and whether it had to be cut. */
const written = new WeakMap<LogEntry, Omit<FittedLine, 'text'>>()
/** The number of the last write: what an earlier one reports late is outdated. */
let writes = 0
let lastCols = 0 // of the last replay or change of the size
let widest = 0
let scrollback = 0
/** A replay is on its way to the terminal: the line it will put at the top. */
let returnTo: LogEntry | null = null
let attached = false

function attach(): void {
  if (attached || !terminalRef.value) return
  attached = true
  xtermLogs.attach(props.tabId, terminalRef.value)
}

onMounted(() => {
  attach()
  // The terminal may be there already, with the lines of an earlier stream: a
  // collapsed panel unmounts this component and keeps the terminal.
  replay()
  // Hide the right-click menu on any click outside it and on Escape.
  window.addEventListener('click', onWindowClick, true)
  window.addEventListener('keydown', onWindowEsc)
})

onActivated(attach) // after onMounted too, where it is attached already
onDeactivated(() => {
  attached = false
  xtermLogs.detach(props.tabId)
})
onUnmounted(() => {
  xtermLogs.detach(props.tabId)
  window.removeEventListener('click', onWindowClick, true)
  window.removeEventListener('keydown', onWindowEsc)
})

// Delta watcher: write new tail when logs array grows; clear + replay on
// shrink, ring-buffer roll-off, or structural rebuild (signalled by
// replayKey bump from useResourceLogs).
//
// IMPORTANT contract (per useResourceLogs.flushLogs): `logs.value` is always
// REASSIGNED on every batch (concat + optional slice). This watcher relies on
// the prop reference changing per batch to fire; we do NOT use `deep: true`
// because deep traversal on a 1000-5000 entry array of LogEntry objects costs
// ~O(N × props) per fire and dominates frame time on chatty pods. If anyone
// ever switches flushLogs to in-place push, this watcher will silently stop
// firing -- the tests in useResourceLogs.test.ts pin the reassign behaviour.
//
// Cursor strategy: track the last entry we wrote by reference. On each fire,
// locate it in the new array (lastIndexOf is O(n) ~ 5000 max -> negligible).
//   - replayKey changed      -> structural rebuild (filter toggled, etc).
//                               Drop cursor + clear xterm; treat as fresh.
//   - Empty array            -> clear, drop cursor.
//   - Cursor not found       -> entries we already wrote rolled off the ring
//                               buffer; clear and full-replay.
//   - Cursor at last index   -> no new content, return.
//   - Cursor at index i      -> write slice(i+1) and advance cursor.
let lastReplayKey = props.replayKey
watch(
  [() => props.logs, () => props.replayKey],
  ([newLogs, newReplayKey]) => {
    // A structural rebuild upstream (e.g. unfiltering: the cursor was the last
    // matched entry and now lives mid-rawBuffer, a delta would skip the
    // un-matched head that never reached xterm), or the last written line has
    // rolled off the ring buffer: what xterm shows is stale.
    const last = shown[shown.length - 1]
    const from = last ? newLogs.lastIndexOf(last) + 1 : 0
    if (newReplayKey !== lastReplayKey || newLogs.length === 0 || (last && from === 0)) {
      lastReplayKey = newReplayKey
      if (last || newLogs.length > 0) replay()
      return
    }
    if (from < newLogs.length) append(newLogs.slice(from))

  // Deliberately NOT re-running findNext on tailing.
  //
  // Earlier we did `if (searchOpen) debouncedIncrementalSearch()` here so new
  // log lines would get highlighted live. Two failure modes pushed us off it:
  //
  //   1. Scroll-jump: findNext with `incremental: true` on an unchanged query
  //      re-anchors against the (now-extended) match set; when the previously
  //      selected match is no longer the "next from cursor", the addon wraps
  //      to the first match in the buffer and scrolls the viewport to it.
  //   2. Race vs ↑/↓: while the user is navigating, the 200ms-debounced
  //      live-research fires findNext mid-stride and snaps the active cursor
  //      back to wherever the addon thinks "next" is. The arrow keys appear
  //      to do nothing.
  //
  // The visible cost is that matches in lines streamed AFTER the last
  // user-driven findNext / Enter are not decorated until the user re-runs
  // search (re-type, press Enter, or step ↑/↓). That trade-off is far better
  // than viewport-jumping and broken navigation. Plan-C ("auto-pause on
  // search open") will make this near-invisible to the user.
})

// Without wrap a long line is cut, with wrap it is whole: the lines are written
// anew for the other mode.
watch(() => props.wrapLines, replay)

// The view has another size, or the zoom another limit: lines that were cut may
// fit now, others no longer do, and with wrap narrower rows are more rows.
watch(() => xtermLogs.sizes[props.tabId], (size) => {
  if (!size || shown.length === 0) return
  const stale = props.wrapLines
    ? size.cols !== lastCols && (scrollback === MAX_ROWS || measure().rows > scrollback)
    : shown.some(entry => {
      const line = written.get(toRaw(entry))
      return line && (line.cut || line.width > size.limit) && line.width !== size.limit
    })
  lastCols = size.cols
  if (stale) replay()
})

// Another screen can have another density in a window of the same size. The
// terminal measures its font anew first.
const { pixelRatio } = useDevicePixelRatio()
watch(pixelRatio, useDebounceFn(() => xtermLogs.refit(props.tabId), 100))

function fmtOpts(): FormatLogOpts {
  return {
    showPodName: props.showPodName,
    showContainerName: props.showContainerName,
  }
}

/** Writes all lines anew. A reader who has scrolled up stays at the same line. */
function replay(): void {
  returnTo ??= lineAtTop()
  xtermLogs.clear(props.tabId)
  xtermLogs.setWordWrap(props.tabId, props.wrapLines)
  lastCols = columns()
  widest = 0
  scrollback = 0
  shown = []
  append(props.logs)
  if (!returnTo) return
  const target = returnTo
  const entries = shown
  xtermLogs.whenWritten(props.tabId, () => {
    if (returnTo === target) returnTo = null
    const index = findLine(entries, target)
    if (index >= 0) xtermLogs.scrollToLine(props.tabId, entries.length - index)
  })
}

/**
 * Batches the entries into ONE write call. xterm.write() handles multi-line
 * input efficiently in a single parser pass; one-await-per-line would starve the
 * macrotask queue (setTimeout-based batching upstream) for the duration of the
 * loop on large batches, freezing live tailing.
 */
function append(entries: LogEntry[]): void {
  const limit = props.wrapLines ? Infinity : xtermLogs.sizes[props.tabId]?.limit
  const lines = entries.map(entry => {
    const { text, ...size } = fitLine(formatLog(entry, fmtOpts()).replace(/\r\n$/, ''), limit)
    written.set(toRaw(entry), size)
    return { text: `${text}\r\n`, size }
  })
  const text = lines.slice(props.wrapLines ? firstToHold(lines.map(line => line.size)) : 0)
    .map(line => line.text).join('')
  shown = props.logs

  // The terminal gets its size first: a line is laid out when it is written.
  const { width, rows, cut } = measure()
  widest = Math.max(widest, width)
  xtermLogs.setColumns(props.tabId, widest)
  if (!props.wrapLines) scrollback = Math.max(props.maxLines, rows)
  else if (rows > scrollback) scrollback = Math.min(MAX_ROWS, Math.max(props.maxLines, Math.ceil(rows * 1.25)))
  if (scrollback > 0) xtermLogs.setScrollback(props.tabId, scrollback)
  if (text) void xtermLogs.write(props.tabId, text)

  const write = ++writes
  const view = { cut, limit: limit ?? 0, held: null }
  if (!props.wrapLines || rows <= MAX_ROWS) return emit('view', view)
  const count = shown.length
  xtermLogs.whenWritten(props.tabId, () => {
    if (write !== writes) return
    const held = xtermLogs.linesHeld(props.tabId)
    emit('view', { ...view, held: held < count ? held : null })
  })
}

const columns = () => xtermLogs.sizes[props.tabId]?.cols ?? 80

/** The first line worth writing: those before it would be pushed out at once. */
function firstToHold(lines: Pick<FittedLine, 'width' | 'parts'>[]): number {
  const cols = columns()
  let rows = 0
  for (let i = lines.length - 1; i >= 0; i--) {
    rows += rowsOf(lines[i], cols)
    if (rows > MAX_ROWS) return i
  }
  return 0
}

/** The longest of the shown lines, the rows of all, and how many are cut. */
function measure(): { width: number; rows: number; cut: number } {
  const cols = props.wrapLines ? columns() : Infinity
  const total = { width: 0, rows: 0, cut: 0 }
  for (const entry of shown) {
    const line = written.get(toRaw(entry))
    if (!line) continue
    total.width = Math.max(total.width, line.width)
    total.rows += rowsOf(line, cols)
    if (line.cut) total.cut++
  }
  return total
}

/** The entry at the top of the view, null when the reader follows the end. */
function lineAtTop(): LogEntry | null {
  const below = shown.length > 0 ? xtermLogs.linesFromTop(props.tabId) : null
  if (below === null) return null
  return toRaw(shown[Math.max(0, shown.length - below)] ?? null)
}

/** Its place among the entries, or of the first later one. A reload brings copies. */
function findLine(entries: LogEntry[], line: LogEntry): number {
  const same = entries.findIndex(entry => toRaw(entry) === line || (
    entry.timestamp === line.timestamp && entry.message === line.message &&
    entry.podName === line.podName && entry.containerName === line.containerName))
  if (same >= 0) return same
  const time = Date.parse(line.timestamp ?? '')
  return entries.findIndex(entry => Date.parse(entry.timestamp ?? '') >= time)
}

defineExpose({
  scrollToBottom: () => xtermLogs.scrollToBottom(props.tabId),
  clear: () => {
    xtermLogs.clear(props.tabId)
    shown = []
  },
  openSearch,
  copyAll: (): string => xtermLogs.serialize(props.tabId),
})
</script>
