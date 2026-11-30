<template>
  <!--
    PodStatusSection — Pod status KPI: phase, QoS class, node, IPs, start time.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="Pod Status" :items="kpiItems" resource-type="pods" :namespace="props.resource.metadata.namespace" />
</template>

<script setup lang="ts">
/**
 * PodStatusSection — thin wrapper for Pod status KPIs.
 * Logic in statusKpiUtils.computePodStatusKpis(). Rendering in StatusKpiGrid.
 * Reads status.* fields (except spec.nodeName) — Pod status lives in status subtree.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computePodStatusKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computePodStatusKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
