<script lang="ts" setup>
/**
 * CellRenderer - Display cell value with type-based formatting
 *
 * Server provides pre-formatted cell values (like kubectl output).
 * This component applies minimal styling based on column type:
 * - name: Default text
 * - date: Monospace, muted color (server formats as "5d", "2h", etc.)
 * - number: Monospace
 * - text: Default styling
 *
 * Props:
 * - value: Pre-formatted cell value from server
 * - column: ServerColumn with type information
 */
import { computed } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'

const props = defineProps<{
  value: string
  column: ServerColumn
}>()

/**
 * Display value with fallback for empty
 */
/** K8s placeholder values that should display as empty */
const K8S_EMPTY_VALUES = ['<unknown>', '<none>']

const displayValue = computed(() => {
  if (!props.value && props.value !== '0') return ''
  if (K8S_EMPTY_VALUES.includes(props.value)) return ''
  return props.value
})

/**
 * CSS class based on column type
 */
const cellClass = computed(() => {
  const classes: string[] = []

  switch (props.column.type) {
    case 'name':
      classes.push('cell-value-name')
      break
    case 'date':
      classes.push('cell-value-date')
      break
    case 'number':
      classes.push('cell-value-number')
      break
    default:
      classes.push('cell-value-text')
  }

  return classes
})
</script>

<template>
  <span :class="cellClass">{{ displayValue }}</span>
</template>

<style scoped>
.cell-value-name {
  /* Inherit color from parent (allows row-level styling like PF status) */
  color: inherit;
}

.cell-value-date {
  font-family: monospace;
  font-size: 0.75rem;
  color: var(--muted-foreground);
}

.cell-value-number {
  font-family: monospace;
  font-size: 0.75rem;
  /* Inherit color from parent */
  color: inherit;
}

.cell-value-text {
  /* Inherit color from parent (allows row-level styling like PF status) */
  color: inherit;
}
</style>
