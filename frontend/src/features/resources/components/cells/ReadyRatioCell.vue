<script lang="ts" setup>
/**
 * ReadyRatioCell — Colored READY "X/Y" display for Deployments & StatefulSets.
 *
 * Parses "X/Y" ratio and applies color:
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
import { computeReadyRatioColor } from '@/config/workloadStatusCompute'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

const value = computed(() => props.row.cells[props.column.cellIndex] ?? '')

const colorClass = computed(() => {
  if (props.row.uiColor === 'muted') return undefined

  const color = computeReadyRatioColor(value.value)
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
  <span :class="colorClass">{{ value }}</span>
</template>
