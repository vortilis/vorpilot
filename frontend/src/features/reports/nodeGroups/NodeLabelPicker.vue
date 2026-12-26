<!--
  NodeLabelPicker — the labels of the cluster's nodes to group by: up to three,
  each with the number of groups it makes and whether the metrics have it. None
  is suggested: which one names the node pools here only the user knows. A label
  the metrics lack is dimmed but can be chosen: the tab then says how to get it
  there.

  The choice is applied by the button, not on every tick: each choice is a
  query over the whole cluster.
-->
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import type { NodeGroupLabel } from '@/services/adapters/types-stats'
import { MAX_GROUP_LABELS, sortLabels } from './nodeGroups'

const props = defineProps<{
  labels: NodeGroupLabel[]
  /** What is ticked at first: the current choice. */
  initial: string[]
}>()
const emit = defineEmits<{ apply: [keys: string[]] }>()

/** Ticked keys, in the order they were ticked: the order of a group's name. */
const ticked = ref<string[]>([])
watch(() => props.initial, (keys) => { ticked.value = [...keys] }, { immediate: true })

const search = ref('')
/** A filter is worth its line only over a long list. */
const searchable = computed(() => props.labels.length > 8)
const shown = computed(() => {
  const text = search.value.trim().toLowerCase()
  return sortLabels(props.labels).filter(label => !text || label.key.toLowerCase().includes(text))
})
const full = computed(() => ticked.value.length >= MAX_GROUP_LABELS)

function toggle(key: string, on: boolean) {
  if (!on) ticked.value = ticked.value.filter(k => k !== key)
  else if (!full.value && !ticked.value.includes(key)) ticked.value = [...ticked.value, key]
}

function groupsText(label: NodeGroupLabel): string {
  return `${label.groups} ${label.groups === 1 ? 'group' : 'groups'}`
}
</script>

<template>
  <div class="flex flex-col gap-2" data-testid="node-label-picker">
    <Input v-if="searchable" v-model="search" class="h-8 text-sm" placeholder="Filter labels…" aria-label="Filter labels" />
    <ul class="flex max-h-80 flex-col overflow-y-auto">
      <li v-for="label in shown" :key="label.key">
        <label
          class="flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-sm hover:bg-accent"
          :data-testid="`node-label-${label.key}`"
        >
          <Checkbox
            :model-value="ticked.includes(label.key)"
            :disabled="full && !ticked.includes(label.key)"
            @update:model-value="toggle(label.key, $event === true)"
          />
          <span class="min-w-0 flex-1 break-all" :class="!label.inMetrics && 'opacity-50'">{{ label.key }}</span>
          <span v-if="!label.inMetrics" class="shrink-0 text-xs text-status-warning">not in metrics</span>
          <span class="w-16 shrink-0 text-right text-xs text-muted-foreground" :class="!label.inMetrics && 'opacity-50'">{{ groupsText(label) }}</span>
        </label>
      </li>
      <li v-if="shown.length === 0" class="px-2 py-1.5 text-sm text-muted-foreground">Nothing found.</li>
    </ul>
    <div class="flex items-center gap-3">
      <Button size="sm" :disabled="ticked.length === 0" data-testid="node-label-apply" @click="emit('apply', [...ticked])">Show</Button>
      <span class="text-xs text-muted-foreground">Up to {{ MAX_GROUP_LABELS }} labels: several make a group per combination.</span>
    </div>
  </div>
</template>
