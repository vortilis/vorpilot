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
        @click="initSession"
      >
        Connect
      </Button>

      <!-- Reconnect button: visible when closed or errored -->
      <Button
        v-if="sessionStatus === 'closed' || sessionStatus === 'error'"
        variant="outline"
        size="sm"
        class="h-7"
        @click="reconnect"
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
 * 1. Component unmounts → xterm detached (not destroyed)
 * 2. Component remounts → xterm re-attached to new container
 * 3. Terminal content preserved, fit() adjusts to new size
 * 4. Resize event sent to exec session
 *
 * Disconnect flow (new):
 * 1. User clicks Disconnect → disconnectSession() called
 * 2. Backend session closed, status reset to 'idle'
 * 3. Terminal output preserved, dropdowns re-enabled
 * 4. User can change container/shell and click Connect
 */
import { ref, computed, watch, onMounted, onUnmounted } from 'vue'
import { RotateCcw, ChevronDown } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { AUTO_SHELL, useExecSessionStore, type ExecSessionStatus } from '@/stores/execSessionStore'
import { useXtermStore } from '@/stores/xtermStore'
import { useBottomPanelStore, type ResourceRef } from '@/stores/bottomPanelStore'
import { useScoutClient } from '@/services/scoutClient'
import { binaryStringToBytes } from '@/lib/utils'
import { useClusterSubscriptionGate } from '@/composables/useClusterSubscriptionGate'
import { degradedConnectionText } from '@/lib/remoteClusterStatus'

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

// State
const terminalRef = ref<HTMLElement | null>(null)
const selectedShell = ref<string>(AUTO_SHELL)
const selectedContainer = ref<string>('')
const containers = ref<string[]>([])
const containersLoaded = ref(false)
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
  if (saved) {
    if (saved.selectedShell !== undefined) selectedShell.value = saved.selectedShell
    if (saved.selectedContainer !== undefined) selectedContainer.value = saved.selectedContainer
  }

  isMounted.value = true
  await fetchContainers()
  if (!terminalRef.value) return

  // Auto-connect if: container pre-selected from context, or single container
  const hasPreselectedContainer = !!props.resource.container
  const singleContainer = containers.value.length <= 1
  if (hasPreselectedContainer || singleContainer) {
    await initSession()
  }
  // Multi-container without pre-selection: wait for user to pick and click Connect
})

onUnmounted(() => {
  isMounted.value = false
  // Detach terminal and session - both stay alive for reconnect
  xtermStore.detach(props.tabId)
  execStore.detach(props.tabId)
})

// === Actions ===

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
      const pod = JSON.parse(result.manifest) as Record<string, unknown>
      const spec = pod.spec as Record<string, unknown> | undefined
      if (spec?.containers) {
        containers.value = (spec.containers as Array<{ name: string }>).map(c => c.name)
      }
      if (spec?.initContainers) {
        const initNames = (spec.initContainers as Array<{ name: string }>).map(c => c.name)
        containers.value = [...containers.value, ...initNames]
      }
      // Pre-select: use resource.container if provided, otherwise first
      if (props.resource.container && containers.value.includes(props.resource.container)) {
        selectedContainer.value = props.resource.container
      } else if (!selectedContainer.value && containers.value.length > 0) {
        selectedContainer.value = containers.value[0]
      }
    }
  } catch (e) {
    console.error('[ExecPanel] Failed to fetch containers:', e)
  }
  containersLoaded.value = true
}

async function initSession() {
  if (!terminalRef.value) return

  // Attach terminal to container (creates if needed, reuses if exists)
  const { isReconnect } = xtermStore.attach(props.tabId, terminalRef.value, {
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

  // Get terminal size for exec session
  const size = xtermStore.getSize(props.tabId) ?? { rows: 24, cols: 80 }

  // Attach exec output callbacks BEFORE starting session.
  // Prevents race condition: ensureSession() starts backend streaming that emits
  // exec:output events immediately. Without pre-attached callbacks, early
  // output is silently lost.
  execStore.attach(props.tabId, {
    onData: (data: Uint8Array) => xtermStore.write(props.tabId, data),
    onExit: (event) => {
      const msg = event.message ? `: ${event.message}` : ''
      xtermStore.write(props.tabId, `\r\n[Process exited with code ${event.exitCode}${msg}]\r\n`)
    },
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

    // Guard: component may have unmounted during async ensureSession
    if (!isMounted.value) {
      console.log(`[ExecPanel] Unmounted during init, skipping: ${props.tabId}`)
      execStore.detach(props.tabId)
      return
    }

    xtermStore.focus(props.tabId)

    // Sync PTY size once the session is 'connected'.
    // xtermStore's post-render re-fit already corrects xterm.cols, but its
    // onResize → execStore.sendResize fires while status is still
    // 'connecting' and is silently dropped. Push the current (now correct)
    // size to the backend here, after ensureSession has resolved.
    if (sessionStatus.value === 'connected') {
      const currentSize = xtermStore.getSize(props.tabId) ?? size
      execStore.sendResize(props.tabId, { rows: currentSize.rows, cols: currentSize.cols })
    }
    if (isReconnect) {
      console.log(`[ExecPanel] Reconnected terminal: ${props.tabId}`)
    }
  } catch (err) {
    xtermStore.write(props.tabId, `\r\n[Failed to connect: ${err}]\r\n`)
  }
}

async function reconnect() {
  // Destroy both exec session and terminal
  await execStore.destroySession(props.tabId)
  xtermStore.destroy(props.tabId)
  // Reinitialize
  await initSession()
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

