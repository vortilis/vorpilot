<template>
  <!--
    StatefulSetStatusSection — StatefulSet-specific status: replicas, strategy, pod management, revision.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="StatefulSet" :items="kpiItems" resource-type="statefulsets" :namespace="props.resource.metadata.namespace" />
</template>

<script setup lang="ts">
/**
 * StatefulSetStatusSection — thin wrapper for StatefulSet KPIs.
 * Logic in statusKpiUtils.computeStatefulSetKpis(). Rendering in StatusKpiGrid.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeStatefulSetKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeStatefulSetKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
