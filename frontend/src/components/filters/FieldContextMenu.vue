<script setup lang="ts">
/**
 * FieldContextMenu Component
 *
 * Context menu for field selector filtering options.
 * Wraps trigger element and provides Include/Exclude actions
 * using real K8s field values (e.g., status.phase=Running).
 *
 * Shows 2 menu items: Include (equals) and Exclude (notEquals).
 * Active state is shown with a check icon when filter already exists.
 *
 * @see components/filters/LabelContextMenu.vue - mirrors this pattern
 * @see stores/fieldFilterStore.ts - store for filter state
 */
import { computed } from 'vue'
import { useFieldFilterStore, type FieldFilterType } from '@/stores/fieldFilterStore'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Check } from 'lucide-vue-next'

const props = defineProps<{
  /** K8s field selector path (e.g., "status.phase", "spec.nodeName") */
  fieldPath: string
  /** Current value from FocusedResource (e.g., "Running", "worker-1") */
  fieldValue: string | undefined
  /** Display label for accessibility/aria (e.g., "Phase", "Node") */
  displayLabel: string
}>()

const filterStore = useFieldFilterStore()

interface FieldMenuOption {
  label: string
  type: FieldFilterType
}

const menuOptions = computed<FieldMenuOption[]>(() => [
  { label: 'Include', type: 'equals' },
  { label: 'Exclude', type: 'notEquals' },
])

function isActive(type: FieldFilterType): boolean {
  if (!props.fieldValue) return false
  return filterStore.hasFilter(props.fieldPath, props.fieldValue, type)
}

function handleSelect(type: FieldFilterType): void {
  if (!props.fieldValue) return
  filterStore.toggleFilter({
    key: props.fieldPath,
    value: props.fieldValue,
    type,
  })
}

function getDisplayText(type: FieldFilterType): string {
  if (!props.fieldValue) return ''
  const op = type === 'equals' ? '=' : '!='
  return `${props.fieldPath}${op}${props.fieldValue}`
}
</script>

<template>
  <DropdownMenu v-if="fieldValue !== undefined">
    <DropdownMenuTrigger
      as-child
      :aria-label="`Filter by ${displayLabel}`"
    >
      <slot />
    </DropdownMenuTrigger>

    <DropdownMenuContent align="start" class="min-w-[200px] p-1">
      <DropdownMenuItem
        v-for="opt in menuOptions"
        :key="opt.type"
        class="flex items-center gap-2 px-2.5 py-1.5 text-[0.8125rem] whitespace-nowrap"
        @click="handleSelect(opt.type)"
      >
        <Check v-if="isActive(opt.type)" class="h-3.5 w-3.5 shrink-0" />
        <span v-else class="w-3.5 shrink-0" />
        <span class="text-muted-foreground">{{ opt.label }}</span>
        <span class="font-mono">{{ getDisplayText(opt.type) }}</span>
      </DropdownMenuItem>
    </DropdownMenuContent>
  </DropdownMenu>

  <!-- Render slot directly when fieldValue is undefined (no filtering possible) -->
  <template v-else>
    <slot />
  </template>
</template>
