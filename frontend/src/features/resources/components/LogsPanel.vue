<template>
  <div class="logs-panel h-full flex flex-col overflow-hidden">
    <!-- Toolbar -->
    <div class="logs-toolbar flex items-center gap-2 px-2 py-1.5 border-b border-border bg-muted/30 shrink-0 flex-wrap">
      <!-- Time Range -->
      <div class="flex items-center gap-1">
        <span class="text-xs text-muted-foreground">Time:</span>
        <div class="flex">
          <Button
            v-for="opt in timeRangeOptions"
            :key="opt.value"
            :variant="timeRange === opt.value ? 'secondary' : 'ghost'"
            size="sm"
            class="h-auto py-0.5 px-2 text-xs rounded-none first:rounded-l last:rounded-r flex flex-col items-center leading-tight"
            @click="timeRange = opt.value"
          >
            <span>{{ opt.label }}</span>
            <span class="text-xs text-muted-foreground">{{ opt.hotkey }}</span>
          </Button>
        </div>
      </div>

      <!-- Buffer Limit -->
      <div class="flex items-center gap-1">
        <span class="text-xs text-muted-foreground">Buffer:</span>
        <div class="flex">
          <Button
            v-for="opt in bufferLimitOptions"
            :key="opt.value"
            :variant="bufferLimit === opt.value ? 'secondary' : 'ghost'"
            size="sm"
            class="h-auto py-0.5 px-2 text-xs rounded-none first:rounded-l last:rounded-r flex flex-col items-center leading-tight"
            @click="bufferLimit = opt.value"
          >
            <span>{{ opt.label }}</span>
            <span class="text-xs text-muted-foreground">{{ opt.hotkey }}</span>
          </Button>
        </div>
      </div>

      <div class="h-4 w-px bg-border" />

      <!-- Container Filter (single select via DropdownMenu) -->
      <div class="flex items-center gap-1">
        <span class="text-xs text-muted-foreground">Container:</span>
        <DropdownMenu>
          <DropdownMenuTrigger as-child>
            <Button variant="outline" size="sm" class="h-6 w-28 text-xs justify-between">
              {{ containerFilter || 'All' }}
              <ChevronDown class="size-3 ml-1 opacity-50" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent>
            <DropdownMenuItem @click="containerFilter = ''">All</DropdownMenuItem>
            <DropdownMenuItem v-for="c in containers" :key="c" @click="containerFilter = c">
              {{ c }}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      <!-- Pod Filter (controller only, single select) -->
      <div v-if="isController" class="flex items-center gap-1">
        <span class="text-xs text-muted-foreground">Pod:</span>
        <DropdownMenu>
          <DropdownMenuTrigger as-child>
            <Button variant="outline" size="sm" class="h-6 w-32 text-xs justify-between">
              {{ podFilter || 'All' }}
              <ChevronDown class="size-3 ml-1 opacity-50" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent>
            <DropdownMenuItem @click="podFilter = ''">All</DropdownMenuItem>
            <DropdownMenuItem v-for="p in pods" :key="p" @click="podFilter = p">
              {{ p }}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      <div class="h-4 w-px bg-border" />

      <!-- Post-buffer filter: hides non-matching lines from the xterm view.
           Substring by default, regex with the .* toggle. Invalid regex
           shows an amber outline and falls back to "filter off" until the
           user finishes typing a valid pattern. Debounced via setFilter
           inside the script so the buffer rebuild doesn't run per keystroke. -->
      <div class="flex items-center gap-1">
        <span class="text-xs text-muted-foreground">Filter:</span>
        <input
          ref="filterInputRef"
          v-model="filterInput"
          type="text"
          :placeholder="useFilterRegexInput ? 'regex...' : 'substring...'"
          :class="[
            'h-6 w-40 px-2 text-xs rounded border bg-background outline-none focus:ring-1',
            filterValid ? 'border-border focus:ring-primary' : 'border-amber-500 focus:ring-amber-500',
          ]"
          :title="filterValid ? '' : 'Invalid regex'"
        />
        <Button
          variant="ghost"
          size="sm"
          class="h-6 px-1.5 text-xs"
          :class="useFilterRegexInput ? 'bg-accent text-foreground' : ''"
          :title="useFilterRegexInput ? 'Regex mode (on)' : 'Regex mode (off)'"
          @click="useFilterRegexInput = !useFilterRegexInput"
        >.*</Button>
      </div>

      <div class="flex-1" />

      <!-- Search button (opens xterm.js search bar inside LogsTerminal) -->
      <Button
        variant="ghost"
        size="sm"
        class="h-6 px-2 text-xs gap-1"
        :title="compact ? 'Find (Ctrl+F)' : 'Find'"
        @click="openSearch"
      >
        <Search class="size-3" />
        Find
        <kbd v-if="!compact" class="ml-1 text-[10px] px-1 py-0 bg-muted rounded opacity-70">⌘F</kbd>
      </Button>

      <!-- Controls -->
      <Button
        variant="ghost"
        size="sm"
        class="h-6 px-2 text-xs gap-1"
        :disabled="logs.length === 0"
        @click="copyAllLogs"
      >
        <Clipboard class="size-3" />
        Copy All
      </Button>
      <Button
        :variant="streamButton.restart ? 'destructive' : 'ghost'"
        size="sm"
        class="h-6 px-2 text-xs gap-1"
        :title="streamButton.title"
        @click="streamButton.restart ? resume() : stop()"
      >
        <component :is="streamButton.restart ? Play : Pause" class="size-3" />
        {{ streamButton.label }}
      </Button>
      <Button
        variant="ghost"
        size="sm"
        class="h-6 px-2 text-xs gap-1"
        @click="clear()"
      >
        <Trash2 class="size-3" />
        Clear
      </Button>
      <label class="flex items-center gap-1.5 text-xs cursor-pointer select-none">
        <input
          type="checkbox"
          :checked="wrapLines"
          class="size-3.5 accent-primary cursor-pointer"
          @change="wrapLines = ($event.target as HTMLInputElement).checked"
        />
        <span class="text-muted-foreground">Wrap</span>
      </label>
    </div>

    <!-- Status Bar -->
    <div v-if="status === 'error' || error" class="px-2 py-1 bg-destructive/10 text-destructive text-xs">
      {{ error }}
    </div>

    <!-- Logs Content (xterm.js) — render while we have lines OR while a stream
         is active so the terminal instance stays attached during quiet periods
         (avoids dispose/recreate on the first arriving line). -->
    <LogsTerminal
      v-if="logs.length > 0 || status === 'streaming' || status === 'reconnecting' || status === 'paused'"
      ref="logsTerminalRef"
      :tab-id="terminalKey"
      :logs="logs"
      :replay-key="replayKey"
      :show-pod-name="isController"
      :show-container-name="containers.length > 1"
      :wrap-lines="wrapLines"
      :max-lines="bufferLimit"
      class="flex-1"
      @view="terminalView = $event"
    />

    <!-- Empty state — only reachable when status is 'idle' (or transient
         pre-subscription state). Streaming + paused now keep the terminal
         attached (see v-if above) so any "Waiting…" / "Paused" affordance is
         shown by the toolbar's status footer instead. -->
    <div
      v-else-if="status !== 'error'"
      class="flex-1 flex items-center justify-center text-muted-foreground"
    >
      <span>No logs</span>
    </div>

    <!-- Footer Stats -->
    <div class="logs-footer px-2 py-1 border-t border-border bg-muted/30 text-xs text-muted-foreground shrink-0">
      {{ countText }}
      <span class="ml-2">{{ status }}</span>
      <span v-if="viewNote" class="ml-2">· {{ viewNote }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * LogsPanel — Log streaming panel powered by xterm.js (after the xterm migration).
 *
 * Architecture:
 * - Toolbar: time range, buffer limit, container/pod filter, regex filter,
 *   filter input (regex toggle), wrap toggle, copy/pause/clear.
 * - Renderer: <LogsTerminal> wraps xterm.js via xtermLogsStore (delta-write +
 *   FlowControl + searchAddon for highlight + serializeAddon for Copy All).
 * - Data: useResourceLogs composable owns the log buffer (ring) and the
 *   post-buffer regex (filter mode hides non-matching, highlight mode passes
 *   ALL lines through to xterm with searchAddon decorations).
 *
 * Two-level filtering:
 * - API level: Container, Pod, Time Range → re-subscribe on change (clears
 *   logs ref → LogsTerminal sees newLen < lastWrittenIndex → clear + replay).
 * - Post-buffer: Regex → instant via displayedLogs computed (filter mode
 *   shrinks the array; highlight mode marks decorations on the full set).
 *
 * Ownership:
 * - LogsPanel: data layer (useResourceLogs), toolbar state, keyboard layer.
 * - LogsTerminal: DOM container ref + attach/detach handshake + delta watcher
 *   that drives writes/highlights against the store.
 * - xtermLogsStore (Pinia): persistent Terminal instances + addons (fit,
 *   search, serialize, webgl) + FlowControl + decoration state. Lifecycle:
 *   attach (idempotent) / detach (keeps instance, disconnects ResizeObserver) /
 *   destroy (full dispose).
 *
 * Lifecycle:
 * - Panel mode (compact=true): KeepAlive — onDeactivated suspends a live
 *   subscription and onActivated continues it from the last received line,
 *   keeping the buffer; a user pause survives both. Terminal instance survives
 *   across activate/deactivate via xtermLogsStore keyed by tabId.
 * - Routed view (compact=false): standard onMounted/onUnmounted; xterm
 *   destroyed on tab close only via explicit xtermLogsStore.destroy(key) from
 *   BottomPanel / LogsView teardown — NOT from LogsTerminal.onUnmounted (which
 *   only detaches).
 *
 * Keyboard shortcuts:
 * - / → Focus filter input (when not in input)
 * - Enter (in filter) → Apply filter and blur
 * - Escape (in filter) → Clear filter and blur
 * - Escape (not in input, routed view) → Navigate back
 * - Shift+1..5 → Time range presets
 * - Shift+6..8 → Buffer limit presets
 *
 * Props:
 * - compact: true in BottomPanel (priority 40), false in LogsView (priority 20)
 * - isActive: whether this tab is active (for panel mode layer enabling)
 *
 * Historical note: the previous virtual-list renderer (VirtualLogsList +
 * LogLine) and its `frozenLogs` / `selectingText` workarounds were removed in
 * the xterm migration — xterm preserves user scroll position natively, so a paused
 * snapshot is no longer needed.
 */
import { ref, computed, watch, onMounted, onUnmounted, onActivated, onDeactivated } from 'vue'
import { useDebounceFn } from '@vueuse/core'
import { storeToRefs } from 'pinia'
import { useRouter } from 'vue-router'
import { useScoutClient } from '@/services/scoutClient'
import { useResourceLogs } from '@/composables/useResourceLogs'
import { useKeyboardManager } from '@/composables/keyboard'
import type { HandlerContext, LayerPriority } from '@/composables/keyboard/types'
import type { ResourceRef } from '@/stores/bottomPanelStore'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import { routedLogsTerminalKey, useXtermLogsStore } from '@/stores/xtermLogsStore'
import type { PodLogsRequest, ControllerLogsRequest } from '@/services/adapters/types'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { ChevronDown, Clipboard, Pause, Play, Trash2, Search } from 'lucide-vue-next'
import { copyToClipboard } from '@/utils/clipboard'
import { useNotifications } from '@/composables/useNotifications'
import { parseResourceKey } from '@/stores/discoveryStore'
import LogsTerminal from './LogsTerminal.vue'
import { logsCount, logsViewNote, type LogsTerminalView } from '../utils/logsFooter'
import { logsStreamButton } from '../utils/logsStreamButton'
import { takesCharacters } from '@/lib/logsKeyboard'

const props = withDefaults(defineProps<{
  resource: ResourceRef
  /** Panel mode (true) or routed view mode (false) */
  compact?: boolean
  /** Whether this tab is active (only relevant in compact/panel mode) */
  isActive?: boolean
  /** Tab ID for store-based reactivity (panel mode only) */
  tabId?: string
}>(), {
  compact: true,
  isActive: true,
})

const router = useRouter()
const client = useScoutClient()
const { success: notifySuccess, error: notifyError } = useNotifications()

// Store access for computing isActive from activeTabId (fixes KeepAlive reactivity)
const bottomPanelStore = useBottomPanelStore()
const { activeTabId } = storeToRefs(bottomPanelStore)

/**
 * Compute isActive from store if tabId provided (panel mode),
 * otherwise use prop (routed view mode fallback).
 * This ensures KeepAlive-cached instances receive prop updates via store reactivity.
 */
const effectiveIsActive = computed(() => {
  if (props.tabId) {
    return props.tabId === activeTabId.value
  }
  return props.isActive
})

// Controller types that aggregate pod logs
const CONTROLLER_KINDS = ['deployments', 'statefulsets', 'daemonsets', 'replicasets', 'jobs']

/**
 * Extract simple resource name from discovery key.
 * Route params may pass qualified keys like "apps.deployments"
 * but controller matching needs simple names like "deployments".
 */
const resourceName = computed(() => parseResourceKey(props.resource.kind).name)
const isController = computed(() => CONTROLLER_KINDS.includes(resourceName.value))

// Map resourceType (lowercase plural) to scout controller type (capitalized singular)
const CONTROLLER_TYPE_MAP: Record<string, string> = {
  deployments: 'Deployment',
  statefulsets: 'StatefulSet',
  daemonsets: 'DaemonSet',
  replicasets: 'ReplicaSet',
  jobs: 'Job',
}

// Composable for log streaming
const {
  logs,
  olderMayExist,
  replayKey,
  status,
  error,
  failed,
  filter,
  useFilterRegex,
  filterValid,
  setFilter,
  formatLogsForCopy,
  subscribePod,
  subscribeController,
  setMaxLines,
  clear,
  stop,
  resume,
  suspend,
  resumeSuspended,
} = useResourceLogs({
  maxLines: 1000,
  onPodChange: (info) => {
    // Update pod list when pods are added/removed
    if (info.podName) {
      if (!pods.value.includes(info.podName)) {
        pods.value.push(info.podName)

        // Fetch containers from first pod if not yet loaded (for controllers)
        if (isController.value && containers.value.length === 0) {
          fetchPodContainers(info.podName)
        }
      }
    }
  },
})

// API-level filters (cause re-subscribe)
const containerFilter = ref<string>('')
const podFilter = ref<string>('')
const timeRange = ref<number>(0)  // Default: All time
const bufferLimit = ref<number>(1000)

// UI state
// Auto-scroll was a separate toggle in the pre-xterm LogsPanel; we removed it
// post-xterm because xterm.js already has the right behaviour built in --
// new writes scroll the viewport to the bottom UNLESS the user has scrolled
// up, in which case the viewport stays put. That's exactly what a manual
// "auto-scroll off" mode used to provide, so the toggle was redundant.
const wrapLines = ref(true)
const terminalView = ref<LogsTerminalView | null>(null)
const countText = computed(() => logsCount(logs.value.length, olderMayExist.value,filter.value !== '' && filterValid.value))
const viewNote = computed(() => (logs.value.length > 0 && terminalView.value ? logsViewNote(terminalView.value) : ''))
const isPaused = computed(() => status.value === 'paused')
const streamButton = computed(() => logsStreamButton(isPaused.value, failed.value))

/**
 * Local mirrors of the filter state for v-model binding. The composable's
 * `filter` / `useFilterRegex` refs are the source of truth for the actual
 * filter compilation; these mirrors exist purely because setFilter() must
 * be debounced (compile + O(N) rebuild on every keystroke would chew CPU
 * on chatty pods). filterInput/useFilterRegexInput drive the inputs;
 * a debounced watcher pushes them through setFilter() with 250ms delay.
 */
const filterInput = ref('')
const useFilterRegexInput = ref(false)
const filterInputRef = ref<HTMLInputElement | null>(null)

const applyFilter = useDebounceFn((pattern: string, useRegex: boolean) => {
  setFilter(pattern, useRegex)
}, 250)

watch([filterInput, useFilterRegexInput], ([pattern, useRegex]) => {
  // Regex toggle should take effect immediately (no debounce) -- it's a
  // one-shot user action, not a stream of keystrokes. Patterns get the
  // debounce path so typing "error" doesn't fire 5 rebuilds.
  if (pattern !== filter.value && useRegex === useFilterRegex.value) {
    applyFilter(pattern, useRegex)
  } else {
    setFilter(pattern, useRegex)
  }
})

function clearFilter(): void {
  filterInput.value = ''
  ;(filterInputRef.value as HTMLInputElement | null)?.blur()
}

/**
 * Guard flag: suppresses subscription watcher during onMounted restore.
 * Prevents duplicate startSubscription() when restoring persisted filter state
 * (refs change -> watcher fires post-flush -> redundant re-subscribe that
 * clears the log buffer and causes a brief "Waiting for logs..." flash).
 * Not reactive -- only used as a plain boolean guard in the watcher callback.
 */
let _restoring = false

/**
 * Copy all displayed (filtered) logs to clipboard.
 *
 * Uses the data-side formatLogsForCopy() (strips ANSI, includes timestamp/pod/
 * container metadata). LogsTerminal.copyAll() (defineExpose) is available as a
 * capability hook returning the serializeAddon output WITH inline ANSI SGR —
 * suitable for a future "copy with formatting" path, NOT this button. Most
 * clipboard targets (text editors, chat apps) would paste the raw `\x1b[…m`
 * escapes as visible garbage.
 */
async function copyAllLogs() {
  const text = formatLogsForCopy(logs.value)
  if (!text) return
  const ok = await copyToClipboard(text)
  if (ok) {
    notifySuccess(`Copied ${logs.value.length} log lines`)
  } else {
    notifyError('Failed to copy logs to clipboard')
  }
}

// Template ref for LogsTerminal (used to open the xterm-native search bar on
// Ctrl+F / "Find" toolbar button).
const logsTerminalRef = ref<InstanceType<typeof LogsTerminal> | null>(null)

function openSearch() {
  logsTerminalRef.value?.openSearch()
}

/**
 * Stable terminal key for xtermLogsStore.
 * - Panel mode (tabId from BottomPanel): use tabId directly so the same
 *   instance is reused across KeepAlive activate/deactivate cycles.
 * - Routed-view mode (no tabId): synthesize from resource identity. Prefix
 *   `logs-` keeps it disjoint from shell-tab keys in xtermStore and from any
 *   future shell-terminal that might land in xtermLogsStore by mistake.
 */
const terminalKey = computed(() => {
  if (props.tabId) return props.tabId
  return routedLogsTerminalKey(props.resource)
})

// Container/Pod lists for dropdowns
const containers = ref<string[]>([])
const pods = ref<string[]>([])

// Options with hotkey hints (Shift+1..8)
const timeRangeOptions = [
  { label: 'All', value: 0, hotkey: 'shift+1' },
  { label: '5m', value: 5, hotkey: 'shift+2' },
  { label: '15m', value: 15, hotkey: 'shift+3' },
  { label: '30m', value: 30, hotkey: 'shift+4' },
  { label: '1h', value: 60, hotkey: 'shift+5' },
]

const bufferLimitOptions = [
  { label: '500', value: 500, hotkey: 'shift+6' },
  { label: '1000', value: 1000, hotkey: 'shift+7' },
  { label: '5000', value: 5000, hotkey: 'shift+8' },
]

// Build base request (useResourceLogs adds tailLines: the current buffer limit)
const baseRequest = computed(() => ({
  clusterId: props.resource.clusterId,
  namespace: props.resource.namespace,
  follow: true,
  timestamps: true,
}))

// Start subscription
function startSubscription() {
  const sinceSeconds = timeRange.value > 0 ? timeRange.value * 60 : undefined

  if (isController.value) {
    const req: ControllerLogsRequest = {
      ...baseRequest.value,
      controllerType: CONTROLLER_TYPE_MAP[resourceName.value] || resourceName.value,
      controllerName: props.resource.name,
      containerFilter: containerFilter.value,
      podNameFilter: podFilter.value,
      includeTerminated: true,   // all controller kinds, not jobs-only
      includePrevious: true,     // smart previous-instance dump
      sinceSeconds,
    }
    subscribeController(req)
  } else {
    const req: PodLogsRequest = {
      ...baseRequest.value,
      podName: props.resource.name,
      containerName: containerFilter.value,
      includePrevious: true,     // single-pod lane parity
      sinceSeconds,
    }
    subscribePod(req)
  }
}

// Watch API filter changes -> re-subscribe (skip during restore to avoid duplicate)
watch([containerFilter, podFilter, timeRange], () => {
  if (_restoring) return
  startSubscription()
})

// Buffer limit change
watch(bufferLimit, (limit) => setMaxLines(limit))

// ── Sync filter state back to store on change (panel mode only) ──
// Single watcher for all filter refs to batch updates.
// Note: this also fires once after restore, writing back the same values --
// this is idempotent and acceptable (few primitives, no deep clone).
watch(
  [containerFilter, podFilter, timeRange, bufferLimit, wrapLines, filterInput, useFilterRegexInput],
  () => {
    if (!props.tabId) return
    bottomPanelStore.updateTabFilters(props.tabId, {
      containerFilter: containerFilter.value,
      podFilter: podFilter.value,
      timeRange: timeRange.value,
      bufferLimit: bufferLimit.value,
      wrapLines: wrapLines.value,
      logFilter: filterInput.value,
      logFilterRegex: useFilterRegexInput.value,
    })
  }
)

// ===============================================================================
// Keyboard Layer (wildcard handler pattern like YamlEditor)
// ===============================================================================

const manager = useKeyboardManager()
const layerId = `logs-panel-${Date.now()}`

// Priority: 40 for panel (same as usePanelKeyboard), 20 for routed view
const layerPriority = computed(() => (props.compact ? 40 : 20) as LayerPriority)

/**
 * Layer enabled when:
 * - Routed view (compact=false): always enabled
 * - Panel mode (compact=true): only when this tab is active
 */
const layerEnabled = computed(() => {
  if (!props.compact) return true
  return effectiveIsActive.value
})

/**
 * Wildcard keyboard handler
 *
 * Behavior:
 * - Ctrl/Cmd+F (not in input) -> Open xterm search bar inside LogsTerminal
 * - Escape (not in input, routed view) -> Navigate back
 * - Shift+1..8 -> Time range / buffer limit presets
 * - Block : from reaching global layer
 */
function handleLogsKey(event: KeyboardEvent, context: HandlerContext): boolean | 'pass' {
  // Ctrl/Cmd+F -> open search bar (only when not typing in a text input)
  if (
    (event.code === 'KeyF') &&
    (event.metaKey || event.ctrlKey) &&
    !event.shiftKey &&
    !event.altKey &&
    !context.isInputFocused
  ) {
    openSearch()
    return true
  }

  // Escape inside the filter input -> clear + blur. Must be handled here
  // (priority 40/20) so it wins before global.escape (priority 0,
  // allowInInput=true) routes the key into helpModal / commandInput /
  // back-navigation. Without this branch the inline @keydown.escape on the
  // input is a DOM-level handler that doesn't stopPropagation, so the
  // event still races down to the global layer.
  if (event.code === 'Escape' && context.isInputFocused) {
    const active = document.activeElement
    if (active === filterInputRef.value) {
      clearFilter()
      return true
    }
    // Other input focused (Find bar, etc) -- not ours, pass through.
  }

  // "/" -> focus filter input (Vim-style; matches the legacy behaviour
  // referenced in the file-level comment block). Use event.code (the
  // physical key) rather than event.key (the layout-dependent character)
  // so non-US keyboards still trigger -- the rest of the keyboard layer
  // system is uniformly code-based (see buildKeyIdFromEvent in hotkeyRegistry.ts).
  if (event.code === 'Slash' && !context.isInputFocused) {
    filterInputRef.value?.focus()
    filterInputRef.value?.select()
    return true
  }

  // Shift+1..8 -> time range / buffer limit presets, unless these are characters
  // typed into a field or the YAML editor
  const presetKey = event.shiftKey && !event.ctrlKey && !event.altKey && !event.metaKey
  if (presetKey && !takesCharacters(document.activeElement)) {
    const match = event.code.match(/^Digit([1-8])$/)
    if (match) {
      const digit = parseInt(match[1])
      if (digit >= 1 && digit <= 5) {
        timeRange.value = timeRangeOptions[digit - 1].value
      } else {
        bufferLimit.value = bufferLimitOptions[digit - 6].value
      }
      return true
    }
  }

  // Block : (command mode) from reaching global layer when not in input
  if (event.code === 'Semicolon' && event.shiftKey && !context.isInputFocused) {
    return true
  }

  // Escape in routed view (not in input) -> navigate back
  if (event.code === 'Escape' && !props.compact && !context.isInputFocused) {
    router.back()
    return true
  }

  // Let other keys through to lower priority layers
  return false
}

// Register keyboard layer
onMounted(() => {
  manager.registerLayer({
    id: layerId,
    priority: layerPriority.value,
    handlers: new Map([['*', handleLogsKey]]),
    enabled: layerEnabled.value,
  })
})

// Update layer when enabled state changes
watch(layerEnabled, (enabled) => {
  manager.setLayerEnabled(layerId, enabled)
})

onUnmounted(() => {
  manager.unregisterLayer(layerId)
  // Routed-view mode (no tabId) owns the terminal lifecycle here: BottomPanel's
  // _cleanupTab handles the tab-mode case. Without this, navigating away from
  // /logs leaves the Terminal + scrollback + WebGL context resident in
  // xtermLogsStore.Map for the lifetime of the SPA, and any active search-
  // addon decorations bleed into a future re-visit of the same resource.
  if (!props.tabId) {
    useXtermLogsStore().destroy(terminalKey.value)
  }
})

/**
 * KeepAlive lifecycle.
 *
 * A hidden tab fires `onDeactivated`, not `onUnmounted`, so `useResourceLogs`'
 * own unmount cleanup does not run and a live subscription would leak.
 * `suspend()` closes it.
 *
 * On re-activation (tab switch back) `resumeSuspended()`
 * continues the stream from the last received line and keeps the buffer, so
 * lines that arrived while hidden are shown. It is a no-op unless deactivation
 * actually suspended a live stream: a user pause stays paused.
 */
onDeactivated(() => {
  suspend()
})

onActivated(() => {
  resumeSuspended()
})

// Fetch containers from a specific pod (used for controllers)
async function fetchPodContainers(podName: string) {
  try {
    const result = await client.getManifest?.({
      clusterId: props.resource.clusterId,
      namespace: props.resource.namespace,
      resourceType: 'pods',
      name: podName,
      format: 'json',
    })
    if (result?.manifest) {
      const pod = JSON.parse(result.manifest) as Record<string, unknown>
      const spec = pod.spec as Record<string, unknown> | undefined
      if (spec?.containers) {
        containers.value = (spec.containers as Array<{ name: string }>).map(c => c.name)
      }
      if (spec?.initContainers) {
        const initNames = (spec.initContainers as Array<{ name: string }>).map(c => c.name)
        containers.value = [...containers.value, ...initNames]
      }
    }
  } catch (e) {
    console.error('[LogsPanel] Failed to fetch pod containers:', e)
  }
}

// Fetch container list on mount
async function fetchContainers() {
  try {
    if (isController.value) {
      // For controllers: containers will be fetched when first POD_ADDED arrives
      // via fetchPodContainers() called from onPodChange callback
      return
    }
    // For pods: fetch pod manifest
    const result = await client.getManifest?.({
      clusterId: props.resource.clusterId,
      namespace: props.resource.namespace,
      resourceType: 'pods',
      name: props.resource.name,
      format: 'json',
    })
    if (result?.manifest) {
      const pod = JSON.parse(result.manifest) as Record<string, unknown>
      const spec = pod.spec as Record<string, unknown> | undefined
      if (spec?.containers) {
        containers.value = (spec.containers as Array<{ name: string }>).map(c => c.name)
      }
      if (spec?.initContainers) {
        const initNames = (spec.initContainers as Array<{ name: string }>).map(c => c.name)
        containers.value = [...containers.value, ...initNames]
      }
    }
  } catch (e) {
    console.error('[LogsPanel] Failed to fetch containers:', e)
  }
}

// Expose methods for parent component
defineExpose({
  scrollToBottom: () => logsTerminalRef.value?.scrollToBottom(),
  openSearch: () => logsTerminalRef.value?.openSearch(),
})

// Lifecycle: fetch containers and start subscription
// (keyboard layer registered in separate onMounted above)
onMounted(() => {
  // ── Restore persisted filter state (panel mode only) ──
  // Set _restoring flag to suppress the subscription watcher during restore.
  // Without this, changing refs triggers the watcher post-flush, causing a
  // duplicate startSubscription() that resets the log buffer unnecessarily.
  if (props.tabId) {
    const saved = bottomPanelStore.getTabFilters(props.tabId)
    if (saved) {
      _restoring = true
      if (saved.containerFilter !== undefined) containerFilter.value = saved.containerFilter
      if (saved.podFilter !== undefined) podFilter.value = saved.podFilter
      if (saved.timeRange !== undefined) timeRange.value = saved.timeRange
      if (saved.bufferLimit !== undefined) {
        bufferLimit.value = saved.bufferLimit
        setMaxLines(saved.bufferLimit) // the first request asks for that many lines
      }
      if (saved.wrapLines !== undefined) wrapLines.value = saved.wrapLines
      if (saved.logFilterRegex !== undefined) useFilterRegexInput.value = saved.logFilterRegex
      if (saved.logFilter !== undefined) {
        filterInput.value = saved.logFilter
        // Apply restored filter synchronously so the first render already has
        // the filtered view (no flash of un-filtered content).
        setFilter(saved.logFilter, useFilterRegexInput.value)
      }
      _restoring = false
    }
  }

  fetchContainers()
  startSubscription()
})

// Scrolling needs nothing on activate: xterm preserves its own scroll position
// on detach/re-attach, and auto-scroll-to-bottom-on-write is native too (xterm
// scrolls when content lands at the bottom only if the viewport is already
// there). The stream itself is resumed by onActivated(resumeSuspended) above.
</script>
