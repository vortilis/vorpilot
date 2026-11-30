/**
 * SessionCard - Port forward session card with info and actions
 *
 * Displays session status, target info, port mapping with service detection.
 * Actions: Open (browser, if applicable), Copy URL, Close, Remove (closed only).
 */
<script setup lang="ts">
import { computed, type Component } from 'vue'
import { Button } from '@/components/ui/button'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/components/ui/tooltip'
import { usePortForwardStore, type PortForwardSession } from '@/stores/portForwardStore'
import { BrowserOpenURL } from '../../../../wailsjs/runtime/runtime'
import {
  ExternalLink, Copy, X, Trash2, Loader2,
  Database, Globe, Lock, Activity, MessageSquare, Server,
  Code, Search, BarChart, Mail, Terminal, Network, HardDrive,
  FileText, Cpu, Circle, Zap, FileJson, GitBranch, Package, Key, Users,
} from 'lucide-vue-next'
import { getPortMeta, isBrowserOpenable } from '@/lib/portMeta'
import { useClusterSubscriptionGate } from '@/composables/useClusterSubscriptionGate'
import { degradedConnectionText } from '@/lib/remoteClusterStatus'
import { copyToClipboard } from '@/utils/clipboard'

const props = defineProps<{
  session: PortForwardSession
}>()

const portForwardStore = usePortForwardStore()

// Use targetPort to detect service type (e.g., 5432 = PostgreSQL)
const portMeta = computed(() => getPortMeta(props.session.targetPort))
const canOpenInBrowser = computed(() => isBrowserOpenable(props.session.targetPort))
const isUsable = computed(() =>
  props.session.status === 'active' ||
  props.session.status === 'unhealthy' ||
  props.session.status === 'attached'
)
// URL uses localPort for address, but targetPort for protocol detection
const localUrl = computed(() => {
  const meta = getPortMeta(props.session.targetPort)
  if (meta.protocol === 'tcp') return `localhost:${props.session.localPort}`
  return `${meta.protocol}://localhost:${props.session.localPort}`
})

/** Map icon name to component */
const iconMap: Record<string, Component> = {
  Database, Globe, Lock, Activity, MessageSquare, Server,
  Code, Search, BarChart, Mail, Terminal, Network, HardDrive,
  FileText, Cpu, Circle, Zap, FileJson, GitBranch, Package, Key, Users,
}
const serviceIcon = computed(() => iconMap[portMeta.value.icon || 'Circle'] || Circle)

/** Parse healthError to separate connection stats from actual errors */
const parsedHealth = computed(() => {
  const raw = props.session.healthError || ''
  const separator = ' | Connections:'
  const idx = raw.indexOf(separator)
  if (idx === -1) {
    return { error: raw, stats: '' }
  }
  return {
    error: raw.slice(0, idx).trim(),
    stats: 'Connections:' + raw.slice(idx + separator.length),
  }
})

// A usable session on a DEGRADED remote cluster turns amber and stays
// open: the live list's remote health, not the session's own state.
const { degraded, degradedSummary } = useClusterSubscriptionGate(() => props.session.clusterId)
const tunnelDegraded = computed(() => isUsable.value && degraded.value)

/** Tooltip text: status + connection stats */
const statusTooltip = computed(() => {
  const parts: string[] = []
  if (tunnelDegraded.value) parts.push(degradedConnectionText(degradedSummary.value))
  // Status label
  switch (props.session.status) {
    case 'active': parts.push('Active'); break
    case 'unhealthy': parts.push('Unhealthy'); break
    case 'connecting': parts.push('Connecting...'); break
    case 'pending-helper': parts.push('Waiting for the helper'); break
    case 'attached': parts.push('Helper attached'); break
    case 'closing': parts.push('Closing...'); break
    case 'closed': parts.push('Closed'); break
  }
  // Connection stats if available
  if (parsedHealth.value.stats) {
    parts.push(parsedHealth.value.stats)
  }
  return parts.join('\n')
})

