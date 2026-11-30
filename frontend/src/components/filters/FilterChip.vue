<script setup lang="ts">
/**
 * FilterChip Component
 *
 * Displays a single label or field filter as a removable chip.
 * Negative filters (notEquals, notExists) have a destructive style.
 * Field filters (variant="field") use orange/warning accent colors.
 */
import { computed } from 'vue'
import type { LabelFilter } from '@/stores/labelFilterStore'
import type { FieldFilter } from '@/stores/fieldFilterStore'
import { X } from 'lucide-vue-next'

const props = defineProps<{
  filter: LabelFilter | FieldFilter
  variant?: 'label' | 'field'
}>()

const emit = defineEmits<{
  remove: [id: string]
}>()

const displayText = computed((): string => {
  const { key, value, type } = props.filter
  switch (type) {
    case 'equals':
      return `${key}=${value}`
    case 'notEquals':
      return `${key}!=${value}`
    case 'exists':
      return key
    case 'notExists':
      return `!${key}`
    default: {
      // Exhaustive check - should never happen
      const _exhaustive: never = type
      return _exhaustive
    }
  }
})

const isNegative = computed(() =>
  props.filter.type === 'notEquals' || props.filter.type === 'notExists'
)

const chipClass = computed(() => {
  if (isNegative.value) {
    return 'bg-destructive/20 text-destructive border border-destructive/30'
  }
  if (props.variant === 'field') {
    return 'bg-status-warning/15 text-status-warning border border-status-warning/30'
  }
  return 'bg-muted text-foreground border border-border'
})
</script>

<template>
  <span
    :class="[
      'inline-flex items-center gap-1 px-2 py-0.5 rounded-xs text-xs font-mono',
      chipClass
    ]"
  >
    {{ displayText }}
    <button
      type="button"
      :aria-label="`Remove filter ${displayText}`"
      class="ml-0.5 hover:text-foreground focus-visible:outline-hidden focus-visible:ring-1 focus-visible:ring-ring"
      @click="emit('remove', filter.id)"
    >
      <X class="h-3 w-3" />
    </button>
  </span>
</template>
