<!--
  HealthTopBar - Top summary bar for Cluster Health Dashboard.

  Shows:
    - Node status badge (ready/total)
    - Pod counters (running, pending, failed)
    - CPU / RAM usage bars
    - Refresh button (tears down all subscriptions/polling and restarts)
    - Polling progress indicator (unobtrusive, right edge)
    - Connection health dot (visible only on reconnecting/error)
-->
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useNow } from '@vueuse/core'
import { RefreshCw } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import HealthHeroGauges from './HealthHeroGauges.vue'
import { degradedConnectionText } from '@/lib/remoteClusterStatus'
import type { NodeSummary, PodSummary, ResourceUsage, PollingProgress } from '../../lib/healthTypes'

type ConnectionHealth = 'live' | 'reconnecting' | 'error' | 'unreachable' | 'degraded' | null

interface Props {
  nodeSummary: NodeSummary
  podSummary: PodSummary
  cpuTotal: ResourceUsage
  ramTotal: ResourceUsage
  pollingProgress: PollingProgress
  connectionHealth: ConnectionHealth
  /** "Degraded · <reason>" of a remote cluster, for the amber dot's title */
  degradedSummary?: string
}

const props = defineProps<Props>()
const emit = defineEmits<{ refresh: [] }>()

const isRefreshing = ref(false)

function handleRefresh() {
  isRefreshing.value = true
  emit('refresh')
}

// Reset spin when polling cycle completes after refresh.
// connectionHealth doesn't transition during restart (stop() doesn't reset refs),
// so pollingProgress.state === 'done' is the reliable completion signal.
watch(() => props.pollingProgress.state, (val) => {
  if (val === 'done' && isRefreshing.value) {
    isRefreshing.value = false
  }
})

// Live-updating relative time (updates every second via useNow)
const now = useNow({ interval: 1000 })
const timeSinceUpdate = computed(() => {
  if (!props.pollingProgress.lastUpdated) return null
  const diffSec = Math.max(0, Math.floor((now.value.getTime() - props.pollingProgress.lastUpdated.getTime()) / 1000))
  if (diffSec < 60) return `${diffSec}s ago`
  const diffMin = Math.floor(diffSec / 60)
  return `${diffMin}m ago`
})

const progressText = computed(() => {
  const p = props.pollingProgress
  if (p.state === 'polling') return `Updating ${p.completed}/${p.total}...`
  if (p.state === 'retrying' && p.failedNodes.length > 0) {
    const count = p.failedNodes.length
    const suffix = timeSinceUpdate.value ? ` · ${timeSinceUpdate.value}` : ''
    return `Retrying ${count} node${count > 1 ? 's' : ''}${suffix}`
  }
  if (p.state === 'done' && timeSinceUpdate.value) {
    return `Updated ${timeSinceUpdate.value}`
  }
  if (p.state === 'error' && p.failedNodes.length > 0) {
    return `${p.failedNodes.length} node${p.failedNodes.length > 1 ? 's' : ''} unreachable`
  }
  return ''
})

const progressBarWidth = computed(() => {
  if (props.pollingProgress.state !== 'polling') return '0%'
  const { completed, total } = props.pollingProgress
  return total > 0 ? `${Math.round((completed / total) * 100)}%` : '0%'
})

// Connection health dot — only visible when stream is degraded (not live/null)
const connectionDotClass = computed(() => {
  if (props.connectionHealth === 'error' || props.connectionHealth === 'unreachable') return 'bg-status-error'
  if (props.connectionHealth === 'reconnecting') return 'bg-status-warning animate-pulse'
  // Remote connection DEGRADED: solid amber; recoverable, nothing is stopped.
  if (props.connectionHealth === 'degraded') return 'bg-status-warning'
  return null // live or null — no indicator
})

const connectionDotTitle = computed(() => {
  switch (props.connectionHealth) {
    case 'unreachable': return 'Cluster unreachable'
    case 'error': return 'Stream error'
    case 'degraded': return degradedConnectionText(props.degradedSummary)
    default: return 'Reconnecting...'
  }
})
</script>

<template>
  <div class="bg-card border border-border rounded-sm">
    <div class="flex items-center gap-6 px-4 py-3 flex-wrap">
      <!-- Hero gauges (Nodes / Pods / CPU / RAM) — left block -->
      <HealthHeroGauges
        :node-summary="nodeSummary"
        :pod-summary="podSummary"
        :cpu-total="cpuTotal"
        :ram-total="ramTotal"
      />

      <!-- Polling progress + connection health + refresh (right edge) -->
      <div class="ml-auto flex items-center gap-2">
        <span
          v-if="connectionDotClass"
          :class="connectionDotClass"
          class="size-2 rounded-full shrink-0"
          :title="connectionDotTitle"
        />
        <span
          v-if="progressText"
          class="text-xs"
          :class="pollingProgress.state === 'error' || pollingProgress.state === 'polling' || pollingProgress.state === 'retrying' ? 'text-status-warning' : 'text-muted-foreground'"
        >
          {{ progressText }}
        </span>
        <Tooltip>
          <TooltipTrigger as-child>
            <Button variant="ghost" class="h-7 px-2 shrink-0" @click="handleRefresh">
              <RefreshCw class="size-3.5" :class="{ 'animate-spin': isRefreshing }" />
            </Button>
          </TooltipTrigger>
          <TooltipContent side="top" :side-offset="4">
            Refresh cluster health
          </TooltipContent>
        </Tooltip>
      </div>
    </div>

    <!-- Thin progress line (h-0.5) under top bar, visible only during polling -->
    <div class="h-0.5 w-full bg-muted overflow-hidden rounded-b-sm">
      <div
        class="h-full bg-primary transition-[width] duration-300"
        :class="pollingProgress.state === 'polling' ? 'opacity-100' : 'opacity-0'"
        :style="{ width: progressBarWidth }"
      />
    </div>
  </div>
</template>
