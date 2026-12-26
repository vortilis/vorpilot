<!--
  NodeGroupsTab — the Node groups tab of Cluster Dashboard: allocatable,
  requests and usage of the nodes over time, by the values of node labels (a
  node pool, a zone, a pool in a zone), and what a cloud's nodes are estimated
  to cost.

  The labels and the window are in the link; without them the labels last chosen
  for this cluster are taken, and the first time the user picks. A label the
  metrics do not have gives no charts but says what the metrics need
  (NodeLabelsHint); the tab asks again every minute, so the charts come by
  themselves once it is there.

  Route: /c/:cluster/reports/cluster-dashboard/node-groups[?by=<label>,<label>&window=24h]
-->
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ChevronDown, Loader2 } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { formatChartTime } from '@/components/charts/sparklineGeometry'
import { useScoutClient } from '@/services/scoutClient'
import { useEnlargedChart } from '@/features/resources/composables/useEnlargedChart'
import { useUsagePolling } from '@/features/resources/composables/useUsagePolling'
import UsageChartDialog from '@/features/resources/components/details/UsageChartDialog.vue'
import UsageWindowSwitch from '@/features/resources/components/details/UsageWindowSwitch.vue'
import type { UsageWindow } from '@/services/adapters/types-stats'
import NodeGroupCard from './NodeGroupCard.vue'
import NodeLabelPicker from './NodeLabelPicker.vue'
import NodeLabelsHint from './NodeLabelsHint.vue'
import { clusterCostText, pricesText, unpricedText } from './nodeCosts'
import { useNodeGroupChoice } from './useNodeGroupChoice'
import {
  DEFAULT_WINDOW, NO_USAGE_TEXT, RETRYING_TEXT, enlargedCharts, firstPointMs, groupId, initialKeys, keysFromQuery, keysToQuery,
  labelsSince, noStoreText, windowFromQuery,
} from './nodeGroups'

const ROUTE_NAME = 'cluster-dashboard-node-groups'
const MINUTE_MS = 60_000

const route = useRoute()
const router = useRouter()
const adapter = useScoutClient()
const { choiceOf, remember } = useNodeGroupChoice()

const clusterId = computed(() => route.params.cluster as string)
const linked = computed(() => keysFromQuery(route.query.by))
const keys = computed(() => (linked.value.length > 0 ? linked.value : choiceOf(clusterId.value)))

function replaceQuery(query: Record<string, string | undefined>) {
  void router.replace({ query: { ...route.query, ...query } })
}

// The link follows the remembered choice, so what is on screen can be shared.
watch([keys, linked], () => {
  if (route.name === ROUTE_NAME && linked.value.length === 0 && keys.value.length > 0) {
    replaceQuery({ by: keysToQuery(keys.value) })
  }
}, { immediate: true })

const window = computed<UsageWindow>({
  get: () => windowFromQuery(route.query.window),
  set: value => replaceQuery({ window: value === DEFAULT_WINDOW ? undefined : value }),
})

const {
  answer: labels, state: labelsState, retrying: labelsRetrying, noStoreReason,
} = useUsagePolling({
  subject: () => clusterId.value,
  request: () => {
    const cluster = clusterId.value
    return cluster && adapter.listNodeGroupLabels ? signal => adapter.listNodeGroupLabels!(cluster, signal) : null
  },
  refreshMs: () => MINUTE_MS,
})

const { answer: usage, state: usageState, stale, retrying: usageRetrying } = useUsagePolling({
  subject: () => `${clusterId.value}\u0000${keysToQuery(keys.value)}`,
  variant: () => window.value,
  request: () => {
    if (!clusterId.value || keys.value.length === 0 || !adapter.getNodeGroupUsage) return null
    const request = { clusterId: clusterId.value, labelKeys: keys.value, window: window.value }
    return signal => adapter.getNodeGroupUsage!(request, signal)
  },
  refreshMs: resp => (resp.missingLabels.length > 0 || resp.labelsPending ? MINUTE_MS : resp.stepSeconds * 1000),
})

