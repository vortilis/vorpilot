<template>
  <!--
    PvcStatusSection — PersistentVolumeClaim status: phase, volume, capacity, access modes.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="PersistentVolumeClaim" :items="kpiItems" resource-type="persistentvolumeclaims" :namespace="props.resource.metadata.namespace" />
</template>

<script setup lang="ts">
/**
 * PvcStatusSection — thin wrapper for PersistentVolumeClaim KPIs.
 * Logic in statusKpiUtils.computePvcKpis(). Rendering in StatusKpiGrid.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computePvcKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computePvcKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
