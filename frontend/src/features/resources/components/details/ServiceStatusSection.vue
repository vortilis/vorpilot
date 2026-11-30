<template>
  <!--
    ServiceStatusSection — Service KPI: type, clusterIP, ports, selector, external IPs.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="Service" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * ServiceStatusSection — thin wrapper for Service KPIs.
 * Logic in statusKpiUtils.computeServiceKpis(). Rendering in StatusKpiGrid.
 * Uses flat spec.selector (not matchLabels) — same as ReplicationController pattern.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeServiceKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeServiceKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
