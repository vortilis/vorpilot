<template>
  <!--
    PdbStatusSection — PodDisruptionBudget status: min/max available, healthy counts, selector.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="PodDisruptionBudget" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * PdbStatusSection — thin wrapper for PodDisruptionBudget KPIs.
 * Logic in statusKpiUtils.computePdbKpis(). Rendering in StatusKpiGrid.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computePdbKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computePdbKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
