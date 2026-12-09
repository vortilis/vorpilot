<script setup lang="ts" generic="T extends string">
/**
 * ChoiceMenu — a compact pick of one of a few values (an operator, an effect,
 * required / preferred) for the Affinity dialog's rows: a small button showing
 * the choice and a dropdown of the options with a check at the chosen one.
 * The app's dropdowns, never a native <select>.
 */
import { computed } from 'vue'
import { ChevronDown } from 'lucide-vue-next'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'

const props = defineProps<{
  options: readonly { value: T; label: string }[]
  /** For screen readers: what is chosen ("Operator"). */
  name: string
}>()

const model = defineModel<T>({ required: true })
const label = computed(() => props.options.find(o => o.value === model.value)?.label ?? model.value)
</script>

<template>
  <DropdownMenu>
    <DropdownMenuTrigger as-child>
      <button
        type="button"
        class="inline-flex h-8 shrink-0 items-center gap-1 rounded-md border bg-background px-2 text-xs hover:bg-accent"
        :aria-label="`${name}: ${label}`"
      >
        {{ label }}
        <ChevronDown class="size-3 text-muted-foreground" />
      </button>
    </DropdownMenuTrigger>
    <DropdownMenuContent align="start">
      <DropdownMenuRadioGroup v-model="model">
        <DropdownMenuRadioItem v-for="option in options" :key="option.value" :value="option.value">
          {{ option.label }}
        </DropdownMenuRadioItem>
      </DropdownMenuRadioGroup>
    </DropdownMenuContent>
  </DropdownMenu>
</template>
