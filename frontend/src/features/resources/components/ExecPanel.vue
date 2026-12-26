<template>
  <div class="exec-panel h-full flex flex-col">
    <!-- Toolbar -->
    <div class="flex items-center gap-3 px-3 py-2 border-b border-border bg-muted/30">
      <!-- Container selector -->
      <div class="flex items-center gap-2">
        <span class="text-xs text-muted-foreground">Container:</span>
        <DropdownMenu>
          <DropdownMenuTrigger as-child>
            <Button
              variant="outline"
              size="sm"
              class="h-7 max-w-48 text-xs justify-between"
              :disabled="sessionStatus === 'connected' || sessionStatus === 'connecting'"
            >
              <span class="truncate">{{ selectedContainer || 'default' }}</span>
              <ChevronDown class="size-3 ml-1 shrink-0 opacity-50" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent>
            <DropdownMenuItem
              v-for="c in containers"
              :key="c"
              @click="selectedContainer = c"
            >
              {{ c }}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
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
              :disabled="sessionStatus === 'connected' || sessionStatus === 'connecting'"
            >
              {{ selectedShellLabel }}
              <ChevronDown class="size-3 ml-1 opacity-50" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent>
            <DropdownMenuItem
              v-for="shell in availableShells"
              :key="shell.value"
              @click="selectedShell = shell.value"
            >
              {{ shell.label }}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      <div class="flex-1" />

      <!-- Disconnect button: visible when connected -->
      <Button
        v-if="sessionStatus === 'connected'"
        variant="outline"
        size="sm"
        class="h-7"
        @click="disconnect"
      >
        Disconnect
      </Button>

      <!-- Connect button: visible when idle and containers are loaded -->
      <Button
        v-if="sessionStatus === 'idle' && containersLoaded"
        variant="outline"
        size="sm"
        class="h-7"
        :disabled="connecting"
        @click="connect()"
      >
        Connect
      </Button>

      <!-- Debug button: the image has no shell to open -->
      <Button
        v-if="noShell"
        size="sm"
        class="h-7"
        title="Add a debug container with a shell to the pod"
        data-testid="exec-debug"
        @click="debug"
      >
        <Bug class="size-3.5 mr-1" />
        Debug
      </Button>

      <!-- Reconnect button: visible when closed or errored -->
      <Button
        v-if="sessionStatus === 'closed' || sessionStatus === 'error'"
        variant="outline"
        size="sm"
        class="h-7"
        :disabled="connecting"
        @click="connect(true)"
      >
        <RotateCcw class="size-3.5 mr-1" />
        Reconnect
      </Button>

      <!-- Status indicator. A connected session on a DEGRADED remote cluster
           turns amber and stays open — the tunnel may stall it, not close it. -->
      <div
        class="flex items-center gap-1.5 text-xs"
        :title="tunnelDegraded ? degradedConnectionText(degradedSummary) : undefined"
        data-testid="exec-status"
      >
        <span
          class="size-2 rounded-full"
          :class="{
            'bg-status-success': sessionStatus === 'connected' && !tunnelDegraded,
            'bg-status-warning': sessionStatus === 'connecting' || tunnelDegraded,
            'bg-status-error': sessionStatus === 'error',
            'bg-muted': sessionStatus === 'idle' || sessionStatus === 'closed',
          }"
        />
        <!-- capitalize only the raw status word: it would make "Connected · Degraded" -->
        <span class="text-muted-foreground" :class="{ capitalize: !tunnelDegraded }">{{ tunnelDegraded ? 'Connected · degraded' : sessionStatus }}</span>
      </div>
    </div>

    <!-- Terminal container. Padding on the wrapper, not on the terminal's
         parent: see ShellPanel (FitAddon counts a padded parent's padding as
         room for rows and cut the last line off). -->
    <div class="flex-1 min-h-0 p-2">
      <div ref="terminalRef" class="h-full w-full overflow-hidden" />
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * ExecPanel - Container exec terminal panel
 *
 * Opens interactive shell inside container via Scout Session API.
 * Works on both Desktop (Wails) and Web (gRPC-Web).
 *
 * Architecture (same as ShellPanel):
 * - Exec session: managed by execSessionStore (survives unmount)
 * - Terminal instance: managed by xtermStore (survives unmount)
 *
 * On dock position change:
 * 1. Component unmounts → xterm detached (not destroyed), output still goes into it
 * 2. Component remounts → xterm re-attached to new container
 * 3. The panel has slid open → fit() adjusts to the new size, if it is another
 * 4. Resize event sent to exec session
 *
 * Disconnect flow (new):
 * 1. User clicks Disconnect → disconnectSession() called
 * 2. Backend session closed, status reset to 'idle'
 * 3. Terminal output preserved, dropdowns re-enabled
 * 4. User can change container/shell and click Connect
 *
 * Which containers are offered, and why one cannot be entered: execContainers.ts.
 */
