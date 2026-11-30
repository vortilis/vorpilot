<!--
  ClusterHealthView - Cluster Health Dashboard root view.

  Layout: HealthTopBar full width, body CSS grid lg:grid-cols-3.
  Data: useClusterHealth orchestrator composable.
  Route: /c/:cluster/reports/cluster-health
  meta: { isReport: true, hasBackNav: true }
-->
<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { Activity, Lock } from 'lucide-vue-next'
import { useClusterHealth } from './composables/useClusterHealth'
import { useConnectionStatusReporter } from '@/composables/useConnectionStatusReporter'
import { noAccessMessage } from '@/composables/useResourceAccessState'
import { degradedConnectionText } from '@/lib/remoteClusterStatus'
import { describeUsageSource } from './lib/usageFromStore'
import HealthTopBar from './components/health/HealthTopBar.vue'
import StoragePanel from './components/health/StoragePanel.vue'
import NetworkPanel from './components/health/NetworkPanel.vue'
import AlertsPanel from './components/health/AlertsPanel.vue'
import ReportPageHeader from './components/ReportPageHeader.vue'
import UsageHistoryPanel from '@/features/resources/components/details/UsageHistoryPanel.vue'
import { allocatableReferences } from '@/features/resources/lib/usageHistory'

const route = useRoute()
const clusterId = computed(() => route.params.cluster as string)

const {
  nodeSummary, podSummary, connectionHealth, degradedSummary, deniedKinds,
  cpuTotal, ramTotal,
  pvcList, diskList, diskSummary,
  pollingProgress,
  usageSource,
  eventGroups,
  eventSinceMinutes,
  hideStaleEvents,
  networkIssues, serviceSummary,
  ingressIssues,
  networkPolicies,
  restartAll,
} = useClusterHealth(clusterId)

// Which source the CPU/RAM/disk/PVC numbers came from.
const usageSourceText = computed(() => describeUsageSource(usageSource.value))

// The cluster's history, drawn against the allocatable the gauges already sum.
const usageHistoryTarget = computed(() => ({ clusterId: clusterId.value, kind: 'Cluster' as const, namespace: '', name: '' }))
const allocatable = computed(() => allocatableReferences(cpuTotal.value.capacity, ramTotal.value.capacity))

// Publish stream-connection state to the global StatusBar. connectionHealth
// here is the worst-of-two (nodes + network) from useClusterHealth; 'live'/null → no signal.
const connectionStatusMessage = computed<string | null>(() => {
  switch (connectionHealth.value) {
    case 'unreachable': return 'Cluster unreachable — data is frozen'
    case 'degraded': return degradedConnectionText(degradedSummary.value)
    case 'reconnecting': return 'Connection lost — reconnecting…'
    case 'error': return 'Connection error — data may be stale'
    default: return null
  }
})
useConnectionStatusReporter('cluster-health', clusterId, connectionStatusMessage)

const noAccessText = computed(() => {
  const parts = deniedKinds.value.length > 1 ? 'those parts of the report stay' : 'that part of the report stays'
  return `${noAccessMessage(deniedKinds.value.join(', '))} — ${parts} empty.`
})
</script>

<template>
  <div class="flex flex-col h-full overflow-hidden bg-background">
    <!-- Page header -->
    <!--
      Fallback is `/` (home), NOT `/c/${clusterId}` like the other three reports.
      Reason: for admin users, the router redirect at index.ts:87-97 resolves
      `/c/:cluster` → `/c/:cluster/reports/cluster-health` — which is THIS
      view. Falling back to cluster root would create a no-op back button on
      direct-URL load for admins. Falling back to `/` escapes the cluster
      context entirely and matches "back exits the page."
    -->
    <ReportPageHeader
      title="Cluster Health"
      :subtitle="clusterId"
      :fallback-route="() => '/'"
    >
      <template #icon>
        <Activity class="size-5 text-muted-foreground" />
      </template>
    </ReportPageHeader>

    <!--
      Body: top bar + grid (existing structure, moved into a padded wrapper).
      It scrolls once the history panel and the grid's minimum no
      longer fit, so Storage / Network / Alerts are not squeezed on short screens.
    -->
    <div class="flex-1 overflow-y-auto p-4 gap-4 flex flex-col min-h-0">
      <!-- Top bar: nodes, pods, CPU, RAM, polling progress -->
      <HealthTopBar
        :node-summary="nodeSummary"
        :pod-summary="podSummary"
        :cpu-total="cpuTotal"
        :ram-total="ramTotal"
        :polling-progress="pollingProgress"
        :connection-health="connectionHealth"
        :degraded-summary="degradedSummary"
        class="shrink-0"
        @refresh="restartAll"
      />

      <!-- The source of the usage numbers -->
      <p
        v-if="usageSourceText"
        class="shrink-0 -mt-2 text-xs text-muted-foreground truncate"
        data-testid="health-usage-source"
        :title="usageSourceText"
      >
        {{ usageSourceText }}
      </p>

      <!-- Parts of the report the user may not read (RBAC) -->
      <div
        v-if="deniedKinds.length > 0"
        class="shrink-0 flex items-center gap-2 rounded-md border px-3 py-2 text-sm text-muted-foreground"
        data-testid="health-no-access"
      >
        <Lock class="size-4 shrink-0" />
        <span class="flex-1">{{ noAccessText }}</span>
        <button type="button" class="text-xs underline-offset-2 hover:underline" @click="restartAll">Retry</button>
      </div>

      <!-- The cluster's CPU / memory over time; hidden without a metrics store -->
      <UsageHistoryPanel
        :target="usageHistoryTarget"
        kind-label="cluster"
        title="CPU / Memory over time"
        :extra-references="allocatable"
        class="shrink-0"
      />

      <!-- Main grid: Storage + Network + Alerts -->
      <div class="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 auto-rows-fr gap-4 flex-1 min-h-[24rem]">
        <StoragePanel :pvc-list="pvcList" :disk-list="diskList" :disk-summary="diskSummary" />
        <NetworkPanel
          :issues="networkIssues"
          :ingress-issues="ingressIssues"
          :network-policies="networkPolicies"
          :service-summary="serviceSummary"
        />
        <AlertsPanel
          :event-groups="eventGroups"
          :pending-pods="podSummary.pendingPods"
          :crash-looping-pods="podSummary.crashLooping"
          v-model:since-minutes="eventSinceMinutes"
          v-model:hide-stale="hideStaleEvents"
        />
      </div>
    </div>
  </div>
</template>
