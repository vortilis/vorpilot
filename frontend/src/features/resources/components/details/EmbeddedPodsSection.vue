<template>
  <!--
    EmbeddedPodsSection — Embeds a live ResourceTable on detail pages.
    Shows pods (Deployment/STS/DS/RS/Job/Node/Namespace) or jobs (CronJob).
    Fixed height container with scroll. @open-detail navigates to pod/job detail page.
  -->
  <fieldset v-if="shouldShowSection" class="section-card">
    <legend class="section-title">
      {{ sectionTitle }}
    </legend>
    <div class="pods-table-container">
      <ResourceTable
        :items="rows"
        :columns="columns"
        :cluster-id="clusterId"
        :resource-type="resourceType"
        :keyboard-shortcuts="false"
        :show-footer="false"
        :compact="true"
        :embedded="true"
        :enable-filtering="false"
        :drilldown-available="false"
        :hide-columns="hideColumns"
        :allowed-actions="allowedActions as string[]"
        :status="tableStatus"
        :connection-health="connectionHealthForTable"
        :last-update="lastUpdate"
        :connection-error="connectionErrorForTable"
        @open-detail="handleOpenDetail"
      />
    </div>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * EmbeddedPodsSection — Section wrapper for embedded pods/jobs ResourceTable.
 * Delegates data pipeline to useEmbeddedPods composable.
 * Section title updates live with row count.
 * Supports workload, node, and namespace modes via optional mode prop.
 * @open-detail navigates to pod/job detail page via buildDetailUrl.
 */
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import type { ParsedResource } from '@/composables/useResourceDetail'
import ResourceTable from '@/features/resources/ResourceTable.vue'
import { buildDetailUrl } from '@/utils/buildDetailUrl'
import { useEmbeddedPods } from '@/composables/useEmbeddedPods'
import type { EmbeddedMode } from '@/composables/useEmbeddedPods'

const props = defineProps<{
  resource: ParsedResource
  clusterId: string
  /** When true, show the Namespace column (Node detail — pods from multiple namespaces) */
  showNamespace?: boolean
  /** Mode for the embedded subscription. Defaults to workload mode using resource. */
  mode?: EmbeddedMode
  /**
   * Active ReplicaSet names owned by the Deployment (Deployment-only).
   * Supplied by <EmbeddedDeploymentRsTracker> slot scope. Forwarded to
   * useEmbeddedPods via getter form so the composable reads the live value
   * on each watch tick. Non-Deployment callers leave this undefined.
   */
  activeRsNames?: Set<string>
  /**
   * Warmup gate for Deployment tracker. True once BULK_SYNC_END
   * processed in useOwnedByDeployment. See activeRsNames prop above.
   */
  sawFirstEvent?: boolean
}>()

/** Stable computed for mode default — avoids creating new object on each getter call,
 * which would cause unnecessary watch triggers in the composable. */
const effectiveMode = computed<EmbeddedMode>(() =>
  props.mode ?? { kind: 'workload', resource: props.resource }
)

const {
  rows,
  columns,
  subscriptionStatus,
  connectionHealth,
  lastUpdate,
  resourceType,
  allowedActions,
  isReady,
  error,
  shouldShowSection,
} = useEmbeddedPods({
  clusterId: () => props.clusterId,
  resource: () => props.resource,
  mode: effectiveMode,
  // Getter form keeps prop reactivity intact through toValue inside the
  // composable. Non-Deployment callers omit the props; `undefined` flows
  // through and the composable falls back to legacy behaviour.
  activeRsNames: () => props.activeRsNames,
  sawFirstEvent: () => props.sawFirstEvent,
})

/** Dynamic container height: fits toolbar + header + rows + padding, caps at 800px */
const containerHeight = computed(() => {
  const chromePx = 110  // toolbar + header + borders + padding
  const rowPx = 33   // 32px row height + 1px border-bottom
  const total = chromePx + rows.value.length * rowPx
  return `${Math.min(total, 800)}px`
})

/** Computed for hide-columns: show _namespace when showNamespace is true */
const hideColumns = computed<string[]>(() =>
  props.showNamespace ? [] : ['_namespace']
)

const sectionTitle = computed(() => {
  const label = resourceType.value === 'jobs' ? 'Jobs' : 'Pods'
  return `${label} (${rows.value.length})`
})

/** Map subscriptionStatus + isReady to ResourceTable status prop.
 * 'streaming' only after TABLE_DEFINITION received — avoids showing
 * "streaming" indicator with empty column headers. */
const tableStatus = computed(() => {
  if (subscriptionStatus.value !== 'active') return 'loading' as const
  if (!isReady.value) return 'loading' as const  // wait for TABLE_DEFINITION
  return 'streaming' as const
})

/**
 * Map ConnectionHealth (null|'live'|'reconnecting'|'error') to ResourceTable connectionHealth prop.
 * null means "no connectionHealth set yet" — map to 'live' because Scout never sends
 * RECONNECTED for healthy new subscriptions (connectionHealth stays null for the entire
 * lifecycle of a healthy stream). Mapping to 'reconnecting' would cause a permanent
 * false "reconnecting" indicator. Brief false 'live' before first data arrives is
 * acceptable — the 'loading' tableStatus already indicates data is pending.
 */
const connectionHealthForTable = computed(() => {
  return connectionHealth.value ?? 'live'
})

/** Map error string to ResourceTable connectionError prop format */
const connectionErrorForTable = computed(() => {
  if (!error.value) return null
  return {
    code: 'STREAM_END',
    message: error.value,
    isRetryable: false,  // no auto-reconnect for embedded
  }
})

const router = useRouter()

/** Navigate to pod or job detail page on double-click */
function handleOpenDetail(id: string): void {
  const row = rows.value.find(r => r.uid === id)
  if (!row) return

  router.push(buildDetailUrl({
    clusterId: props.clusterId,
    resourceType: resourceType.value,
    name: row.name,
    namespace: row.namespace,
  }))
}
</script>

<style scoped>
.pods-table-container {
  height: v-bind(containerHeight);
  overflow: hidden;
}
</style>
