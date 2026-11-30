<template>
  <!--
    PriorityClassStatusSection — PriorityClass-specific status: value, globalDefault, preemption.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="Priority Class" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * PriorityClassStatusSection — thin wrapper for PriorityClass KPIs.
 * Logic in statusKpiUtils.computePriorityClassKpis(). Rendering in StatusKpiGrid.
 *
 * Note: PriorityClass has root-level fields (value, globalDefault, preemptionPolicy),
 * not under spec. The full resource is cast and passed as the argument.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computePriorityClassKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computePriorityClassKpis(
  props.resource as unknown as Record<string, unknown>,
))
</script>
