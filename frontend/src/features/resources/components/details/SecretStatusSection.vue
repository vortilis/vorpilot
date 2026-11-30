<template>
  <!--
    SecretStatusSection — Secret type KPI (Opaque, tls, dockerconfigjson, etc.).
    Single item — auto-compact mode in StatusKpiGrid (items.length <= 2).
  -->
  <StatusKpiGrid title="Secret" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * SecretStatusSection — thin wrapper for Secret type KPI.
 * Secret.type is a root-level field — pass resource directly (not resource.spec).
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeSecretKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() =>
  computeSecretKpis(props.resource as unknown as Record<string, unknown>)
)
</script>
