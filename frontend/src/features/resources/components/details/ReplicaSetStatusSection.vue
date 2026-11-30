<template>
  <!--
    ReplicaSetStatusSection — ReplicaSet-specific status: replicas, available, fully labeled.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="ReplicaSet" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * ReplicaSetStatusSection — thin wrapper for ReplicaSet KPIs.
 * Logic in statusKpiUtils.computeReplicaSetKpis(). Rendering in StatusKpiGrid.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeReplicaSetKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeReplicaSetKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
