/**
 * VerbBadge - Small badge showing a single verb (get, list, create, etc.)
 */
<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{
  verb: string
}>()

const color = computed(() => {
  const colors: Record<string, string> = {
    '*': 'bg-green-500/20 text-green-500',
    'get': 'bg-blue-500/20 text-blue-400',
    'list': 'bg-blue-500/20 text-blue-400',
    'watch': 'bg-blue-500/20 text-blue-400',
    'create': 'bg-yellow-500/20 text-yellow-400',
    'update': 'bg-yellow-500/20 text-yellow-400',
    'patch': 'bg-yellow-500/20 text-yellow-400',
    'delete': 'bg-red-500/20 text-red-400',
  }
  return colors[props.verb] || 'bg-muted text-muted-foreground'
})
</script>

<template>
  <span
    class="inline-flex px-1.5 py-0.5 rounded text-[10px] font-mono"
    :class="color"
  >
    {{ verb }}
  </span>
</template>
