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
 * - onMounted: attach (creates or re-attaches terminal); replay all logs
 *   on first attach (isReconnect=false).
 * - onDeactivated: detach (instance stays alive in xtermLogsStore).
 * - onUnmounted: detach (panel mode). Routed-view mode destroys the
 *   terminal on tab close via xtermLogsStore.destroy() called from the
 *   BottomPanel / LogsView teardown — NOT from here.
 *
 * Delta-write watcher: writes only the new tail of props.logs since the
 * last write (lastWrittenIndex). Full re-render via clear()+replay when
 * props.logs shrinks (pod switch, container switch, filter regex change).
 */
import { ref, computed, watch, onMounted, onUnmounted, onDeactivated, nextTick } from 'vue'
import { useDebounceFn } from '@vueuse/core'
// LogEntry is re-exported from the adapter types barrel
// (src/services/adapters/types.ts `export * from './types-sessions'`);
// types-sessions.ts holds the canonical interface.
import type { LogEntry } from '@/services/adapters/types'
import { useXtermLogsStore } from '@/stores/xtermLogsStore'
import { formatLog, type FormatLogOpts } from '@/lib/formatLog'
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
}>(), {
  replayKey: 0,
})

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
 * Identity-based cursor into props.logs (instead of a numeric index).
 * useResourceLogs trims the array down to maxLines via slice(-N), which keeps
 * the array length pinned at the cap while contents shift forward. A numeric
 * lastWrittenIndex would report "no change" (length stayed the same) and
 * freeze live tailing the moment the ring buffer filled up. Tracking the
 * last entry by reference and re-locating it via lastIndexOf survives the
 * trim: if the entry is still in the window we resume after it, if it rolled
 * off entirely we clear + replay.
 */
let lastWritten: LogEntry | null = null

onMounted(async () => {
  if (!terminalRef.value) return
  // Destructure isReconnect only; the `terminal` ref returned for store-side
  // use is intentionally ignored here (LogsTerminal interacts via the store).
  const { isReconnect } = xtermLogs.attach(props.tabId, terminalRef.value)
  // On reconnect (KeepAlive re-mount), don't replay — scrollback is intact.
  if (!isReconnect) {
    await replayAll()
  }
  applyOptions()
  // Hide the right-click menu on any click outside it and on Escape.
  window.addEventListener('click', onWindowClick, true)
  window.addEventListener('keydown', onWindowEsc)
})

onDeactivated(() => xtermLogs.detach(props.tabId))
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
  async ([newLogs, newReplayKey]) => {
    const replayKeyChanged = newReplayKey !== lastReplayKey
    lastReplayKey = newReplayKey

    if (replayKeyChanged) {
      // Structural rebuild upstream: any "what xterm currently shows" state
      // we held is stale (e.g. unfiltering: cursor was last matched entry,
      // now lives mid-rawBuffer; delta would skip the un-matched head that
      // never reached xterm). Drop cursor + clear so the write path below
      // re-emits everything from scratch.
      xtermLogs.clear(props.tabId)
      lastWritten = null
    }

    if (newLogs.length === 0) {
      if (lastWritten !== null) {
        xtermLogs.clear(props.tabId)
        lastWritten = null
      }
      return
    }

    let startIdx = 0
    if (lastWritten !== null) {
      const idx = newLogs.lastIndexOf(lastWritten)
      if (idx === -1) {
        // Rolled off the ring buffer (or array replaced entirely). xterm
        // already has stale content on screen; clear it and replay.
        xtermLogs.clear(props.tabId)
        startIdx = 0
      } else if (idx === newLogs.length - 1) {
        return
      } else {
        startIdx = idx + 1
      }
    }

    const delta = newLogs.slice(startIdx)
  // Batch the entire delta into ONE write call. xterm.write() handles
  // multi-line input efficiently in a single parser pass; one-await-per-line
  // would starve the macrotask queue (setTimeout-based batching upstream)
  // for the duration of the loop on large batches, freezing live tailing.
  const combined = delta.map(entry => formatLog(entry, fmtOpts())).join('')
  if (combined) {
    await xtermLogs.write(props.tabId, combined)
  }
  lastWritten = newLogs[newLogs.length - 1] ?? null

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

// Option toggles
watch(() => props.wrapLines, (v) => xtermLogs.setWordWrap(props.tabId, v))

function fmtOpts(): FormatLogOpts {
  return {
    showPodName: props.showPodName,
    showContainerName: props.showContainerName,
  }
}

async function replayAll(): Promise<void> {
  // Batch write — see delta watcher comment for rationale.
  const combined = props.logs.map(entry => formatLog(entry, fmtOpts())).join('')
  if (combined) {
    await xtermLogs.write(props.tabId, combined)
  }
  lastWritten = props.logs.length > 0 ? props.logs[props.logs.length - 1] : null
}

function applyOptions(): void {
  xtermLogs.setWordWrap(props.tabId, props.wrapLines)
}

defineExpose({
  scrollToBottom: () => xtermLogs.scrollToBottom(props.tabId),
  clear: () => {
    xtermLogs.clear(props.tabId)
    lastWritten = null
  },
  openSearch,
  copyAll: (): string => xtermLogs.serialize(props.tabId),
})
</script>
