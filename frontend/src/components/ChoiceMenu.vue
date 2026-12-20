<script setup lang="ts" generic="T extends string">
/**
 * ChoiceMenu — a compact pick of one of a few values (an operator, an effect,
 * required / preferred, a field's enum): a small button showing the choice and
 * a dropdown of the options with a check at the chosen one. The app's
 * dropdowns, never a native <select>. id lets a <label for> name the button;
 * wide stretches it to the width of a form field.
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
  id?: string
  wide?: boolean
  invalid?: boolean
}>()

const model = defineModel<T>({ required: true })
const label = computed(() => props.options.find(o => o.value === model.value)?.label ?? model.value)
</script>

<template>
  <DropdownMenu>
    <DropdownMenuTrigger as-child>
      <button
        :id="id"
        type="button"
        class="inline-flex shrink-0 items-center gap-1 rounded-md border bg-background hover:bg-accent"
        :class="[
          wide ? 'h-9 w-full justify-between px-3 text-sm' : 'h-8 px-2 text-xs',
          invalid ? 'border-destructive' : '',
        ]"
        :aria-label="`${name}: ${label}`"
        :aria-invalid="invalid || undefined"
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
