<template>
  <!--
    JobStatusSection — Job-specific status: active/succeeded/failed, duration, completions.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="Job" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * JobStatusSection — thin wrapper for Job KPIs.
 * Logic in statusKpiUtils.computeJobKpis(). Rendering in StatusKpiGrid.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeJobKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeJobKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