import { ref, computed, shallowRef, watch, onMounted, onUnmounted } from 'vue'
import { Bug, RotateCcw, ChevronDown } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { AUTO_SHELL, isShellNotFoundError, useExecSessionStore, type ExecSessionStatus } from '@/stores/execSessionStore'
import { useXtermStore } from '@/stores/xtermStore'
import { useBottomPanelStore, type ResourceRef } from '@/stores/bottomPanelStore'
import { useScoutClient } from '@/services/scoutClient'
import { useResourceActions } from '@/services/resourceActions'
import { binaryStringToBytes } from '@/lib/utils'
import { useClusterSubscriptionGate } from '@/composables/useClusterSubscriptionGate'
import { degradedConnectionText } from '@/lib/remoteClusterStatus'
import { execExitLine } from '../utils/execExitLine'
import { execContainers, execObstacle, initialContainer, offeredContainers, type ExecContainers } from '../utils/execContainers'

// Import xterm.js CSS
import '@xterm/xterm/css/xterm.css'

const props = defineProps<{
  tabId: string
  resource: ResourceRef
}>()

// Stores
const execStore = useExecSessionStore()
const xtermStore = useXtermStore()
const panelStore = useBottomPanelStore()
const client = useScoutClient()
const resourceActions = useResourceActions()

// State
const terminalRef = ref<HTMLElement | null>(null)
const selectedShell = ref<string>(AUTO_SHELL)
const selectedContainer = ref<string>('')
/** null until the pod was read once. */
const podContainers = shallowRef<ExecContainers | null>(null)
const containers = computed(() => (podContainers.value ? offeredContainers(podContainers.value) : []))
const containersLoaded = ref(false)
const connecting = ref(false)
const isMounted = ref(false)

// ── Sync exec selections back to store ──
watch(
  [selectedShell, selectedContainer],
  () => {
    panelStore.updateTabFilters(props.tabId, {
      selectedShell: selectedShell.value,
      selectedContainer: selectedContainer.value,
    })
  }
)

// Session status (computed from store)
const sessionStatus = computed<ExecSessionStatus>(() => {
  const session = execStore.getSession(props.tabId)
  return session?.status ?? 'idle'
})

// The live list's remote health, not the session's own state: a half-open
// tunnel keeps the session 'connected' while nothing flows.
const { degraded, degradedSummary } = useClusterSubscriptionGate(() => props.resource.clusterId)
const tunnelDegraded = computed(() => sessionStatus.value === 'connected' && degraded.value)

// Available shells
// Auto (the default) picks bash or sh inside one session. The
// trigger is narrow: it shows the short name, the menu the full one.
const availableShells = [
  { value: AUTO_SHELL, label: 'Auto (bash, else sh)', short: 'Auto' },
  { value: '/bin/bash', label: '/bin/bash', short: '/bin/bash' },
  { value: '/bin/sh', label: '/bin/sh', short: '/bin/sh' },
]

// Selected shell label for dropdown trigger
const selectedShellLabel = computed(() => {
  const shell = availableShells.find((s) => s.value === selectedShell.value)
  return shell?.short ?? 'Auto'
})

