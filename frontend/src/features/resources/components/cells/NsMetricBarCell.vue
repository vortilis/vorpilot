<script lang="ts" setup>
/**
 * NsMetricBarCell — Metric bar for namespace CPU/MEM columns.
 *
 * Two-value bar: [usage_text] [fill | track] [requests_text]
 * Reads data from row.structuredData.metrics.
 * metricType from column.meta.type: 'cpu' | 'mem'.
 *
 * Uses useMetricBar composable for shared parsing/color/fill logic.
 * Namespace-specific: scheduled_ prefix for requests, pending_ tooltip field.
 *
 * Empty cell when structuredData.metrics absent (enricher not ready, ~500ms).
 * No-bar fallback: when requests = 0 or absent (best-effort namespace).
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { formatCpuSmart, formatMemHuman } from '@/lib/k8sResourceParsers'
import { useMetricBar } from '@/composables/useMetricBar'
import { Tooltip, TooltipTrigger, TooltipContent } from '@/components/ui/tooltip'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

const metricType = computed(() =>
  (props.column.meta?.type ?? 'cpu') as 'cpu' | 'mem'
)
const prefix = computed(() => metricType.value === 'cpu' ? 'cpu' : 'memory')
const metrics = computed(() => props.row.structuredData?.metrics ?? null)

// Namespace uses 'scheduled_cpu_requests' / 'scheduled_memory_requests'
const usageRaw = computed(() =>
  metrics.value ? String(metrics.value[`${prefix.value}_usage`] ?? '') : ''
)
const requestRaw = computed(() =>
  metrics.value ? String(metrics.value[`scheduled_${prefix.value}_requests`] ?? '') : ''
)

const {
  hasBar, fillPercent, barColor, isOvercommit,
  usageText, requestText, usageReqPct,
} = useMetricBar(usageRaw, requestRaw, metricType)

// Pending requests — tooltip only (NS-specific, not in composable)
const pendingRaw = computed(() =>
  metrics.value ? String(metrics.value[`pending_${prefix.value}_requests`] ?? '') : ''
)
const fmt = computed(() =>
  metricType.value === 'cpu' ? formatCpuSmart : formatMemHuman
)
const pendingText = computed(() => {
  if (!pendingRaw.value || pendingRaw.value === '0' || pendingRaw.value === '-') return ''
  return fmt.value(pendingRaw.value)
})

const hasTooltipContent = computed(() => !!metrics.value)
const usageLabel = computed(() => metricType.value === 'cpu' ? 'CPU Usage' : 'MEM Usage')
const requestsLabel = computed(() => metricType.value === 'cpu' ? 'CPU Requests' : 'MEM Requests')
const pendingLabel = computed(() => metricType.value === 'cpu' ? 'Pending' : 'Pending')
</script>

<template>
  <!-- Empty cell: metrics not yet available (enricher pending ~500ms) -->
  <div v-if="!metrics" class="ns-metric-bar-cell" />

  <!-- Metrics present: show bar or text-only fallback -->
  <Tooltip v-else :delay-duration="500" :disabled="!hasTooltipContent">
    <TooltipTrigger as-child>
      <div class="ns-metric-bar-cell">
        <!-- Full bar: usage + fill + requests label -->
        <template v-if="hasBar">
          <span class="metric-label metric-label--left">{{ usageText }}</span>
          <div class="bar-track">
            <div
              :class="['bar-fill', { 'bar-fill--overcommit': isOvercommit }]"
              :style="{ width: `${fillPercent}%`, backgroundColor: isOvercommit ? undefined : barColor }"
            />
          </div>
          <span class="metric-label metric-label--right">{{ requestText }}</span>
        </template>

        <!-- No-bar fallback: requests=0 or absent (best-effort namespace) -->
        <!-- Show usage text only if usage is available -->
        <span v-else-if="usageText" class="metric-label metric-label--left">
          {{ usageText }}
        </span>
      </div>
    </TooltipTrigger>

    <TooltipContent side="top" :side-offset="4" class="text-xs space-y-1">
      <p>
        <span class="text-muted-foreground">{{ usageLabel }}:</span>
        <span class="ml-1 font-mono">{{ usageText || '-' }}</span>
        <span v-if="usageReqPct" class="ml-1 text-muted-foreground">
          ({{ usageReqPct }} of requests)
        </span>
      </p>
      <p>
        <span class="text-muted-foreground">{{ requestsLabel }}:</span>
        <span class="ml-1 font-mono">{{ requestText || '-' }}</span>
        <span class="ml-1 text-muted-foreground">(scheduled)</span>
      </p>
      <p v-if="pendingText">
        <span class="text-muted-foreground">{{ pendingLabel }}:</span>
        <span class="ml-1 font-mono">{{ pendingText }}</span>
      </p>
    </TooltipContent>
  </Tooltip>
</template>

<style scoped>
@import '@/styles/bar-base.css';

.ns-metric-bar-cell {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}
/* No .bar-track position:relative override needed — no request mark for namespaces */
</style>