const pickerOpen = ref(false)
/** What the picker ticks at first; kept while it is open, so a refresh of the labels does not untick anything. */
const initial = ref<string[]>([])
watch([pickerOpen, keys, () => labels.value !== null], () => {
  initial.value = initialKeys(keys.value, labels.value?.labels ?? [])
}, { immediate: true })

function apply(chosen: string[]) {
  pickerOpen.value = false
  remember(clusterId.value, chosen)
  replaceQuery({ by: keysToQuery(chosen) })
}

/** Missing from the metrics because no node has them: known once the labels are read. */
const gone = computed(() => {
  const known = labels.value?.labels
  return known ? (usage.value?.missingLabels ?? []).filter(key => !known.some(label => label.key === key)) : []
})

/** Said instead of the charts. */
const message = computed<{ id: string; text: string } | null>(() => {
  const shown = usage.value
  if (!shown) return null
  if (shown.tooLarge) {
    return { id: 'too-large', text: `The metrics store gave up on this query — it is too heavy.${window.value === '1h' ? '' : ' Try a shorter window.'}` }
  }
  if (shown.labelsPending) {
    return {
      id: 'pending',
      text: `The labels have just reached the metrics. The first point comes at about ${formatChartTime(firstPointMs(shown))}; a shorter window shows it sooner.`,
    }
  }
  return shown.groups.length === 0 ? { id: 'empty', text: 'The metrics store has no data for these nodes in this window.' } : null
})

/** Of all the nodes the cluster has, whatever the groups and the window; null off a cloud. */
const clusterCost = computed(() => {
  const cost = usage.value?.clusterCost
  if (!usage.value || !cost) return null
  const total = clusterCostText(cost)
  return { total, unpriced: unpricedText(cost), prices: total && pricesText(usage.value.pricesAsOf, cost) }
})

const page = ref<HTMLElement | null>(null)
// Other nodes (their usage is not `ready` at first), or no charts to come back
// to: the page says why, not the dialog.
const { enlarged, close } = useEnlargedChart(page, () =>
  usageState.value !== 'ready' || (usage.value?.missingLabels.length ?? 0) > 0 || labelsState.value === 'hidden' || !!labels.value?.tooLarge)

const notes = computed(() => {
  const shown = usage.value
  if (!shown) return []
  const since = labelsSince(shown)
  return [
    shown.groupsTotal > shown.groups.length && `Showing ${shown.groups.length} of ${shown.groupsTotal} groups, the ones with the most nodes.`,
    since !== null && `No data before ${formatChartTime(since)}: the metrics had no such node labels then.`,
    shown.requestsSource === '' && !shown.partial && 'Requests need the pod metrics of kube-state-metrics in the metrics store.',
    shown.partial && 'Part of the data could not be read this time.',
  ].filter((note): note is string => note !== false)
})
</script>

