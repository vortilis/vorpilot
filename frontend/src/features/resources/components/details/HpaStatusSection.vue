<template>
  <!--
    HpaStatusSection — HPA-specific status: target reference, replica counts, behavior.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="HorizontalPodAutoscaler" :items="kpiItems" resource-type="horizontalpodautoscalers" :namespace="props.resource.metadata.namespace" />
</template>

<script setup lang="ts">
/**
 * HpaStatusSection — thin wrapper for HPA KPIs.
 * Logic in statusKpiUtils.computeHpaKpis(). Rendering in StatusKpiGrid.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeHpaKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeHpaKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
