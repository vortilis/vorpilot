<script setup lang="ts">
import type { DialogContentEmits, DialogContentProps } from "reka-ui"
import type { HTMLAttributes } from "vue"
import { reactiveOmit } from "@vueuse/core"
import { X } from "lucide-vue-next"
import {
  DialogClose,
  DialogContent,
  DialogOverlay,
  DialogPortal,
  useForwardPropsEmits,
} from "reka-ui"
import { cn } from "@/lib/utils"

const props = defineProps<DialogContentProps & { class?: HTMLAttributes["class"] }>()
const emits = defineEmits<DialogContentEmits>()

const delegatedProps = reactiveOmit(props, "class")

const forwarded = useForwardPropsEmits(delegatedProps, emits)
</script>

<template>
  <DialogPortal>
    <DialogOverlay
      class="fixed inset-0 z-50 bg-black/80"
    />
    <!--
      Two classes keep an unbreakable resource name inside the box:

      `grid-cols-[minmax(0,1fr)]` pins the single column to the container. The
      implicit track is `auto` (i.e. `minmax(min-content, auto)`), so an FQDN-style
      name with no break opportunity stretches the track past `max-w-lg`; the box
      still paints at 512px while children spill out, and the right-aligned
      DialogFooter follows the stretched track outside the dialog.

      `wrap-anywhere` is inherited, so every descendant gains break opportunities
      inside such tokens without each dialog repeating the rule. Buttons are safe:
      their CVA sets `whitespace-nowrap`, and overflow-wrap only acts where
      wrapping is allowed.

      Keep both when syncing this primitive from shadcn-vue.
    -->
    <DialogContent
      v-bind="forwarded"
      :class="
        cn(
          'fixed left-1/2 top-1/2 z-50 grid grid-cols-[minmax(0,1fr)] wrap-anywhere w-full max-w-lg -translate-x-1/2 -translate-y-1/2 gap-4 border bg-background p-6 shadow-lg sm:rounded-lg',
          props.class,
        )"
    >
      <slot />

      <!-- tabindex="-1" removes X button from Tab cycle. Use Escape key instead. -->
      <DialogClose
        tabindex="-1"
        class="absolute right-4 top-4 rounded-sm opacity-70 ring-offset-background transition-opacity hover:opacity-100 focus:outline-hidden disabled:pointer-events-none data-[state=open]:bg-accent data-[state=open]:text-muted-foreground"
      >
        <X class="w-4 h-4" />
        <span class="sr-only">Close</span>
      </DialogClose>
    </DialogContent>
  </DialogPortal>
</template>
