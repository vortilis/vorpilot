<template>
  <!--
    CsrStatusSection — CertificateSigningRequest-specific status: signer, requestor, approval.
    Thin wrapper: delegates all KPI computation and rendering to shared modules.
  -->
  <StatusKpiGrid title="Certificate Signing Request" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * CsrStatusSection — thin wrapper for CertificateSigningRequest KPIs.
 * Logic in statusKpiUtils.computeCsrKpis(). Rendering in StatusKpiGrid.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeCsrKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() => computeCsrKpis(
  props.resource.spec as Record<string, unknown> | undefined,
  props.resource.status as Record<string, unknown> | undefined,
))
</script>
