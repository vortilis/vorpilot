<template>
  <!--
    DeploymentStatusSection — Deployment-specific status: replicas, strategy, selector.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="Deployment" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * DeploymentStatusSection — thin wrapper for Deployment KPIs.
 * Logic in statusKpiUtils.computeDeploymentKpis(). Rendering in StatusKpiGrid.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeDeploymentKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeDeploymentKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
