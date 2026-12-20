<!--
  HelmChangedDefaults — the chart defaults a new version changes for values
  the user does not set, which the upgrade applies as they are: switches first
  (crds.enabled: true → false takes what it installed with it), "not set" for
  a side that does not declare the path, the rest counted.
-->
<script setup lang="ts">
import type { HelmChangedDefault } from '@/services/adapters/types-helm'

defineProps<{ changes: HelmChangedDefault[]; more: number }>()
</script>

<template>
  <div v-if="changes.length" class="flex flex-col gap-1 text-sm" data-testid="helm-changed-defaults">
    <p>Defaults this version changes for values you do not set:</p>
    <ul class="ml-5 list-disc max-h-32 overflow-y-auto text-xs font-mono">
      <li v-for="c in changes" :key="c.path">
        {{ c.path }}: {{ c.from || 'not set' }} → {{ c.to || 'not set' }}
      </li>
    </ul>
    <p v-if="more > 0" class="text-xs text-muted-foreground">and {{ more }} more (Chart defaults)</p>
  </div>
</template>
