<script setup lang="ts">
/**
 * ChipListField — a list of strings at a path of the form's object, shown as
 * chips: an RBAC rule's API groups, resources, resource names, verbs or
 * paths. "Add" opens a search over the options that stays open, so several
 * can be added in a row; picking a chosen one takes it out; the typed text
 * can be taken as is ("Use “…”"), since discovery never lists everything.
 *
 * It writes the list itself (writeValue), not through writeItems: that drops
 * empty strings, and the core API group is "". With `core`, that group shows
 * as "core" and typing "core" means it. An emptied list is removed.
 */
import { computed, inject, nextTick, ref } from 'vue'
import { Check, Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import SearchSelectTyped, { typedOffered } from '@/components/SearchSelectTyped.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { fieldError, writeValue } from '../../createForm/formDoc'
import { getAt, type Path } from '../../createForm/objectPath'
import type { ChipOption } from '../../createForm/chipOption'

const props = defineProps<{
  path: Path
  label: string
  options: readonly ChipOption[]
  required?: boolean
  /** The core API group: "" shows as "core", typing "core" adds "". */
  core?: boolean
  hint?: string
  emptyText?: string
  testId?: string
  /** Shows only these values; the others in the list are another field's (the verbs' checkboxes) and stay. */
  only?: (value: string) => boolean
  /** The list's error is shown by the field that owns the list with it (the verbs' checkboxes). */
  hideError?: boolean
}>()

const { doc } = inject(FORM_DOC)!
const open = ref(false)
const command = ref<{ filterState: { search: string }; $el?: HTMLElement } | null>(null)

const all = computed(() => {
  const list = getAt(doc.object, props.path)
  return Array.isArray(list) ? list.filter((item): item is string => typeof item === 'string') : []
})
const values = computed(() => (props.only ? all.value.filter(props.only) : all.value))
const shown = (value: string) => (props.core && value === '' ? 'core' : value)
/** The options' texts as the search knows them, for "Use “…”". */
const optionTexts = computed(() => props.options.map(option => shown(option.value)))
const error = computed(() => fieldError(doc, props.path))
/** The typed text is offered: the empty note would sit under it. */
const typedShown = computed(() => typedOffered(command.value?.filterState.search ?? '', optionTexts.value))

function write(next: string[]): void {
  writeValue(doc, props.path, next.length > 0 ? next : undefined)
}

/** Clears the search and gives it the focus back: a click on an item takes it, and the next value is typed there. */
function clearSearch(): void {
  if (!command.value) return
  command.value.filterState.search = ''
  void nextTick(() => command.value?.$el?.querySelector?.('input')?.focus())
}

function toggle(value: string): void {
  write(all.value.includes(value) ? all.value.filter(v => v !== value) : [...all.value, value])
  clearSearch()
}

function addTyped(text: string): void {
  const value = props.core && text.toLowerCase() === 'core' ? '' : text
  if (!all.value.includes(value)) toggle(value)
  else clearSearch()
}

function remove(value: string): void {
  write(all.value.filter(v => v !== value))
}
</script>

<template>
  <div class="flex flex-col gap-1.5" :data-testid="testId">
    <span class="text-sm font-medium">{{ label }}<span v-if="required" class="text-destructive"> *</span></span>
    <div class="flex flex-wrap items-center gap-1.5">
      <span
        v-for="value in values"
        :key="value"
        class="inline-flex h-7 items-center gap-1 rounded-md border bg-muted px-2 font-mono text-xs"
        data-testid="chip"
      >
        {{ shown(value) }}
        <button type="button" class="text-muted-foreground hover:text-foreground" :aria-label="`Remove ${shown(value)}`" @click="remove(value)">
          <X class="size-3" />
        </button>
      </span>
      <span v-if="values.length === 0 && emptyText" class="text-xs text-muted-foreground">{{ emptyText }}</span>
      <Popover v-model:open="open">
        <PopoverTrigger as-child>
          <Button variant="outline" size="sm" class="h-7" :aria-label="`Add to ${label}`" data-testid="chip-add">
            <Plus class="size-3.5" />
            Add
          </Button>
        </PopoverTrigger>
        <PopoverContent class="w-72 p-0" align="start">
          <Command ref="command">
            <CommandInput placeholder="Search or type…" />
            <CommandList>
              <CommandEmpty v-if="!typedShown">{{ options.length > 0 ? 'Nothing found.' : 'Type a value to add it.' }}</CommandEmpty>
              <!-- Outside the group: a group with no option left is hidden, and this item with it. -->
              <SearchSelectTyped :options="optionTexts" @select="addTyped" />
              <CommandGroup>
                <CommandItem
                  v-for="option in options"
                  :key="option.value"
                  :value="shown(option.value)"
                  class="gap-2"
                  @select.prevent="toggle(option.value)"
                >
                  <Check class="size-4" :class="values.includes(option.value) ? 'opacity-100' : 'opacity-0'" />
                  <span class="truncate font-mono text-xs">{{ shown(option.value) }}</span>
                  <span v-if="option.note" class="ml-auto text-xs text-muted-foreground">{{ option.note }}</span>
                </CommandItem>
              </CommandGroup>
            </CommandList>
          </Command>
        </PopoverContent>
      </Popover>
    </div>
    <p v-if="hint" class="text-xs text-muted-foreground">{{ hint }}</p>
    <p v-if="error && !hideError" class="text-xs text-destructive">{{ error }}</p>
  </div>
</template>
