<template>
  <!--
    PvStatusSection — PersistentVolume status: capacity, access modes, reclaim policy, phase.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="PersistentVolume" :items="kpiItems" resource-type="persistentvolumes" :namespace="props.resource.metadata.namespace" />
</template>

<script setup lang="ts">
/**
 * PvStatusSection — thin wrapper for PersistentVolume KPIs.
 * Logic in statusKpiUtils.computePvKpis(). Rendering in StatusKpiGrid.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computePvKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computePvKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
