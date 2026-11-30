<script lang="ts" setup>
/**
 * JobStatusCell — Colored STATUS display for Jobs.
 *
 * Maps job status text to color:
 * - muted: Complete
 * - error: Failed
 * - info: Running
 * - warning: Suspended, Pending
 *
 * When row is muted (row.uiColor === 'muted'), defers coloring to parent td.
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { computeJobStatusColor } from '@/config/workloadStatusCompute'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

const value = computed(() => props.row.cells[props.column.cellIndex] ?? '')

const colorClass = computed(() => {
  if (props.row.uiColor === 'muted') return undefined

  const color = computeJobStatusColor(value.value)
  switch (color) {
    case 'error': return 'text-status-error'
    case 'info': return 'text-status-info'
    case 'warning': return 'text-status-warning'
    case 'muted': return 'text-muted-foreground'
    default: return undefined
  }
})
</script>

<template>
  <span :class="colorClass">{{ value }}</span>
</template>
