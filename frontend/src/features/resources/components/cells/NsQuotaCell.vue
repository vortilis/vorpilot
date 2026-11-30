<script lang="ts" setup>
/**
 * NsQuotaCell — Quota used/hard display for namespace columns.
 *
 * Reads metrics.quotas[] (unknown[]) — array of ResourceQuota entries.
 * Sums hard and used across all quotas for the relevant key
 * (requests.cpu or requests.memory, determined by column.meta.type).
 *
 * Display: "4.50/10.00" (CPU) or "9216Mi/20Gi" (MEM)
 * Color: text-foreground (<80%), text-status-warning (80-95%), text-status-error (>=95%)
 * Empty cell when:
 *   - quotas absent (namespace has no ResourceQuota)
 *   - no quota contains the relevant key (e.g., only limits.cpu, not requests.cpu)
 *   - hardTotal = 0 (guard against division by zero)
 *
 * Known limitation: multiple ResourceQuota objects with same key results in
 * used being summed across all (pods counted once per quota that tracks them).
 * This is correct per K8s semantics when quotas track different resource types.
 * Double-counting only occurs if 2+ quotas both define requests.cpu (rare).
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { parseCpuValue, parseMemValue, formatCpuSmart, formatMemHuman } from '@/lib/k8sResourceParsers'
import { aggregateNsQuota } from '@/lib/metricBarUtils'
import { Tooltip, TooltipTrigger, TooltipContent } from '@/components/ui/tooltip'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

const metricType = computed(() =>
  (props.column.meta?.type ?? 'cpu') as 'cpu' | 'mem'
)

// Quota key in ResourceQuota hard/used maps
const quotaKey = computed(() =>
  metricType.value === 'cpu' ? 'requests.cpu' : 'requests.memory'
)

const metrics = computed(() => props.row.structuredData?.metrics ?? null)

// Runtime cast — the type was extended to allow unknown[]
const quotas = computed(() => {
  const raw = metrics.value?.quotas
  if (!Array.isArray(raw) || raw.length === 0) return []
  return raw as any[]
})

const parser = computed(() =>
  metricType.value === 'cpu' ? parseCpuValue : parseMemValue
)
const fmt = computed(() =>
  metricType.value === 'cpu' ? formatCpuSmart : formatMemHuman
)

// Aggregate hard and used totals via shared helper
const totals = computed(() =>
  aggregateNsQuota(quotas.value, quotaKey.value, parser.value)
)

// hasQuota: true when at least one quota provides the relevant key with hard > 0
const hasQuota = computed(() => totals.value.hardTotal > 0)

// 3-level color class (inline — no metricBarUtils helper, output is Tailwind class)
const colorClass = computed(() => {
  if (!hasQuota.value) return 'text-foreground'
  const { usedTotal, hardTotal } = totals.value
  if (usedTotal >= hardTotal * 0.95) return 'text-status-error'
  if (usedTotal >= hardTotal * 0.8) return 'text-status-warning'
  return 'text-foreground'
})

// Unit suffix for formatters: CPU values are in millicores (need 'm' suffix)
const unitSuffix = computed(() => metricType.value === 'cpu' ? 'm' : '')

const displayText = computed(() => {
  if (!hasQuota.value) return ''
  const { usedTotal, hardTotal } = totals.value
  return `${fmt.value(String(usedTotal) + unitSuffix.value)}/${fmt.value(String(hardTotal) + unitSuffix.value)}`
})

// Tooltip: show quota names and percentage
const tooltipLines = computed((): string[] => {
  if (!hasQuota.value) return []
  const { usedTotal, hardTotal } = totals.value
  const pct = ((usedTotal / hardTotal) * 100).toFixed(1)
  const lines: string[] = []
  // List quota names for context (max 3 to avoid tooltip overflow)
  const names = quotas.value
    .filter((q: any) => q.hard?.[quotaKey.value] !== undefined)
    .map((q: any) => q.name ?? 'unknown')
    .slice(0, 3)
  if (names.length > 0) {
    lines.push(`Quota: ${names.join(', ')}`)
  }
  const keyLabel = metricType.value === 'cpu' ? 'CPU Requests' : 'MEM Requests'
  lines.push(`${keyLabel}: ${fmt.value(String(usedTotal) + unitSuffix.value)} / ${fmt.value(String(hardTotal) + unitSuffix.value)} (${pct}%)`)
  return lines
})
</script>

<template>
  <!-- Empty cell: no quotas or no relevant key -->
  <span v-if="!hasQuota" />

  <Tooltip v-else :delay-duration="500" :disabled="tooltipLines.length === 0">
    <TooltipTrigger as-child>
      <span :class="['font-mono text-xs', colorClass]">{{ displayText }}</span>
    </TooltipTrigger>
    <TooltipContent v-if="tooltipLines.length" side="top" :side-offset="4" class="text-xs space-y-0.5">
      <p v-for="line in tooltipLines" :key="line">{{ line }}</p>
    </TooltipContent>
  </Tooltip>
</template>