// === Lifecycle Hooks ===

onMounted(async () => {
  // ── Restore persisted exec selections (before fetchContainers) ──
  const saved = panelStore.getTabFilters(props.tabId)
  if (saved?.selectedShell !== undefined) selectedShell.value = saved.selectedShell
  // The full-screen view keeps its picks after it is left: opened again from a
  // container's button, that container counts, not an earlier pick. A panel
  // that only moved still has its session, and the pick with it.
  const keepsPick = !props.resource.container || !!execStore.getSession(props.tabId)
  const savedContainer = (keepsPick && saved?.selectedContainer) || ''
  // Set before the pod is read: the watch above saves both picks at once. It
  // also stands when the read fails: the container asked for goes to the
  // cluster as it is, never the pod's default in its place.
  selectedContainer.value = savedContainer || props.resource.container || ''

  isMounted.value = true
  // A panel that only moved shows its terminal at once, without waiting for the
  // pod: a live session goes on in it, an ended one leaves its output in view.
  const movedWith = execStore.getSession(props.tabId)?.status
  if (movedWith === 'connected') await initSession()
  else if (movedWith) attachTerminal()

  await fetchContainers()
  if (!isMounted.value) return
  if (podContainers.value) {
    selectedContainer.value = initialContainer(podContainers.value, savedContainer, props.resource.container)
  }
  if (!terminalRef.value || movedWith === 'connected') return

  // Auto-connect if: container pre-selected from context, or single container,
  // or the panel moved while it was connecting.
  // A debug container next to the only one does not make a choice of it.
  const hasPreselectedContainer = !!props.resource.container
  const singleContainer = (podContainers.value?.own.length ?? 0) <= 1
  if (hasPreselectedContainer || singleContainer || movedWith === 'connecting') {
    await initSession()
  }
  // Multi-container without pre-selection: wait for user to pick and click Connect
})

onUnmounted(() => {
  isMounted.value = false
  // Terminal and session both stay alive for reconnect, and the session goes on
  // writing into the terminal: a program that only sends what changed would find
  // its screen stale after the panel was collapsed. Destroying the session (the
  // tab is closed) ends that.
  xtermStore.detach(props.tabId)
})

// === Actions ===

/** Reads the pod's containers; the list stays as it was when the read fails. */
async function fetchContainers() {
  try {
    const result = await client.getManifest?.({
      clusterId: props.resource.clusterId,
      namespace: props.resource.namespace,
      resourceType: 'pods',
      name: props.resource.name,
      format: 'json',
    })
    if (result?.manifest) {
      podContainers.value = execContainers(JSON.parse(result.manifest) as Record<string, unknown>)
    }
  } catch (e) {
    console.error('[ExecPanel] Failed to fetch containers:', e)
  }
  containersLoaded.value = true
}

/**
 * Connect and Reconnect: the container may have ended, or a new one started,
 * since the last look. Both buttons wait for it: a second press would open a
 * second session. A panel unmounted meanwhile (moved to the other side) stops:
 * the session and the terminal under this tab are the new panel's by then.
 */
async function connect(again = false) {
  if (connecting.value) return
  connecting.value = true
  try {
    await fetchContainers()
    if (!isMounted.value) return
    if (again) {
      await execStore.destroySession(props.tabId)
      if (!isMounted.value) return
      xtermStore.destroy(props.tabId)
    }
    await initSession()
  } finally {
    connecting.value = false
  }
}

/** Puts the tab's terminal into this panel (creates it if needed, moves it if it exists). */
function attachTerminal(): { isReconnect: boolean } | null {
  if (!terminalRef.value) return null
  return xtermStore.attach(props.tabId, terminalRef.value, {
    onData: (data: string) => {
      execStore.sendData(props.tabId, new TextEncoder().encode(data))
    },
    // Separate handler for binary data (mouse protocol events, raw escape sequences)
    onBinary: (data: string) => {
      execStore.sendData(props.tabId, binaryStringToBytes(data))
    },
    onResize: (cols: number, rows: number) => {
      execStore.sendResize(props.tabId, { rows, cols })
    },
    onDoubleEscape: () => {
      // Double-tap Escape closes panel (first Esc passed to terminal for vim etc)
      panelStore.collapse()
    },
  })
}

