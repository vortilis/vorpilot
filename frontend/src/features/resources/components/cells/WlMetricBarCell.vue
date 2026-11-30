<script lang="ts" setup>
/**
 * WlMetricBarCell — Metric bar for workload CPU/MEM columns.
 *
 * Two-value bar: [usage_text] [fill | track] [requests_text]
 * Reads data from row.structuredData.metrics.
 * metricType from column.meta.type: 'cpu' | 'mem'.
 *
 * Uses useMetricBar composable for shared parsing/color/fill logic.
 * Workload-specific: direct cpu_requests / memory_requests (no scheduled_ prefix).
 * No pending field (unlike namespaces).
 *
 * Empty cell when structuredData.metrics absent (~500ms enricher startup delay).
 * No-bar fallback: when requests = 0 (all pods best-effort QoS).
 *
 * Supports overcommit: workload usage can exceed requests for burstable QoS pods.
 * Bar shows striped pattern via .bar-fill--overcommit from bar-base.css.
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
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

// Workloads use direct field names: cpu_requests / memory_requests
// (unlike namespaces which use scheduled_cpu_requests)
const usageRaw = computed(() =>
  metrics.value ? String(metrics.value[`${prefix.value}_usage`] ?? '') : ''
)
const requestRaw = computed(() =>
  metrics.value ? String(metrics.value[`${prefix.value}_requests`] ?? '') : ''
)

const {
  hasBar, fillPercent, barColor, isOvercommit,
  usageText, requestText, usageReqPct,
} = useMetricBar(usageRaw, requestRaw, metricType)

const hasTooltipContent = computed(() => !!metrics.value)
const usageLabel = computed(() => metricType.value === 'cpu' ? 'CPU Usage' : 'MEM Usage')
const requestsLabel = computed(() => metricType.value === 'cpu' ? 'CPU Requests' : 'MEM Requests')
</script>

<template>
  <!-- Empty cell: metrics not yet available (enricher startup ~500ms) -->
  <div v-if="!metrics" class="wl-metric-bar-cell" />

  <!-- Metrics present: show bar or text-only fallback -->
  <Tooltip v-else :delay-duration="500" :disabled="!hasTooltipContent">
    <TooltipTrigger as-child>
      <div class="wl-metric-bar-cell">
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

        <!-- No-bar fallback: requests = 0 (best-effort QoS pods) -->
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
      </p>
    </TooltipContent>
  </Tooltip>
</template>

<style scoped>
@import '@/styles/bar-base.css';

.wl-metric-bar-cell {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}
</style>
