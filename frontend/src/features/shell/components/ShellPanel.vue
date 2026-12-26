<template>
  <!-- Wails-only guard -->
  <div
    v-if="!isWailsMode"
    class="h-full flex items-center justify-center text-muted-foreground"
  >
    <div class="text-center">
      <Terminal class="size-12 mx-auto mb-3 opacity-50" />
      <p>Local shell is only available in desktop app</p>
    </div>
  </div>

  <div v-else class="shell-panel h-full flex flex-col">
    <!-- Toolbar -->
    <div class="flex items-center gap-3 px-3 py-2 border-b border-border bg-muted/30">
      <!-- Cluster info -->
      <div class="flex items-center gap-2">
        <span class="text-xs text-muted-foreground">Cluster:</span>
        <span class="text-sm font-medium">{{ clusterName }}</span>
      </div>

      <!-- Shell selector -->
      <div class="flex items-center gap-2">
        <span class="text-xs text-muted-foreground">Shell:</span>
        <DropdownMenu>
          <DropdownMenuTrigger as-child>
            <Button
              variant="outline"
              size="sm"
              class="h-7 w-28 text-xs justify-between"
            >
              {{ selectedShellLabel }}
              <ChevronDown class="size-3 ml-1 opacity-50" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent>
            <DropdownMenuItem
              v-for="shell in availableShells"
              :key="shell.value"
              class="gap-2"
              @click="onSelectShell(shell.value)"
            >
              <Check
                class="size-3.5 shrink-0"
                :class="shell.value === selectedShell ? 'opacity-100' : 'opacity-0'"
              />
              <span>{{ shell.label }}</span>
              <!-- Directory hint disambiguates same-named shells (e.g. system
                   /bin/bash vs Homebrew /opt/homebrew/bin/bash) -->
              <span
                v-if="shell.value !== 'auto'"
                class="ml-auto pl-6 text-[10px] text-muted-foreground"
              >
                {{ shellDir(shell.value) }}
              </span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      <div class="flex-1" />

      <!-- Restart button -->
      <Button
        v-if="status === 'closed' || status === 'error'"
        variant="outline"
        size="sm"
        @click="restart"
      >
        <RotateCcw class="size-3.5 mr-1" />
        Restart
      </Button>

      <!-- Status indicator -->
      <div class="flex items-center gap-1.5 text-xs">
        <span
          class="size-2 rounded-full"
          :class="{
            'bg-status-success': status === 'running',
            'bg-status-warning': status === 'starting',
            'bg-status-error': status === 'error',
            'bg-muted': status === 'idle' || status === 'closed',
          }"
        />
        <span class="text-muted-foreground capitalize">{{ status }}</span>
      </div>
    </div>

    <!-- Terminal container. The padding sits on the wrapper, never on the
         terminal's parent: FitAddon sizes rows from the parent's computed
         height, which under border-box includes padding, so a padded parent
         got a row too many and the last line was cut off at the bottom. -->
    <div class="flex-1 min-h-0 p-2">
      <div ref="terminalRef" class="h-full w-full overflow-hidden" />
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * ShellPanel - Local shell terminal for cluster
 *
 * Opens local PTY with kubectl context set to selected cluster.
 * Desktop (Wails) only.
 *
 * Architecture:
 * - PTY session: managed by shellSessionStore (survives unmount)
 * - Terminal instance: managed by xtermStore (survives unmount)
 *
 * On dock position change:
 * 1. Component unmounts → xterm detached (not destroyed), output still goes into it
 * 2. Component remounts → xterm re-attached to new container
 * 3. The panel has slid open → fit() adjusts to the new size, if it is another
 * 4. SIGWINCH sent to PTY → TUI apps redraw
 *
 * Shell selection:
 * - availableShells come from the backend DetectShells() on every OS, so a
 *   non-existent shell can never be offered.
 * - The persisted default (settingsStore.defaultShell) is applied on mount,
 *   validated against what resolved; a stale default falls back to Auto-detect.
 * - Picking a shell (re)starts the session as it (a live PTY can't hot-swap),
 *   with a confirm while running. The shell that actually starts is persisted.
 */
import { ref, computed, watch, onMounted, onUnmounted } from 'vue'
import { RotateCcw, Terminal, ChevronDown, Check } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { useShellSessionStore, type SessionStatus } from '@/stores/shellSessionStore'
import { useXtermStore } from '@/stores/xtermStore'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import { useSettingsStore } from '@/stores/settingsStore'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { binaryStringToBytes } from '@/lib/utils'
import { DetectShells } from '../../../../wailsjs/go/backend/ScoutBackend'

// Import xterm.js CSS
import '@xterm/xterm/css/xterm.css'

// Wails detection (same pattern as scoutClient.ts)
const isWailsMode = typeof window !== 'undefined' && 'go' in window

const props = defineProps<{
  tabId: string
  clusterId: string
  clusterName: string
  kubeContext: string
}>()

// Stores
const sessionStore = useShellSessionStore()
const xtermStore = useXtermStore()
const panelStore = useBottomPanelStore()
const settingsStore = useSettingsStore()
const actionDialogsStore = useActionDialogsStore()

// State
const terminalRef = ref<HTMLElement | null>(null)
const selectedShell = ref<string>('auto')
const isMounted = ref(false)

// Session status (computed from store)
const status = computed<SessionStatus | 'idle'>(() => {
  const session = sessionStore.getSession(props.tabId)
  return session?.status ?? 'idle'
})

// Shells resolved by the backend ({value: resolvedPath, label}); empty until
// DetectShells resolves in onMounted. Enumerated on every OS so the list can never
// offer a shell that isn't installed.
const detectedShells = ref<{ value: string; label: string }[]>([])

// Available shells — Auto-detect first (backend detectShell), then real resolved
// paths as manual overrides.
const availableShells = computed(() => [
  { value: 'auto', label: 'Auto-detect' },
  ...detectedShells.value,
])

// Selected shell label for dropdown trigger
const selectedShellLabel = computed(() => {
  const shell = availableShells.value.find((s) => s.value === selectedShell.value)
  return shell?.label ?? 'Auto-detect'
})

// Directory portion of a shell path, shown next to the label to disambiguate
// same-named shells (e.g. /bin/bash vs /opt/homebrew/bin/bash). Cross-platform:
// handles both POSIX '/' and Windows '\' separators.
function shellDir(value: string): string {
  const idx = Math.max(value.lastIndexOf('/'), value.lastIndexOf('\\'))
  return idx > 0 ? value.slice(0, idx) : value
}

// === Lifecycle Hooks ===

onMounted(async () => {
  isMounted.value = true
  if (isWailsMode) {
    const shells = await DetectShells()
    // Send the RESOLVED path as the value (not a literal like 'pwsh').
    detectedShells.value = (shells ?? []).map((s) => ({ value: s.path, label: s.label }))
    // Apply the persisted default, validated against what actually resolved: a
    // stored shell that no longer exists silently falls back to Auto-detect.
    const stored = settingsStore.defaultShell
    selectedShell.value = availableShells.value.some((s) => s.value === stored)
      ? stored
      : 'auto'
  }
  if (isWailsMode && terminalRef.value) {
    await initSession()
  }
})

onUnmounted(() => {
  isMounted.value = false
  // Terminal and session both stay alive for reconnect, and the session goes on
  // writing into the terminal: a program that only sends what changed would find
  // its screen stale after the panel was collapsed. Destroying the session (the
  // tab is closed) ends that.
  xtermStore.detach(props.tabId)
})

// The terminal reports each change of its size, but a session takes none while
// it starts. So the size is sent again once it runs.
function sendSize() {
  const size = xtermStore.getSize(props.tabId)
  if (size) void sessionStore.resize(props.tabId, size.rows, size.cols)
}
watch(status, (now) => {
  if (now === 'running') sendSize()
})

// === Actions ===

async function initSession() {
  if (!terminalRef.value) return

  // Attach terminal to container (creates if needed, reuses if exists)
  const { isReconnect } = xtermStore.attach(props.tabId, terminalRef.value, {
    onData: (data: string) => {
      // UTF-8 encoding for regular text input (keyboard characters, paste)
      // TextEncoder is correct here: xterm.onData emits Unicode strings
      sessionStore.sendInput(props.tabId, new TextEncoder().encode(data))
    },
    // Separate handler for binary data.
    // xterm.onBinary fires for: mouse protocol events, certain escape sequences,
    // characters that can't be represented as valid UTF-8 strings
    onBinary: (data: string) => {
      sessionStore.sendInput(props.tabId, binaryStringToBytes(data))
    },
    onResize: (cols: number, rows: number) => {
      sessionStore.resize(props.tabId, rows, cols)
    },
    onDoubleEscape: () => {
      // Double-tap Escape closes panel (first Esc passed to terminal for vim etc)
      panelStore.collapse()
    },
  })

  // Get terminal size for PTY
  const size = xtermStore.getSize(props.tabId) ?? { rows: 24, cols: 80 }
  const shell = selectedShell.value === 'auto' ? undefined : selectedShell.value

  // Attach session output callbacks BEFORE starting PTY.
  // Prevents race condition: ensureSession() starts Go goroutine that emits
  // shell:output events immediately. Without pre-attached callbacks, early
  // output (vim init sequences, shell prompt) is silently lost.
  sessionStore.attach(props.tabId, {
    onData: (data: Uint8Array) => xtermStore.write(props.tabId, data),
    onExit: () => xtermStore.write(props.tabId, '\r\n[Shell exited]\r\n'),
    onError: (err: string) => xtermStore.write(props.tabId, `\r\n[Error: ${err}]\r\n`),
  })

  try {
    // Create or reuse PTY session
    await sessionStore.ensureSession(
      props.tabId,
      props.clusterName,
      props.kubeContext,
      size,
      shell
    )

    // Guard: component may have unmounted during async ensureSession. The
    // terminal may already be in the panel it moved to.
    if (!isMounted.value) {
      console.log(`[ShellPanel] Unmounted during init, skipping: ${props.tabId}`)
      return
    }

    xtermStore.focus(props.tabId)

    // Persist the shell that actually started as the new default. Success-only, so
    // a pick that fails to launch never sticks.
    settingsStore.setDefaultShell(selectedShell.value)

    // For a session found running; the watch on its status sees the others.
    if (isReconnect) {
      console.log(`[ShellPanel] Reconnected terminal: ${props.tabId}`)
      sendSize()
    }
  } catch (err) {
    xtermStore.write(props.tabId, `\r\n[Failed to start shell: ${err}]\r\n`)
  }
}

async function restart() {
  // Destroy both PTY session and terminal
  await sessionStore.destroySession(props.tabId)
  // Moved to the other side meanwhile: the terminal under this tab, and the new
  // session in it, are the new panel's by then.
  if (!isMounted.value) return
  xtermStore.destroy(props.tabId)
  // Reinitialize
  await initSession()
}

/**
 * Handle a shell pick from the dropdown. A live PTY can't hot-swap its shell, so
 * selecting a different one (re)starts the session as it — matching VSCode. While
 * running we confirm first (the current shell will be closed).
 */
async function onSelectShell(value: string) {
  if (value === selectedShell.value) return
  // 'starting' is a sub-second transient: switching now would race the in-flight
  // ensureSession (destroySession only closes a 'running' PTY) and orphan it. No-op.
  if (status.value === 'starting') return

  if (status.value === 'running') {
    const label = availableShells.value.find((s) => s.value === value)?.label ?? value
    const res = await actionDialogsStore.confirm({
      title: 'Restart shell?',
      message: `Restart this session as ${label}? The current shell will be closed.`,
      resourceNames: [],
      confirmLabel: 'Restart',
      warning: true,
    })
    if (res !== 'confirm') return
  }

  const prev = selectedShell.value
  selectedShell.value = value
  await restart()
  // If the new shell failed to start, don't let the failed pick linger in the
  // trigger — revert (persist was already skipped on the error path).
  if (status.value === 'error') {
    selectedShell.value = prev
  }
}

// Expose methods for parent component (BottomPanel)
defineExpose({
  focus: () => xtermStore.focus(props.tabId),
  clear: () => xtermStore.clear(props.tabId),
})
</script>

