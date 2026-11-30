<!--
  HelmResourcesTab — the objects of the revision's manifest, grouped by the
  subchart their template belongs to (from "# Source"), each linking to its
  detail page.
-->
<script setup lang="ts">
import { computed } from 'vue'
import HelmResourceLink from './HelmResourceLink.vue'
import { groupBySubchart } from './helmView'
import type { HelmResource } from '@/services/adapters/types-helm'

const props = defineProps<{ resources: HelmResource[] }>()

const groups = computed(() => groupBySubchart(props.resources))
</script>

<template>
  <div class="p-4 overflow-auto h-full">
    <p v-if="resources.length === 0" class="text-sm text-muted-foreground">The manifest has no objects.</p>
    <div v-for="group in groups" :key="group.subchart" class="mb-4">
      <h3 class="text-xs font-medium text-muted-foreground uppercase tracking-wide border-b border-border pb-1 mb-1">
        {{ group.subchart ? `Subchart ${group.subchart}` : 'Chart' }} ({{ group.resources.length }})
      </h3>
      <table class="w-full text-sm">
        <tbody>
          <tr v-for="resource in group.resources" :key="`${resource.kind}/${resource.namespace}/${resource.name}`" class="border-b border-border/40">
            <td class="py-1 pr-3"><HelmResourceLink :resource="resource" /></td>
            <td class="py-1 pr-3 text-muted-foreground">{{ resource.namespace || 'cluster-wide' }}</td>
            <td class="py-1 text-xs text-muted-foreground font-mono truncate max-w-0 w-1/2" :title="resource.source">{{ resource.source }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>
