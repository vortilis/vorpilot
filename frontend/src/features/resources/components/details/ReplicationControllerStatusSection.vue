<template>
  <!--
    ReplicationControllerStatusSection — RC-specific status: replicas, flat selector chips.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="Replication Controller" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * ReplicationControllerStatusSection — thin wrapper for ReplicationController KPIs.
 * Logic in statusKpiUtils.computeReplicationControllerKpis(). Rendering in StatusKpiGrid.
 *
 * Unlike ReplicaSet, RC uses a flat spec.selector map (not matchLabels).
 * Dedicated compute function reads spec.selector directly for selector chips.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeReplicationControllerKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeReplicationControllerKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
