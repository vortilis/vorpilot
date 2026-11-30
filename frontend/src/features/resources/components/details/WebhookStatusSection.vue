<template>
  <!--
    WebhookStatusSection — KPI summary for webhook configurations.
    Shows webhook count, failure policy, and sideEffects summary.
    Self-hides via StatusKpiGrid when items[] is empty.
  -->
  <StatusKpiGrid v-if="kpiItems.length > 0" title="Webhooks" :items="kpiItems" />
</template>

<script setup lang="ts">
/**
 * WebhookStatusSection — thin wrapper for webhook configuration KPIs.
 * Logic in statusKpiUtils.computeWebhookKpis(). Rendering in StatusKpiGrid.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import StatusKpiGrid from './StatusKpiGrid.vue'
import { computeWebhookKpis } from './statusKpiUtils'

const props = defineProps<{ resource: ParsedResource }>()

const kpiItems = computed(() =>
  computeWebhookKpis(props.resource as unknown as Record<string, unknown>)
)
</script>
