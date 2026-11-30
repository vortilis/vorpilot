<template>
  <!--
    StorageClassStatusSection — StorageClass-specific status: provisioner, reclaim, binding, expansion.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="Storage Class" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * StorageClassStatusSection — thin wrapper for StorageClass KPIs.
 * Logic in statusKpiUtils.computeStorageClassKpis(). Rendering in StatusKpiGrid.
 *
 * Note: StorageClass has root-level fields (provisioner, reclaimPolicy, etc.),
 * not under spec. The full resource is cast and passed as the argument.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeStorageClassKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeStorageClassKpis(
  props.resource as unknown as Record<string, unknown>,
))
</script>
