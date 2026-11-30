<script lang="ts" setup>
/**
 * MetricBarCell - Three-slot metric bar: usage | bar | request
 *
 * Renders: [usage text] [colored progress bar] [request text]
 * Wraps in shadcn Tooltip showing "Usage: X (N% of request) / Request: Y".
 * Color scheme: <80% green, 80-95% yellow, >=95% red.
 *
 * Props:
 * - row: ResourceRow with cells[]
 * - column: ServerColumn with meta.depIndices and meta.type
 *
 * Reads usage/request values from row.cells[] via column.meta.depIndices.
 * Parses K8s resource strings ("100m", "128Mi") to numeric values.
 * Bar fills proportionally; capped at 100% visual width.
 * When no request: only usage text shown, no bar.
 * When no data: cell is empty.
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { parseCpuValue, parseMemValue } from '@/lib/k8sResourceParsers'
import { Tooltip, TooltipTrigger, TooltipContent } from '@/components/ui/tooltip'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

// Resolve dep indices from column.meta
const depIndices = computed(() => {
  return (props.column.meta?.depIndices ?? {}) as Record<string, number>
})

const metricType = computed(() => {
  return (props.column.meta?.type ?? 'cpu') as 'cpu' | 'mem'
})

// Get raw values from cells
const usageRaw = computed(() => {
  const keys = metricType.value === 'cpu' ? 'cpu' : 'mem'
  const idx = depIndices.value[keys]
  if (idx === undefined) return ''
  return props.row.cells[idx] ?? ''
})

const requestRaw = computed(() => {
  const keys = metricType.value === 'cpu' ? 'cpu_req' : 'mem_req'
  const idx = depIndices.value[keys]
  if (idx === undefined) return ''
  return props.row.cells[idx] ?? ''
})

// Parse to numeric
const usageNum = computed(() => {
  const parser = metricType.value === 'cpu' ? parseCpuValue : parseMemValue
  return parser(usageRaw.value)
})

const requestNum = computed(() => {
  const parser = metricType.value === 'cpu' ? parseCpuValue : parseMemValue
  return parser(requestRaw.value)
})

// Calculate ratio (0..1+)
const ratio = computed<number | null>(() => {
  if (usageNum.value === null) return null
  if (requestNum.value === null || requestNum.value === 0) return null
  return usageNum.value / requestNum.value
})

// Bar width (capped at 100%)
const barWidth = computed(() => {
  if (ratio.value === null) return '0%'
  return `${Math.min(ratio.value * 100, 100)}%`
})

// Bar color based on ratio
const barColor = computed(() => {
  if (ratio.value === null) return 'transparent'
  if (ratio.value >= 0.95) return 'var(--status-error)'
  if (ratio.value >= 0.8) return 'var(--status-warning)'
  return 'var(--status-success)'
})

// Display text: usage value (raw string)
const usageText = computed(() => {
  if (!usageRaw.value || usageRaw.value === '-' || usageRaw.value === '<none>' || usageRaw.value === '<unknown>') return ''
  return usageRaw.value
})

// Display text: request value (raw string)
const requestText = computed(() => {
  if (!requestRaw.value || requestRaw.value === '-' || requestRaw.value === '<none>' || requestRaw.value === '<unknown>') return ''
  return requestRaw.value
})

// Percentage text for tooltip
const percentText = computed(() => {
  if (ratio.value === null) return null
  return `${Math.round(ratio.value * 100)}%`
})

// Whether usage exceeds request
const isOvercommit = computed(() => {
  return ratio.value !== null && ratio.value > 1
})

// Whether tooltip has any meaningful content to show
const hasTooltipContent = computed(() => {
  return !!(usageText.value || requestText.value)
})
</script>

<template>
  <Tooltip :delay-duration="500" :disabled="!hasTooltipContent">
    <TooltipTrigger as-child>
      <div class="metric-bar-cell">
        <!-- With request: usage | bar | request -->
        <template v-if="requestText">
          <span class="metric-label metric-label--left">{{ usageText }}</span>
          <div class="bar-track">
            <div
              class="bar-fill"
              :class="{ 'bar-fill--overcommit': isOvercommit }"
              :style="{ width: barWidth, backgroundColor: barColor }"
            />
          </div>
          <span class="metric-label metric-label--right">{{ requestText }}</span>
        </template>

        <!-- Without request: only usage text -->
        <span v-else-if="usageText" class="metric-label metric-label--left">{{ usageText }}</span>
      </div>
    </TooltipTrigger>

    <TooltipContent side="top" :side-offset="4" class="text-xs space-y-1">
      <p>
        <span class="text-muted-foreground">Usage:</span>
        <span class="ml-1 font-mono">{{ usageText }}</span>
        <span v-if="percentText" class="ml-1 text-muted-foreground">({{ percentText }} of request)</span>
      </p>
      <p v-if="requestText">
        <span class="text-muted-foreground">Request:</span>
        <span class="ml-1 font-mono">{{ requestText }}</span>
      </p>
    </TooltipContent>
  </Tooltip>
</template>

<style scoped>
@import '@/styles/bar-base.css';

.metric-bar-cell {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

/* .bar-track, .bar-fill, .bar-fill--overcommit, .metric-label,
   .metric-label--usage, .metric-label--request removed —
   now imported from bar-base.css as .metric-label--left / --right */

/* keep component-specific styles only */
</style>
