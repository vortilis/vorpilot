<template>
  <!--
    NodeStatusSection — Node system info KPI: addresses, OS, kernel, runtime, kubelet.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="Node Info" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * NodeStatusSection — thin wrapper for Node system info KPIs.
 * Logic in statusKpiUtils.computeNodeKpis(). Rendering in StatusKpiGrid.
 * All fields from status.nodeInfo and status.addresses — spec is unused.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeNodeKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeNodeKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
