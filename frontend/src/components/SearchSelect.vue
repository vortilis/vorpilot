<script setup lang="ts">
/**
 * SearchSelect — a select with search in the app's style (Popover + Command,
 * like the namespace selector): a button showing the value, a popover with a
 * filter and the options. With `allowTyped` the search text itself can be
 * taken as the value ("Use “…”"), for lists that may be incomplete or
 * unreadable. `open` is two-way so a dialog can tell its Enter from the
 * popover's.
 */
import { computed, ref } from 'vue'
import { Check, ChevronsUpDown, Loader2 } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import SearchSelectTyped, { typedOffered } from './SearchSelectTyped.vue'

// Attributes (data-testid, aria) belong on the button, not the popover root.
defineOptions({ inheritAttrs: false })

export interface SearchSelectOption {
  value: string
  /** Shown instead of the value (a cluster's display name). */
  label?: string
}

const props = withDefaults(defineProps<{
  options: SearchSelectOption[]
  placeholder?: string
  searchPlaceholder?: string
  emptyText?: string
  allowTyped?: boolean
  loading?: boolean
  disabled?: boolean
}>(), {
  placeholder: 'Select…',
  searchPlaceholder: 'Search…',
  emptyText: 'Nothing found.',
  allowTyped: false,
  loading: false,
  disabled: false,
})

const model = defineModel<string>({ required: true })
const open = defineModel<boolean>('open', { default: false })

const values = computed(() => props.options.map(o => o.value))
const command = ref<{ filterState: { search: string } } | null>(null)
/** The typed text is offered: "Nothing found" would sit under it. */
const typedShown = computed(() => props.allowTyped && typedOffered(command.value?.filterState.search ?? '', values.value))
const shownLabel = computed(() => {
  const option = props.options.find(o => o.value === model.value)
  return option?.label ?? model.value
})

function choose(value: string): void {
  model.value = value
  open.value = false
}
</script>

<template>
  <Popover v-model:open="open">
    <PopoverTrigger as-child>
      <Button
        variant="outline"
        role="combobox"
        :aria-expanded="open"
        :disabled="disabled"
        class="h-9 w-full justify-between px-3 font-normal"
        v-bind="$attrs"
      >
        <span class="truncate" :class="!model && 'text-muted-foreground'">{{ shownLabel || placeholder }}</span>
        <Loader2 v-if="loading" class="ml-2 size-4 shrink-0 animate-spin opacity-60" />
        <ChevronsUpDown v-else class="ml-2 size-4 shrink-0 opacity-60" />
      </Button>
    </PopoverTrigger>
    <PopoverContent class="w-[--reka-popover-trigger-width] min-w-56 p-0" align="start">
      <Command ref="command" :model-value="model">
        <CommandInput :placeholder="searchPlaceholder" />
        <CommandList>
          <CommandEmpty v-if="!typedShown">{{ loading ? 'Loading…' : emptyText }}</CommandEmpty>
          <!-- Outside the group: a group with no option left is hidden, and this item with it. -->
          <SearchSelectTyped v-if="allowTyped" :options="values" @select="choose" />
          <CommandGroup>
            <CommandItem
              v-for="option in options"
              :key="option.value"
              :value="option.value"
              class="gap-2"
              @select="choose(option.value)"
            >
              <Check class="size-4" :class="model === option.value ? 'opacity-100' : 'opacity-0'" />
              <span class="truncate">{{ option.label ?? option.value }}</span>
            </CommandItem>
          </CommandGroup>
        </CommandList>
      </Command>
    </PopoverContent>
  </Popover>
</template>
