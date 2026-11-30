<script setup lang="ts">
/**
 * CommandInput - Search input for Command component with layout-agnostic typing.
 *
 * Uses getLatinChar to force Latin input regardless of keyboard layout.
 * This allows typing "pods" on a Russian layout (the physical keys p-o-d-s produce Cyrillic letters).
 */
import type { ListboxFilterProps } from "reka-ui"
import type { HTMLAttributes } from "vue"
import { reactiveOmit } from "@vueuse/core"
import { Search } from "lucide-vue-next"
import { ListboxFilter, useForwardProps } from "reka-ui"
import { cn } from "@/lib/utils"
import { getLatinChar, isPrintableKey } from "@/lib/layoutDetection"
import { useCommand } from "."

defineOptions({
  inheritAttrs: false,
})

const props = defineProps<ListboxFilterProps & {
  class?: HTMLAttributes["class"]
  /** Class to apply to the wrapper div */
  wrapperClass?: HTMLAttributes["class"]
  /** Whether to hide the search icon */
  hideIcon?: boolean
}>()

const delegatedProps = reactiveOmit(props, "class", "wrapperClass", "hideIcon")

const forwardedProps = useForwardProps(delegatedProps)

const { filterState } = useCommand()

/**
 * Handle keydown to force Latin input regardless of keyboard layout.
 * Same approach as CommandPaletteHeader.
 */
function handleKeyDown(event: KeyboardEvent) {
  // Let special keys through (Escape, Enter, Arrow keys, Backspace, etc.)
  if (event.code === 'Backspace' || event.code === 'Delete' ||
      event.code === 'Escape' || event.code === 'Enter' ||
      event.code === 'ArrowUp' || event.code === 'ArrowDown' ||
      event.code === 'ArrowLeft' || event.code === 'ArrowRight' ||
      event.code === 'Tab') {
    return
  }

  // Force Latin for printable characters
  if (isPrintableKey(event)) {
    const latinChar = getLatinChar(event)
    if (latinChar) {
      event.preventDefault()
      filterState.search += latinChar
    }
  }
}
</script>

<template>
  <div :class="cn('flex items-center border-b px-3', props.wrapperClass)" cmdk-input-wrapper>
    <Search v-if="!hideIcon" class="mr-2 h-4 w-4 shrink-0 opacity-50" />
    <ListboxFilter
      v-bind="{ ...forwardedProps, ...$attrs }"
      v-model="filterState.search"
      auto-focus
      :class="cn('flex h-10 w-full rounded-md bg-transparent py-3 text-sm outline-none placeholder:text-muted-foreground disabled:cursor-not-allowed disabled:opacity-50', props.class)"
      @keydown="handleKeyDown"
    />
  </div>
</template>
