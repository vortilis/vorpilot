<!--
  HelmValuesTab — the revision's values: what the user set (helm get values),
  the chart's defaults as stored, and both coalesced (helm get values --all),
  read-only.
-->
<script setup lang="ts">
import { computed, ref } from 'vue'
import ReadOnlyCode from '@/components/ReadOnlyCode.vue'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import type { HelmReleaseDetail } from '@/services/adapters/types-helm'

const props = defineProps<{ detail: HelmReleaseDetail }>()

type Which = 'user' | 'computed' | 'defaults'
const which = ref<Which>('user')

const text = computed(() => {
  switch (which.value) {
    case 'computed': return props.detail.computedValuesYaml
    case 'defaults': return props.detail.defaultValuesYaml
    default: return props.detail.userValuesYaml
  }
})

const empty = computed(() => text.value.trim() === '')
</script>

<template>
  <div class="flex flex-col h-full">
    <div class="px-4 py-2 border-b border-border">
      <Tabs :model-value="which" @update:model-value="(v) => (which = v as Which)">
        <TabsList class="h-7">
          <TabsTrigger value="user" class="text-xs">User values</TabsTrigger>
          <TabsTrigger value="computed" class="text-xs">Computed</TabsTrigger>
          <TabsTrigger value="defaults" class="text-xs">Chart defaults</TabsTrigger>
        </TabsList>
      </Tabs>
    </div>
    <div v-if="empty" class="p-4 text-sm text-muted-foreground">
      {{ which === 'user' ? 'No values were set: the chart runs on its defaults.' : 'No values.' }}
    </div>
    <div v-else class="flex-1 min-h-0">
      <ReadOnlyCode :text="text" />
    </div>
  </div>
</template>
