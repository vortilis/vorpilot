<template>
  <!--
    CronJobStatusSection — CronJob-specific status: schedule, suspend, active jobs, history.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="CronJob" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * CronJobStatusSection — thin wrapper for CronJob KPIs.
 * Logic in statusKpiUtils.computeCronJobKpis(). Rendering in StatusKpiGrid.
 * Note: formatRelativeTime is called internally by computeCronJobKpis — not imported here.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeCronJobKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeCronJobKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