async function initSession() {
  const attached = attachTerminal()
  if (!attached) return

  // Said here, where the user looks: the cluster's own answer names neither
  // the reason nor what to do.
  const obstacle = podContainers.value && execObstacle(podContainers.value, selectedContainer.value)
  if (obstacle && sessionStatus.value !== 'connected') {
    xtermStore.write(props.tabId, `\r\n[${obstacle}]\r\n`)
    return
  }

  // Get terminal size for exec session
  const size = xtermStore.getSize(props.tabId) ?? { rows: 24, cols: 80 }

  // Attach exec output callbacks BEFORE starting session.
  // Prevents race condition: ensureSession() starts backend streaming that emits
  // exec:output events immediately. Without pre-attached callbacks, early
  // output is silently lost.
  execStore.attach(props.tabId, {
    onData: (data: Uint8Array) => xtermStore.write(props.tabId, data),
    onExit: (event) => xtermStore.write(props.tabId, execExitLine(event)),
    onError: (event) => {
      xtermStore.write(props.tabId, `\r\n[Error: ${event.message}]\r\n`)
    },
    onStateChange: (status) => {
      console.log(`[ExecPanel] Session state: ${status}`)
    },
  })

  try {
    // Create or reuse exec session
    const resourceWithContainer: ResourceRef = {
      ...props.resource,
      container: selectedContainer.value || undefined,
    }

    await execStore.ensureSession(
      props.tabId,
      resourceWithContainer,
      selectedShell.value,
      size
    )

    // Guard: component may have unmounted during async ensureSession. The
    // terminal may already be in the panel it moved to.
    if (!isMounted.value) {
      console.log(`[ExecPanel] Unmounted during init, skipping: ${props.tabId}`)
      return
    }

    xtermStore.focus(props.tabId)

    // For a session found connected; the watch on its status sees the others.
    if (sessionStatus.value === 'connected') sendSize()
    if (attached.isReconnect) {
      console.log(`[ExecPanel] Reconnected terminal: ${props.tabId}`)
    }
  } catch (err) {
    xtermStore.write(props.tabId, `\r\n[Failed to connect: ${err}]\r\n`)
  }
}

// ── The size the shell draws for ──
// The terminal reports each change of its size, but a session takes none while
// it connects, and one that went over to another shell starts at 80×24. So the
// size is sent again whenever a session connects.
function sendSize() {
  const size = xtermStore.getSize(props.tabId)
  if (size) execStore.sendResize(props.tabId, { rows: size.rows, cols: size.cols })
}
watch(sessionStatus, (now) => {
  if (now === 'connected') sendSize()
})

// ── An image without a shell ──
// The place where a debug container is needed most: it brings a shell to the
// pod, next to the container that has none.
const noShell = computed(() => {
  const session = execStore.getSession(props.tabId)
  return session?.status === 'error' && isShellNotFoundError(session.error ?? '')
})
watch(noShell, (missing) => {
  if (missing) xtermStore.write(props.tabId, '\r\n[This image has no shell. Debug adds a container with one to the pod]\r\n')
})

function debug() {
  resourceActions.executeActionById('action.debug', [{
    ...props.resource,
    kind: 'pods',
    container: selectedContainer.value || undefined,
  }])
}

/**
 * Disconnect: closes backend session, resets to 'idle', preserves terminal output.
 * Dropdowns become re-enabled so the user can change container or shell before
 * clicking Connect again.
 */
async function disconnect() {
  await execStore.disconnectSession(props.tabId, (msg: string) => {
    xtermStore.write(props.tabId, msg)
  })
}

// Expose methods for parent component (BottomPanel)
defineExpose({
  focus: () => xtermStore.focus(props.tabId),
  clear: () => xtermStore.clear(props.tabId),
})
</script>

