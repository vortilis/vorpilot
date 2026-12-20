<script lang="ts">
/** Whether the typed text is offered: something typed that is not one of the options. */
export function typedOffered(search: string, options: readonly string[]): boolean {
  const typed = search.trim()
  return typed !== '' && !options.includes(typed)
}
</script>

<script setup lang="ts">
/**
 * SearchSelectTyped — the "Use “…”" item of SearchSelect (and ChipListField):
 * offers the text typed into the search as the value when it is not one of
 * the options (a namespace or name the suggestions lack, or none could be
 * read). It lives inside the Command to read its search text (useCommand).
 *
 * A plain ListboxItem, not a CommandItem, and placed outside the parent's
 * CommandGroup: it always matches what is typed, and the Command's filter
 * would hide it — a CommandItem filters by the text it had when it mounted
 * ("Use “v”" fails the search "vi"), and a group with no option left is
 * hidden with everything in it. The Command counts no item found, so the
 * parent hides its empty note while typedOffered holds.
 */
import { computed } from 'vue'
import { ListboxItem } from 'reka-ui'
import { CornerDownLeft } from 'lucide-vue-next'
import { useCommand } from '@/components/ui/command'

const props = defineProps<{ options: string[] }>()
const emit = defineEmits<{ select: [value: string] }>()

const { filterState } = useCommand()
const typed = computed(() => filterState.search.trim())
const shown = computed(() => typedOffered(filterState.search, props.options))
</script>

<template>
  <div v-if="shown" class="p-1">
    <ListboxItem
      :value="`__typed__:${typed}`"
      class="relative flex cursor-default select-none items-center gap-2 rounded-sm px-2 py-1.5 text-sm outline-none data-highlighted:bg-accent/70 data-highlighted:text-accent-foreground [&_svg]:size-4 [&_svg]:shrink-0"
      data-testid="search-select-typed"
      @select="emit('select', typed)"
    >
      <CornerDownLeft class="size-4 opacity-60" />
      <span class="truncate">Use “{{ typed }}”</span>
    </ListboxItem>
  </div>
</template>
