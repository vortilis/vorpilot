<script setup lang="ts">
/**
 * LabelContextMenu Component
 *
 * Context menu for label filtering options.
 * Wraps trigger element and provides filter actions.
 */
import { computed } from 'vue'
import { useLabelFilterStore, type FilterType } from '@/stores/labelFilterStore'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Plus, Minus, Check, X, Columns3 } from 'lucide-vue-next'
import { useLabelColumnAction } from '@/composables/useLabelColumnAction'

const props = defineProps<{
  labelKey: string
  labelValue: string
  /** When provided, enables "Add to label columns" action */
  resourceType?: string
}>()

const filterStore = useLabelFilterStore()

interface MenuOption {
  label: string
  type: FilterType
  value?: string
  icon: typeof Plus
}

// Value-based options (use specific label value)
// IMPORTANT: computed for reactivity when props change
const valueOptions = computed<MenuOption[]>(() => [
  { label: 'Include', type: 'equals', value: props.labelValue, icon: Plus },
  { label: 'Exclude', type: 'notEquals', value: props.labelValue, icon: Minus },
])

// Key-based options (ignore value, match by key existence)
// Static, don't depend on props.labelValue
const keyOptions: MenuOption[] = [
  { label: 'Has key', type: 'exists', icon: Check },
  { label: 'Missing key', type: 'notExists', icon: X },
]

function isActive(opt: MenuOption): boolean {
  return filterStore.hasFilter(props.labelKey, opt.value, opt.type)
}

function handleSelect(opt: MenuOption): void {
  filterStore.toggleFilter({
    key: props.labelKey,
    value: opt.value,
    type: opt.type,
  })
}

// Column action (only used when resourceType is provided)
const { addLabelColumn } = useLabelColumnAction()

function handleAddColumn(): void {
  if (!props.resourceType) return
  addLabelColumn(props.resourceType, props.labelKey)
}
</script>

<template>
  <DropdownMenu>
    <DropdownMenuTrigger as-child>
      <slot />
    </DropdownMenuTrigger>

    <DropdownMenuContent align="start" class="min-w-[160px] p-1">
      <!-- Value-based options -->
      <DropdownMenuItem
        v-for="opt in valueOptions"
        :key="opt.type"
        class="flex items-center gap-2 px-2.5 py-1.5 text-[0.8125rem] whitespace-nowrap"
        @click="handleSelect(opt)"
      >
        <component :is="opt.icon" class="h-3.5 w-3.5 shrink-0" :class="isActive(opt) ? 'text-primary' : 'text-muted-foreground'" />
        <span class="text-muted-foreground">{{ opt.label }}</span>
        <span class="font-mono">{{ props.labelKey }}={{ props.labelValue }}</span>
      </DropdownMenuItem>

      <DropdownMenuSeparator class="my-1" />

      <!-- Key-based options -->
      <DropdownMenuItem
        v-for="opt in keyOptions"
        :key="opt.type"
        class="flex items-center gap-2 px-2.5 py-1.5 text-[0.8125rem] whitespace-nowrap"
        @click="handleSelect(opt)"
      >
        <component :is="opt.icon" class="h-3.5 w-3.5 shrink-0" :class="isActive(opt) ? 'text-primary' : 'text-muted-foreground'" />
        <span class="text-muted-foreground">{{ opt.label }}</span>
        <span class="font-mono">{{ props.labelKey }}</span>
      </DropdownMenuItem>

      <!-- Label column action (only when resourceType available) -->
      <template v-if="resourceType">
        <DropdownMenuSeparator class="my-1" />
        <DropdownMenuItem
          class="flex items-center gap-2 px-2.5 py-1.5 text-[0.8125rem] whitespace-nowrap"
          @click="handleAddColumn"
        >
          <Columns3 class="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
          <span>Add to label columns</span>
        </DropdownMenuItem>
      </template>
    </DropdownMenuContent>
  </DropdownMenu>
</template>
