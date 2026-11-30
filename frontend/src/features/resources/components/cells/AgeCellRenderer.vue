<script lang="ts" setup>
/**
 * AgeCellRenderer - Dynamic age cell with 2-second tick
 *
 * Computes age from row.creationTimestamp, updated reactively.
 * Falls back to server-provided cells[] value when no timestamp.
 * Format: <60s → "Xs", 1-59m → "Xm", 1-23h → "Xh", >=1d → "Xd"
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { useAgeTick } from '@/composables/useAgeTick'
import { formatAge } from '@/utils/formatAge'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

const { now } = useAgeTick()

const displayAge = computed(() => {
  const ts = props.row.creationTimestamp
  if (ts) return formatAge(now.value - ts.getTime())
  if (props.column.cellIndex >= 0) return props.row.cells[props.column.cellIndex] ?? ''
  return ''
})
</script>

<template>
  <span class="cell-value-date">{{ displayAge }}</span>
</template>

<style scoped>
.cell-value-date {
  font-family: monospace;
  font-size: 0.75rem;
  color: var(--muted-foreground);
}
</style>
