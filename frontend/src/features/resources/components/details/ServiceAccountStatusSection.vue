<template>
  <!--
    ServiceAccountStatusSection — ServiceAccount-specific status: pull secrets, mountable secrets.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="Service Account" :items="kpiItems" resource-type="serviceaccounts" :namespace="props.resource.metadata.namespace" />
</template>

<script setup lang="ts">
/**
 * ServiceAccountStatusSection — thin wrapper for ServiceAccount KPIs.
 * Logic in statusKpiUtils.computeServiceAccountKpis(). Rendering in StatusKpiGrid.
 *
 * Note: ServiceAccount root fields (imagePullSecrets, secrets) are passed via
 * the full resource object cast — spec is unused for this resource type.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeServiceAccountKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeServiceAccountKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource as unknown as Record<string, unknown>,
))
</script>
