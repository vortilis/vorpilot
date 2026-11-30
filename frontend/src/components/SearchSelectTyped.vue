<script setup lang="ts">
/**
 * SearchSelectTyped — the "Use “…”" item of SearchSelect: offers the text
 * typed into the search as the value when it is not one of the options (a
 * namespace or name the suggestions lack, or none could be read). It lives
 * inside the Command to read its search text (useCommand).
 */
import { computed } from 'vue'
import { CornerDownLeft } from 'lucide-vue-next'
import { CommandItem, useCommand } from '@/components/ui/command'

const props = defineProps<{ options: string[] }>()
const emit = defineEmits<{ select: [value: string] }>()

const { filterState } = useCommand()
const typed = computed(() => filterState.search.trim())
const shown = computed(() => typed.value !== '' && !props.options.includes(typed.value))
</script>

<template>
  <CommandItem
    v-if="shown"
    :value="`__typed__:${typed}`"
    class="gap-2"
    data-testid="search-select-typed"
    @select="emit('select', typed)"
  >
    <CornerDownLeft class="size-4 opacity-60" />
    <span class="truncate">Use “{{ typed }}”</span>
  </CommandItem>
</template>
