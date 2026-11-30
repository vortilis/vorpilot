<template>
  <!--
    NamespaceStatusSection — Namespace phase KPI (Active/Terminating).
    Single item — auto-compact mode in StatusKpiGrid (items.length <= 2).
  -->
  <StatusKpiGrid title="Namespace Status" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * NamespaceStatusSection — thin wrapper for Namespace phase KPI.
 * Logic in statusKpiUtils.computeNamespaceKpis(). Rendering in StatusKpiGrid.
 * Single item triggers auto-compact inline display.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeNamespaceKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeNamespaceKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
