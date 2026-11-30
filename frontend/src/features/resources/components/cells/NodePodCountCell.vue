<script lang="ts" setup>
/**
 * NodePodCountCell — Pods "current/capacity" display for node columns.
 *
 * Reads pod_count and pods_capacity from row.structuredData.metrics.
 * Color thresholds: <80% normal, >=80% warning, >=95% error.
 * Tooltip: "Pods: 42 of 110 (38.2%)"
 * Edge cases: empty metrics → empty cell; pods_capacity=0 → count only.
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { getPodCountColorClass, getPodCountDisplayText } from '@/lib/metricBarUtils'
import { Tooltip, TooltipTrigger, TooltipContent } from '@/components/ui/tooltip'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

const metrics = computed(() => props.row.structuredData?.metrics ?? null)

const podCount = computed(() =>
  metrics.value !== null ? Number(metrics.value.pod_count ?? 0) : null
)
const podsCapacity = computed(() =>
  metrics.value !== null ? Number(metrics.value.pods_capacity ?? 0) : null
)

// Ratio (0..1+), null when no data or capacity = 0
const ratio = computed(() => {
  if (podCount.value === null || podsCapacity.value === null) return null
  if (podsCapacity.value === 0) return null
  return podCount.value / podsCapacity.value
})

// Display text and color (via metricBarUtils)
const displayText = computed(() =>
  getPodCountDisplayText(podCount.value, podsCapacity.value)
)

const colorClass = computed(() => getPodCountColorClass(ratio.value))

// Tooltip text
const tooltipText = computed(() => {
  if (podCount.value === null || !podsCapacity.value) return null
  const pct = (ratio.value! * 100).toFixed(1)
  return `Pods: ${podCount.value} of ${podsCapacity.value} (${pct}%)`
})
</script>

<template>
  <!-- Empty cell: metrics not yet available -->
  <span v-if="!metrics" />

  <Tooltip v-else :delay-duration="500" :disabled="!tooltipText">
    <TooltipTrigger as-child>
      <span :class="['font-mono text-xs', colorClass]">{{ displayText }}</span>
    </TooltipTrigger>
    <TooltipContent v-if="tooltipText" side="top" :side-offset="4" class="text-xs">
      {{ tooltipText }}
    </TooltipContent>
  </Tooltip>
</template>
