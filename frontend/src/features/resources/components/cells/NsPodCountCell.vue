<script lang="ts" setup>
/**
 * NsPodCountCell — Pod count display for namespace columns.
 *
 * Format: "15 (12+3)" when pending > 0, or "12" when no pending pods.
 * Color: text-status-warning when pending > 0, text-foreground otherwise.
 * Tooltip: "Pods: 15 total\nScheduled: 12\nPending: 3"
 *
 * Edge cases:
 *   - metrics absent → empty cell (enricher not ready)
 *   - pod_count_pending = 0 → show scheduled count only (no parens)
 *   - pod_count_total = 0 → unreachable (Scout deletes spec cache at 0 pods,
 *     GetMetrics() returns nil → metrics = undefined → empty cell above)
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { Tooltip, TooltipTrigger, TooltipContent } from '@/components/ui/tooltip'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

const metrics = computed(() => props.row.structuredData?.metrics ?? null)

const total = computed(() =>
  metrics.value !== null ? Number(metrics.value.pod_count_total ?? 0) : null
)
const scheduled = computed(() =>
  metrics.value !== null ? Number(metrics.value.pod_count_scheduled ?? 0) : null
)
const pending = computed(() =>
  metrics.value !== null ? Number(metrics.value.pod_count_pending ?? 0) : null
)

// "15 (12+3)" or "12"
const displayText = computed(() => {
  if (total.value === null) return ''
  if (pending.value !== null && pending.value > 0) {
    return `${total.value} (${scheduled.value}+${pending.value})`
  }
  // pending = 0: show scheduled (same as total when no pending)
  return String(scheduled.value ?? total.value)
})

const colorClass = computed(() =>
  pending.value !== null && pending.value > 0
    ? 'text-status-warning'
    : 'text-foreground'
)

const tooltipText = computed(() => {
  if (total.value === null) return null
  return `Pods: ${total.value} total\nScheduled: ${scheduled.value ?? 0}\nPending: ${pending.value ?? 0}`
})
</script>

<template>
  <!-- Empty cell: metrics not yet available -->
  <span v-if="!metrics" />

  <Tooltip v-else :delay-duration="500" :disabled="!tooltipText">
    <TooltipTrigger as-child>
      <span :class="['font-mono text-xs', colorClass]">{{ displayText }}</span>
    </TooltipTrigger>
    <TooltipContent v-if="tooltipText" side="top" :side-offset="4" class="text-xs whitespace-pre">
      {{ tooltipText }}
    </TooltipContent>
  </Tooltip>
</template>
