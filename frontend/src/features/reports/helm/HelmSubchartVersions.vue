<!--
  HelmSubchartVersions — the subcharts a full render fetched: the version, the
  one the cluster runs now when it differs, where it came from. A version
  neither the lock nor the running version pins was picked as the newest
  within the dependency's range: the user confirms those before the apply
  (v-model). Disabled subcharts the full render cannot turn on are listed
  apart.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { Layers } from 'lucide-vue-next'
import { Checkbox } from '@/components/ui/checkbox'
import type { HelmSubchartVersion } from '@/services/adapters/types-helm'

const props = defineProps<{ versions: HelmSubchartVersion[]; disabled: string[] }>()
const confirmed = defineModel<boolean>('confirmed', { default: false })

const fromRange = computed(() => props.versions.filter(v => v.fromRange))

function name(v: HelmSubchartVersion): string {
  return v.chart && v.chart !== v.valuesKey ? `${v.valuesKey} (${v.chart})` : v.valuesKey
}
</script>

<template>
  <div class="flex items-start gap-2 rounded-sm border border-border bg-muted/40 p-2 text-sm" data-testid="helm-subchart-versions">
    <Layers class="size-4 mt-0.5 shrink-0 text-muted-foreground" />
    <div class="min-w-0 flex-1">
      <p class="font-medium">The whole chart is rendered, with its subcharts fetched from their repositories</p>
      <ul v-if="versions.length" class="mt-1.5 space-y-1 max-h-32 overflow-y-auto">
        <li v-for="v in versions" :key="v.valuesKey" class="flex flex-wrap items-center gap-1.5 text-xs">
          <span class="font-medium">{{ name(v) }}</span>
          <span class="font-mono">{{ v.version }}</span>
          <span v-if="v.installedVersion && v.installedVersion !== v.version" class="text-status-warning">
            · the cluster runs {{ v.installedVersion }}
          </span>
          <span v-if="v.fromRange" class="text-status-warning">· newest within {{ v.range }}</span>
          <span class="text-muted-foreground">· from {{ v.source }}</span>
        </li>
      </ul>
      <p v-if="disabled.length" class="mt-1.5 text-xs text-muted-foreground">
        Disabled subcharts stay off: the release keeps no condition for them ({{ disabled.join(', ') }}).
      </p>
      <label v-if="fromRange.length" class="mt-2 flex items-center gap-2 text-xs" data-testid="helm-subchart-confirm">
        <Checkbox v-model="confirmed" />
        Use {{ fromRange.map(v => `${v.valuesKey} ${v.version}`).join(', ') }}
      </label>
    </div>
  </div>
</template>
