<script setup lang="ts">
/**
 * SidebarRail - Sidebar resize handle and toggle
 *
 * - Click: toggle sidebar open/collapsed
 * - Drag: resize sidebar width
 * - Double-click: reset to default width
 */
import type { HTMLAttributes } from "vue"
import { cn } from "@/lib/utils"
import { useSidebar } from "./utils"

const props = defineProps<{
  class?: HTMLAttributes["class"]
}>()

const { toggleSidebar, setWidth, isResizing, width } = useSidebar()

let startX = 0
let startWidth = 0
let hasDragged = false

function onMouseDown(event: MouseEvent) {
  // Only left mouse button
  if (event.button !== 0) return

  event.preventDefault()
  startX = event.clientX
  startWidth = width.value
  hasDragged = false
  isResizing.value = true

  document.addEventListener("mousemove", onMouseMove)
  document.addEventListener("mouseup", onMouseUp)
  document.body.style.cursor = "ew-resize"
  document.body.style.userSelect = "none"
}

function onMouseMove(event: MouseEvent) {
  if (!isResizing.value) return

  const delta = event.clientX - startX
  if (Math.abs(delta) > 3) {
    hasDragged = true
  }
  setWidth(startWidth + delta)
}

function onMouseUp() {
  isResizing.value = false
  document.removeEventListener("mousemove", onMouseMove)
  document.removeEventListener("mouseup", onMouseUp)
  document.body.style.cursor = ""
  document.body.style.userSelect = ""

  // If it was a click (not a drag), toggle sidebar
  if (!hasDragged) {
    toggleSidebar()
  }
}

function onDoubleClick() {
  // Reset to default width (256px = 16rem)
  setWidth(256)
}
</script>

<template>
  <button
    data-sidebar="rail"
    aria-label="Toggle Sidebar"
    :tabindex="-1"
    title="Drag to resize, click to toggle"
    :class="cn(
      'absolute inset-y-0 z-20 hidden w-4 -translate-x-1/2 transition-all ease-linear after:absolute after:inset-y-0 after:left-1/2 after:w-[2px] hover:after:bg-sidebar-border group-data-[side=left]:-right-4 group-data-[side=right]:left-0 sm:flex',
      'cursor-ew-resize',
      'group-data-[collapsible=offcanvas]:translate-x-0 group-data-[collapsible=offcanvas]:after:left-full group-data-[collapsible=offcanvas]:hover:bg-sidebar',
      '[[data-side=left][data-collapsible=offcanvas]_&]:-right-2',
      '[[data-side=right][data-collapsible=offcanvas]_&]:-left-2',
      props.class,
    )"
    @mousedown="onMouseDown"
    @dblclick="onDoubleClick"
  >
    <slot />
  </button>
</template>
