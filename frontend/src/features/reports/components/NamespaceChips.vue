/**
 * NamespaceChips - Namespace names in the Permissions report: a wrapping row, or
 * one line that says how many there are and opens to them (the default slot is
 * that line; without it the names always show).
 */
<script setup lang="ts">
import { ref } from 'vue'
import { ChevronDown, ChevronRight } from 'lucide-vue-next'

defineProps<{ namespaces: string[] }>()
defineSlots<{ default?: () => unknown }>()

const open = ref(false)
</script>

<template>
  <div>
    <button
      v-if="$slots.default"
      class="flex items-center gap-1 text-left text-sm"
      :aria-expanded="open"
      @click="open = !open"
    >
      <component :is="open ? ChevronDown : ChevronRight" class="size-4 shrink-0" />
      <span><slot /></span>
    </button>
    <div v-if="open || !$slots.default" class="flex flex-wrap gap-1.5" :class="$slots.default && 'mt-2 ml-5'">
      <span
        v-for="ns in namespaces"
        :key="ns"
        class="inline-flex items-center rounded-xs border border-border bg-muted/50 px-2 py-0.5 text-xs font-mono"
      >
        {{ ns }}
      </span>
    </div>
  </div>
</template>
