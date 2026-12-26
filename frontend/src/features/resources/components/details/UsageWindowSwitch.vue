<template>
  <!-- UsageWindowSwitch — the span of a usage history: 1h, 6h, 24h, 7d. -->
  <Tabs :model-value="model" @update:model-value="select">
    <TabsList class="h-6">
      <TabsTrigger v-for="w in USAGE_WINDOWS" :key="w" :value="w" class="px-2 py-0 text-xs" :data-testid="`usage-window-${w}`">
        {{ w }}
      </TabsTrigger>
    </TabsList>
  </Tabs>
</template>

<script setup lang="ts">
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import type { UsageWindow } from '@/services/adapters/types-stats'
import { USAGE_WINDOWS } from '../../lib/usageHistory'

const model = defineModel<UsageWindow>({ required: true })

function select(value: string | number) {
  if (USAGE_WINDOWS.includes(value as UsageWindow)) model.value = value as UsageWindow
}
</script>
