<script lang="ts" setup>
/**
 * SuspendCell — Colored SUSPEND display for CronJobs.
 *
 * "True" → warning color, "False" → no color.
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'

const props = defineProps<{
  row: ResourceRow
  column: ServerColumn
}>()

const value = computed(() => props.row.cells[props.column.cellIndex] ?? '')

const colorClass = computed(() => {
  if (value.value === 'True') return 'text-status-warning'
  return undefined
})
</script>

<template>
  <span :class="colorClass">{{ value }}</span>
</template>
