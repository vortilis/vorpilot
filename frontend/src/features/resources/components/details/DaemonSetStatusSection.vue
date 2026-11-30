<template>
  <!--
    DaemonSetStatusSection — DaemonSet-specific status: node counts, misscheduled, strategy.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="DaemonSet" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * DaemonSetStatusSection — thin wrapper for DaemonSet KPIs.
 * Logic in statusKpiUtils.computeDaemonSetKpis(). Rendering in StatusKpiGrid.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeDaemonSetKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeDaemonSetKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
