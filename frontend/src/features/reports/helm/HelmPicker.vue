<!--
  HelmPicker — a one-of-many picker for the Helm pages' filters, built on the
  app's dropdown menu so it follows the theme (a native select draws the OS
  menu). The chosen option carries a check mark, as in the namespace selector.
  An option may carry a hint on its right, such as a count.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { Check, ChevronDown } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'

export interface HelmPickerOption {
  value: string
  label: string
  /** Shown on the option's right, e.g. how many releases a namespace holds. */
  hint?: string
}

const props = defineProps<{
  options: HelmPickerOption[]
  /** Accessible name of the trigger (the picker shows only the current option). */
  label: string
  /** Trigger height: 'sm' next to h-8 inputs, 'xs' in a toolbar of h-7 buttons. */
  size?: 'sm' | 'xs'
}>()
const model = defineModel<string>({ required: true })

const current = computed(() => props.options.find(o => o.value === model.value)?.label ?? model.value)
</script>

<template>
  <DropdownMenu>
    <DropdownMenuTrigger as-child>
      <Button
        variant="outline"
        size="sm"
        :aria-label="label"
        class="justify-between gap-1 font-normal"
        :class="size === 'xs' ? 'h-7 px-2 text-xs' : 'h-8 px-2 text-sm'"
      >
        <span class="truncate max-w-48">{{ current }}</span>
        <ChevronDown class="size-3.5 opacity-60" />
      </Button>
    </DropdownMenuTrigger>
    <DropdownMenuContent align="start" class="max-h-80 overflow-y-auto">
      <DropdownMenuItem
        v-for="option in options"
        :key="option.value"
        :aria-current="option.value === model ? 'true' : undefined"
        @select="model = option.value"
      >
        <Check :class="option.value === model ? 'opacity-100' : 'opacity-0'" />
        <span class="truncate">{{ option.label }}</span>
        <span v-if="option.hint" class="ml-auto pl-3 text-xs tabular-nums text-muted-foreground">{{ option.hint }}</span>
      </DropdownMenuItem>
    </DropdownMenuContent>
  </DropdownMenu>
</template>
