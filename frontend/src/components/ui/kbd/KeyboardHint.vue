<script setup lang="ts">
/**
 * KeyboardHint - Inline keyboard shortcut badge for dialog buttons
 *
 * Renders a styled <kbd> element intended for use inside Button components.
 * Provides visual discoverability of Esc / Enter keyboard shortcuts.
 *
 * Usage:
 *   <Button variant="outline" @click="handleCancel">
 *     Cancel
 *     <KeyboardHint>Esc</KeyboardHint>
 *   </Button>
 */
import type { HTMLAttributes } from 'vue'
import { cn } from '@/lib/utils'

const props = defineProps<{
  class?: HTMLAttributes['class']
}>()
</script>

<template>
  <kbd
    :class="cn(
      'ml-1.5 px-1.5 py-0.5 text-[10px] font-mono rounded-xs bg-current/15 text-inherit',
      props.class
    )"
  >
    <slot />
  </kbd>
</template>
