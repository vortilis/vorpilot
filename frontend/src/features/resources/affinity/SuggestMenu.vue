<script setup lang="ts">
/**
 * SuggestMenu — "pick a suggestion" next to a field: a small button opening
 * the values the field may take — in the Affinity dialog what the cluster's
 * nodes have (label keys, values, taints, topology keys), each with how many
 * nodes have it; in a NetworkPolicy's namespace selector the namespaces'
 * names, with no count. Picking one emits it; typing in the field stays
 * possible. Hidden when there is nothing to suggest.
 */
import { Sparkles } from 'lucide-vue-next'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'

defineProps<{
  items: readonly { value: string; label: string; count?: number }[]
  title: string
}>()

const emit = defineEmits<{ pick: [value: string] }>()
</script>

<template>
  <DropdownMenu v-if="items.length">
    <DropdownMenuTrigger as-child>
      <button
        type="button"
        class="inline-flex size-8 shrink-0 items-center justify-center rounded-md border bg-background text-muted-foreground hover:bg-accent hover:text-foreground"
        :aria-label="title"
        :title="title"
      >
        <Sparkles class="size-3.5" />
      </button>
    </DropdownMenuTrigger>
    <DropdownMenuContent align="start" class="max-h-72 overflow-auto">
      <DropdownMenuItem v-for="item in items" :key="item.value" @select="emit('pick', item.value)">
        <span class="grow truncate font-mono text-xs">{{ item.label }}</span>
        <span v-if="item.count !== undefined" class="ml-4 text-xs text-muted-foreground">{{ item.count }} {{ item.count === 1 ? 'node' : 'nodes' }}</span>
      </DropdownMenuItem>
    </DropdownMenuContent>
  </DropdownMenu>
</template>
