<template>
  <!--
    IngressClassStatusSection — IngressClass-specific status: controller, parameters.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="Ingress Class" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * IngressClassStatusSection — thin wrapper for IngressClass KPIs.
 * Logic in statusKpiUtils.computeIngressClassKpis(). Rendering in StatusKpiGrid.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeIngressClassKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeIngressClassKpis(
  props.resource.spec as Record<string, unknown> | undefined,
))
</script>