<template>
  <div ref="page" class="flex h-full flex-col gap-4 overflow-y-auto p-4" data-testid="node-groups-tab">
    <p v-if="labelsState === 'hidden'" class="text-sm text-muted-foreground" data-testid="node-groups-unavailable">
      {{ noStoreReason ? noStoreText(noStoreReason) : 'Node groups need permission to list the nodes of the cluster.' }}
    </p>

    <p v-else-if="labels?.tooLarge" class="max-w-3xl text-sm text-muted-foreground" data-testid="node-groups-labels-too-large">
      The metrics hold more node labels than VorPilot reads at once. Let kube-state-metrics export only the labels you group by
      (<code>--metric-labels-allowlist</code>) instead of all of them.
    </p>

    <!-- The first time: pick the labels. -->
    <template v-else-if="keys.length === 0">
      <p v-if="!labels" class="flex items-center gap-2 text-sm text-muted-foreground" data-testid="node-groups-loading">
        <Loader2 class="size-4 animate-spin" /> {{ labelsRetrying ? RETRYING_TEXT : 'Reading the node labels…' }}
      </p>
      <section v-else class="flex max-w-2xl flex-col gap-3 rounded-md border p-4" data-testid="node-groups-first">
        <div>
          <h2 class="text-sm font-medium">Group nodes by</h2>
          <p class="text-xs text-muted-foreground">CPU and memory over time: allocatable, requested and used by each group of nodes.</p>
        </div>
        <p v-if="labels.labels.length === 0" class="text-sm text-muted-foreground">The nodes of this cluster have no labels to group by.</p>
        <NodeLabelPicker v-else :labels="labels.labels" :initial="initial" @apply="apply" />
      </section>
    </template>

    <template v-else>
      <div class="flex flex-wrap items-center gap-3">
        <Popover v-model:open="pickerOpen">
          <PopoverTrigger as-child>
            <Button variant="outline" size="sm" class="max-w-full font-normal" data-testid="node-groups-by">
              <span class="shrink-0 text-muted-foreground">Grouped by</span>
              <span class="truncate">{{ keys.join(' · ') }}</span>
              <ChevronDown class="size-3 shrink-0 text-muted-foreground" />
            </Button>
          </PopoverTrigger>
          <PopoverContent align="start" class="w-[34rem] max-w-[90vw] p-3">
            <NodeLabelPicker v-if="labels" :labels="labels.labels" :initial="initial" @apply="apply" />
            <p v-else class="text-sm text-muted-foreground">Reading the node labels…</p>
          </PopoverContent>
        </Popover>
        <UsageWindowSwitch v-model="window" />
        <span v-if="usage && usage.groups.length > 0" class="text-xs text-muted-foreground" data-testid="node-groups-legend">
          Bars: used · dashed line: requested · dotted line: allocatable
        </span>
        <span v-if="stale" class="text-xs text-muted-foreground">Not refreshed — retrying</span>
      </div>

      <p v-if="usageState === 'hidden'" class="text-sm text-muted-foreground" data-testid="node-groups-hidden">
        These labels cannot be read. Choose others.
      </p>
      <p v-else-if="!usage" class="flex items-center gap-2 text-sm text-muted-foreground" data-testid="node-groups-loading">
        <Loader2 class="size-4 animate-spin" /> {{ usageRetrying ? RETRYING_TEXT : 'Loading…' }}
      </p>
      <NodeLabelsHint
        v-else-if="usage.missingLabels.length > 0"
        :missing="usage.missingLabels"
        :gone="gone"
        :node-state-metrics="usage.nodeStateMetrics"
      />
      <p v-else-if="message" class="text-sm text-muted-foreground" :data-testid="`node-groups-${message.id}`">{{ message.text }}</p>
      <template v-else>
        <div v-if="clusterCost" class="text-xs text-muted-foreground" data-testid="node-groups-cost">
          <p v-if="clusterCost.total" class="text-sm font-medium text-foreground">{{ clusterCost.total }}</p>
          <p v-if="clusterCost.unpriced">{{ clusterCost.unpriced }}</p>
          <p v-if="clusterCost.prices">{{ clusterCost.prices }}</p>
        </div>
        <!-- Three charts a group take the whole width. -->
        <div class="grid gap-3" :class="!clusterCost && '2xl:grid-cols-2'">
          <NodeGroupCard
            v-for="group in usage.groups"
            :key="groupId(group)"
            :group="group"
            :start-ms="usage.startMs"
            :step-ms="usage.stepSeconds * 1000"
            :points="usage.points"
            :window="window"
            @enlarge="enlarged = $event"
          />
        </div>
        <ul v-if="notes.length > 0" class="text-xs text-muted-foreground" data-testid="node-groups-notes">
          <li v-for="note in notes" :key="note">{{ note }}</li>
        </ul>
      </template>
    </template>
    <UsageChartDialog
      v-if="enlarged !== null"
      v-model:open-id="enlarged"
      v-model:window="window"
      :charts="usage ? enlargedCharts(usage.groups, usage.points) : []"
      :message="message?.text ?? (usage ? NO_USAGE_TEXT : usageRetrying ? RETRYING_TEXT : 'Loading…')"
      :stale="stale"
      :start-ms="usage?.startMs ?? 0"
      :step-ms="(usage?.stepSeconds ?? 0) * 1000"
      @close="close"
    />
  </div>
</template>
