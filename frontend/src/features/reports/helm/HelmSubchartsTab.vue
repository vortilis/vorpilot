<!--
  HelmSubchartsTab — the chart's first-level subcharts: name, alias, version,
  repository, condition, whether enabled, and their defaults and the user's
  values (under the subchart's key). Helm stores no subchart templates, so this
  is all the release knows of them.
-->
<script setup lang="ts">
import { ref } from 'vue'
import { ChevronRight } from 'lucide-vue-next'
import ReadOnlyCode from '@/components/ReadOnlyCode.vue'
import type { HelmSubchart } from '@/services/adapters/types-helm'

defineProps<{ subcharts: HelmSubchart[] }>()

const open = ref<string | null>(null)

function toggle(key: string) {
  open.value = open.value === key ? null : key
}
</script>

<template>
  <div class="p-4 overflow-auto h-full">
    <p v-if="subcharts.length === 0" class="text-sm text-muted-foreground">This chart has no subcharts.</p>
    <div v-else class="space-y-2">
      <div v-for="sub in subcharts" :key="sub.valuesKey" class="rounded-sm border border-border">
        <button class="w-full flex items-center gap-2 px-3 py-2 text-sm text-left hover:bg-muted/50" @click="toggle(sub.valuesKey)">
          <ChevronRight class="size-4 transition-transform" :class="{ 'rotate-90': open === sub.valuesKey }" />
          <span class="font-medium">{{ sub.name }}</span>
          <span v-if="sub.alias" class="text-muted-foreground">as {{ sub.alias }}</span>
          <span class="text-muted-foreground">{{ sub.version }}</span>
          <span
            class="ml-auto text-xs rounded-sm px-1.5 py-0.5"
            :class="sub.enabled ? 'text-status-success bg-status-success/20' : 'text-muted-foreground bg-muted'"
          >{{ sub.enabled ? 'enabled' : 'disabled' }}</span>
        </button>
        <div v-if="open === sub.valuesKey" class="border-t border-border px-3 py-2 space-y-2 text-sm">
          <dl class="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1">
            <dt class="text-muted-foreground">Repository</dt>
            <dd class="break-all">{{ sub.repository || '— (bundled with the chart)' }}</dd>
            <dt class="text-muted-foreground">Values key</dt>
            <dd><code class="text-xs">{{ sub.valuesKey }}</code></dd>
            <template v-if="sub.condition">
              <dt class="text-muted-foreground">Condition</dt>
              <dd><code class="text-xs">{{ sub.condition }}</code></dd>
            </template>
          </dl>
          <div>
            <h4 class="text-xs text-muted-foreground mb-1">User values</h4>
            <div v-if="sub.userValuesYaml" class="h-40 border border-border rounded-sm"><ReadOnlyCode :text="sub.userValuesYaml" /></div>
            <p v-else class="text-xs text-muted-foreground">None set.</p>
          </div>
          <div>
            <h4 class="text-xs text-muted-foreground mb-1">Defaults</h4>
            <div v-if="sub.defaultValuesYaml" class="h-56 border border-border rounded-sm"><ReadOnlyCode :text="sub.defaultValuesYaml" /></div>
            <p v-else class="text-xs text-muted-foreground">None stored.</p>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
