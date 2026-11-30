<script lang="ts" setup>
/**
 * ReadyCountCell — Colored DESIRED/CURRENT/READY display for DaemonSets & ReplicaSets.
 *
 * Uses deps to access desired & ready values from hidden columns.
 * Displays a single column value (controlled by meta.displayColumn).
 * Color based on desired vs ready comparison:
 * - success: ready == desired
 * - warning: 0 < ready < desired
 * - error: ready == 0, desired > 0
 * - muted: desired == 0
 *
 * When row is muted (row.uiColor === 'muted'), defers coloring to parent td.
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { computeReadyCountColor } from '@/config/workloadStatusCompute'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

const depIndices = computed(() => {
  return (props.column.meta?.depIndices ?? {}) as Record<string, number>
})

const displayColumn = computed(() => {
  return (props.column.meta?.displayColumn ?? 'ready') as string
})

const displayValue = computed(() => {
  const idx = depIndices.value[displayColumn.value]
  if (idx === undefined) return ''
  return props.row.cells[idx] ?? ''
})

const desiredRaw = computed(() => {
  const idx = depIndices.value.desired
  if (idx === undefined) return ''
  return props.row.cells[idx] ?? ''
})

const readyRaw = computed(() => {
  const idx = depIndices.value.ready
  if (idx === undefined) return ''
  return props.row.cells[idx] ?? ''
})

const colorClass = computed(() => {
  if (props.row.uiColor === 'muted') return undefined

  const color = computeReadyCountColor(desiredRaw.value, readyRaw.value)
  switch (color) {
    case 'success': return 'text-status-success'
    case 'warning': return 'text-status-warning'
    case 'error': return 'text-status-error'
    case 'muted': return 'text-muted-foreground'
    default: return undefined
  }
})
</script>

<template>
  <span :class="colorClass">{{ displayValue }}</span>
</template>