const statusClass = computed(() => {
  if (tunnelDegraded.value) return 'text-status-warning'
  switch (props.session.status) {
    case 'active':
    case 'attached': return 'text-status-success'
    case 'unhealthy': return 'text-status-warning'
    case 'pending-helper': return 'text-status-warning'
    case 'connecting': return 'text-muted-foreground'
    default: return 'text-muted-foreground'
  }
})

function handleOpen() {
  BrowserOpenURL(localUrl.value)
}

// copyToClipboard never throws: an uncaught clipboard refusal in this click
// handler would reach AppErrorBoundary and replace the whole app.
async function handleCopy() {
  await copyToClipboard(localUrl.value)
}

async function handleClose() {
  try {
    await portForwardStore.closeSession(props.session.sessionId)
  } catch (error) {
    console.warn('[SessionCard] Failed to close port-forward session:', error)
  }
}

function handleRemove() {
  portForwardStore.removeSession(props.session.sessionId)
}
</script>

<template>
  <div
    class="rounded-lg border bg-card p-4"
    :class="{ 'opacity-60': session.status === 'closed' }"
  >
    <!-- Header: Service icon (colored by status, with tooltip) + Target name -->
    <div class="flex items-center gap-2 mb-1">
      <TooltipProvider>
        <Tooltip>
          <TooltipTrigger as-child>
            <component
              :is="serviceIcon"
              :class="[statusClass, ['connecting', 'pending-helper', 'closing'].includes(session.status) && 'animate-pulse']"
              class="size-5 shrink-0 cursor-default"
            />
          </TooltipTrigger>
          <TooltipContent side="top" class="whitespace-pre-line text-xs">
            {{ statusTooltip }}
          </TooltipContent>
        </Tooltip>
      </TooltipProvider>
      <span class="font-medium truncate">{{ session.targetName }}</span>
      <span v-if="session.mode === 'remote'" class="ml-auto text-[10px] uppercase tracking-wide text-muted-foreground">
        Remote
      </span>
    </div>

    <!-- Meta: Type + Namespace -->
    <div class="text-xs text-muted-foreground mb-2 space-y-0.5">
      <div>{{ session.targetType === 'pod' ? 'Pod' : 'Service' }}</div>
      <div>{{ session.namespace }}</div>
    </div>

    <!-- Port mapping -->
    <div class="flex items-center gap-2 text-sm mb-3">
      <code class="bg-muted px-2 py-1 rounded">
        localhost:{{ session.localPort }} → {{ session.targetPort }}
      </code>
      <span class="text-xs text-muted-foreground">{{ portMeta.label }}</span>
    </div>

    <!-- Health error if any (connection stats moved to icon tooltip) -->
    <div v-if="parsedHealth.error" class="text-sm text-status-warning mb-3">
      {{ parsedHealth.error }}
    </div>

    <!-- Actions -->
    <div class="flex gap-2">
      <Button
        v-if="isUsable && canOpenInBrowser"
        size="sm"
        variant="outline"
        @click="handleOpen"
      >
        <ExternalLink class="size-4 mr-1" />
        Open
      </Button>
      <Button v-if="isUsable" size="sm" variant="outline" @click="handleCopy">
        <Copy class="size-4 mr-1" />
        Copy
      </Button>
      <Button
        v-if="session.status !== 'closed'"
        size="sm"
        variant="outline"
        :disabled="session.status === 'closing'"
        @click="handleClose"
      >
        <Loader2 v-if="session.status === 'closing'" class="size-4 mr-1 animate-spin" />
        <X v-else class="size-4 mr-1" />
        {{ session.status === 'closing' ? 'Closing' : 'Close' }}
      </Button>
      <Button
        v-if="session.status === 'closed'"
        size="sm"
        variant="ghost"
        @click="handleRemove"
      >
        <Trash2 class="size-4 mr-1" />
        Remove
      </Button>
    </div>
  </div>
</template>
