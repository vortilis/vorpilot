<script lang="ts" setup>
/**
 * RelativeTimeCell - Live-ticking cell for HumanDuration values
 *
 * Parses Go HumanDuration strings (e.g. "5m", "2h3m") into approximate
 * timestamps, then re-renders every 2s via useAgeTick.
 * Static mode: when row.uiColor is 'muted' (Complete) or 'error' (Failed),
 * shows raw cell value without ticking. Server sends static duration for both.
 * Fallback: raw cell string if parsing fails.
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { useAgeTick } from '@/composables/useAgeTick'
import { formatAge } from '@/utils/formatAge'
import { parseHumanDuration } from '@/utils/parseHumanDuration'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

const { now } = useAgeTick()

const rawValue = computed(() => props.row.cells[props.column.cellIndex] ?? '')

const parsedSeconds = computed(() => parseHumanDuration(rawValue.value))

// Approximate the original timestamp: Date.now() - parsedDuration
// Recalculates only when row changes (new data from Scout), not on tick.
// Date.now() is NOT reactive — computed caches until parsedSeconds changes.
const approximateTimestamp = computed(() => {
  if (parsedSeconds.value === null) return null
  return Date.now() - parsedSeconds.value * 1000
})

// Static mode for finished jobs — Complete ('muted') and Failed ('error')
// Server sends static duration (completionTime - startTime) for both statuses.
const isStatic = computed(() =>
  props.row.uiColor === 'muted' || props.row.uiColor === 'error'
)

const displayValue = computed(() => {
  // Unparseable — show raw cell string
  if (parsedSeconds.value === null) return rawValue.value
  // Finished jobs — static display, no ticking
  if (isStatic.value) return rawValue.value
  // Live ticking
  if (approximateTimestamp.value === null) return rawValue.value
  return formatAge(now.value - approximateTimestamp.value)
})
</script>

<template>
  <span class="cell-value-date">{{ displayValue }}</span>
</template>

<style scoped>
.cell-value-date {
  font-family: monospace;
  font-size: 0.75rem;
  color: var(--muted-foreground);
}
</style>
