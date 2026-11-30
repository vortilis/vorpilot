<script lang="ts" setup>
/**
 * NodeMetricBarCell — Metric bar for node CPU/MEM columns.
 *
 * Three-value bar: [usage_text] [fill|request_mark|track] [allocatable_text]
 * Reads data from row.structuredData.metrics (no deps/depIndices).
 * metricType from column.meta.type: 'cpu' | 'mem' (consistent with MetricBarCell/pods).
 *
 * Color scheme (4 states) via metricBarUtils:
 *   usage < requests                         → green (status-success)
 *   usage >= requests, usage < 90% alloc     → yellow (status-warning)
 *   usage >= 90% alloc, usage < 99% alloc    → red (status-error)
 *   usage >= 99% alloc                       → striped red (status-error + gradient)
 *
 * Empty cell when structuredData.metrics absent (enricher not ready yet).
 * No-bar fallback when allocatable is 0 or absent.
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { parseCpuValue, parseMemValue, formatCpuCores, formatMemHuman } from '@/lib/k8sResourceParsers'
import {
  getNodeBarColor,
  getNodeBarCssColor,
  getNodeFillPercent,
  getNodeRequestMarkPercent,
} from '@/lib/metricBarUtils'
import { Tooltip, TooltipTrigger, TooltipContent } from '@/components/ui/tooltip'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

const metricType = computed(() =>
  (props.column.meta?.type ?? 'cpu') as 'cpu' | 'mem'
)

// Field name prefixes per metric type
const prefix = computed(() => metricType.value === 'cpu' ? 'cpu' : 'memory')

// Raw K8s quantity strings from structuredData.metrics
const metrics = computed(() => props.row.structuredData?.metrics ?? null)

const usageRaw = computed(() =>
  metrics.value ? String(metrics.value[`${prefix.value}_usage`] ?? '') : ''
)
const requestRaw = computed(() =>
  metrics.value ? String(metrics.value[`${prefix.value}_requests`] ?? '') : ''
)
const allocRaw = computed(() =>
  metrics.value ? String(metrics.value[`${prefix.value}_allocatable`] ?? '') : ''
)
const capacityRaw = computed(() =>
  metrics.value ? String(metrics.value[`${prefix.value}_capacity`] ?? '') : ''
)

// Parsed numeric values
const parser = computed(() =>
  metricType.value === 'cpu' ? parseCpuValue : parseMemValue
)
const usageNum = computed(() => parser.value(usageRaw.value))
const requestNum = computed(() => parser.value(requestRaw.value))
const allocNum = computed(() => parser.value(allocRaw.value))

// Whether bar can be rendered (requires allocatable > 0)
const hasBar = computed(() =>
  allocNum.value !== null && allocNum.value > 0 && usageNum.value !== null
)

// Fill percent (0-100, capped)
const fillPercent = computed(() => {
  if (!hasBar.value) return 0
  return getNodeFillPercent(usageNum.value!, allocNum.value!)
})

// Request mark position (0-100, capped)
const requestMarkPercent = computed(() => {
  if (!hasBar.value) return null
  return getNodeRequestMarkPercent(requestNum.value, allocNum.value!)
})

// 4-state color logic (via metricBarUtils)
const colorState = computed(() => {
  if (!hasBar.value || usageNum.value === null) return 'transparent'
  return getNodeBarColor(usageNum.value, requestNum.value, allocNum.value!)
})

const barColor = computed(() => {
  if (colorState.value === 'transparent') return 'transparent'
  return getNodeBarCssColor(colorState.value)
})

const isStriped = computed(() => colorState.value === 'error-striped')

// Human-readable formatter per metric type
const fmt = computed(() =>
  metricType.value === 'cpu' ? formatCpuCores : formatMemHuman
)

// Display labels (normalized: CPU → cores, MEM → Mi/Gi)
const usageText = computed(() => {
  if (!usageRaw.value || usageRaw.value === '-') return ''
  return fmt.value(usageRaw.value)
})
const allocText = computed(() => {
  if (!allocRaw.value || allocRaw.value === '-') return ''
  return fmt.value(allocRaw.value)
})

// Tooltip percentage of allocatable
const usageAllocPct = computed(() => {
  if (!hasBar.value) return null
  return `${(usageNum.value! / allocNum.value! * 100).toFixed(1)}%`
})
const requestAllocPct = computed(() => {
  if (!hasBar.value || requestNum.value === null || allocNum.value === null) return null
  return `${(requestNum.value / allocNum.value * 100).toFixed(1)}%`
})

const hasTooltipContent = computed(() => !!metrics.value)
</script>

<template>
  <!-- Empty cell: metrics not yet available (enricher pending ~500ms) -->
  <div v-if="!metrics" class="node-metric-bar-cell" />

  <!-- Metrics present: show bar or text-only fallback -->
  <Tooltip v-else :delay-duration="500" :disabled="!hasTooltipContent">
    <TooltipTrigger as-child>
      <div class="node-metric-bar-cell">
        <!-- Full bar: usage + fill + request mark + allocatable -->
        <template v-if="hasBar">
          <span class="metric-label metric-label--left">{{ usageText }}</span>
          <div class="bar-track">
            <!-- Fill -->
            <div
              class="bar-fill"
              :class="{ 'bar-fill--overcommit': isStriped }"
              :style="{ width: `${fillPercent}%`, backgroundColor: isStriped ? undefined : barColor }"
            />
            <!-- Request mark -->
            <div
              v-if="requestMarkPercent !== null"
              class="request-mark"
              :style="{ left: `${requestMarkPercent}%` }"
            />
          </div>
          <span class="metric-label metric-label--right">{{ allocText }}</span>
        </template>

        <!-- No-bar fallback: allocatable unknown, show usage text only -->
        <span v-else-if="usageText" class="metric-label metric-label--left">
          {{ usageText }}
        </span>
      </div>
    </TooltipTrigger>

    <TooltipContent side="top" :side-offset="4" class="text-xs space-y-1">
      <p>
        <span class="text-muted-foreground">Usage:</span>
        <span class="ml-1 font-mono">{{ usageText || '-' }}</span>
        <span v-if="usageAllocPct" class="ml-1 text-muted-foreground">
          ({{ usageAllocPct }} of allocatable)
        </span>
      </p>
      <p>
        <span class="text-muted-foreground">Requests:</span>
        <span class="ml-1 font-mono">{{ requestRaw ? fmt(requestRaw) : '-' }}</span>
        <span v-if="requestAllocPct" class="ml-1 text-muted-foreground">
          ({{ requestAllocPct }} of allocatable)
        </span>
      </p>
      <p>
        <span class="text-muted-foreground">Allocatable:</span>
        <span class="ml-1 font-mono">{{ allocText || '-' }}</span>
      </p>
      <p v-if="capacityRaw">
        <span class="text-muted-foreground">Capacity:</span>
        <span class="ml-1 font-mono">{{ fmt(capacityRaw) }}</span>
      </p>
    </TooltipContent>
  </Tooltip>
</template>

<style scoped>
@import '@/styles/bar-base.css';

.node-metric-bar-cell {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

/* Override bar-track to enable position:relative for .request-mark absolute positioning.
   Not in bar-base.css because MetricBarCell doesn't need it (no absolute children). */
.bar-track {
  position: relative;
}

/* Request mark — vertical tick showing requests position on bar */
.request-mark {
  position: absolute;
  top: 0;
  width: 2px;
  height: 100%;
  background: var(--foreground);
  opacity: 0.5;
  transform: translateX(-50%);
  pointer-events: none;
}
</style>
