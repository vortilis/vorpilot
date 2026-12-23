<template>
  <!--
    UsageHistoryPanel — the usage history of one target from the cluster's
    metrics store: a window switch, CPU / memory (disk, claim fill)
    sparklines with their references, the notes that explain gaps. Hidden
    when the cluster has no store, the target has no history for this user, or
    Scout is too old. Used by the detail-page section (UsageHistorySection)
    and by Cluster Dashboard.
  -->
  <fieldset v-if="state === 'ready'" class="section-card" data-testid="usage-history">
    <!-- The title on the top line at the left, the window switch at the right (like the charts' frames). -->
    <legend class="uh-legend">
      <span class="section-title">{{ title }}</span>
      <span class="uh-legend-rule" aria-hidden="true" />
      <span v-if="stale" class="uh-note">Not refreshed — retrying</span>
      <Tabs :model-value="window" class="uh-windows" @update:model-value="selectWindow">
        <TabsList class="h-6">
          <TabsTrigger
            v-for="w in USAGE_WINDOWS"
            :key="w"
            :value="w"
            class="px-2 py-0 text-xs"
            :data-testid="`usage-window-${w}`"
          >
            {{ w }}
          </TabsTrigger>
        </TabsList>
      </Tabs>
    </legend>

    <p v-if="!history" class="uh-message" data-testid="usage-history-loading">Loading…</p>
    <p v-else-if="history.tooLarge" class="uh-message" data-testid="usage-history-too-large">
      The metrics store gave up on this query for this {{ kindLabel }} — it is too heavy.{{ shorterWindowHint ? ' Try a shorter window.' : '' }}
    </p>
    <p v-else-if="history.podsUnknown" class="uh-message" data-testid="usage-history-pods-unknown">
      This {{ kindLabel }}'s pods cannot be found: listing its ReplicaSets is not allowed.
    </p>
    <p v-else-if="charts.length === 0" class="uh-message" data-testid="usage-history-empty">
      The metrics store has no data for this {{ kindLabel }} in this window.
    </p>

    <div v-else class="uh-charts">
      <!-- Each chart framed like the card: its name on the top line at the left, now / peak at the right. -->
      <fieldset v-for="chart in charts" :key="chart.key" class="uh-chart" :data-testid="`usage-chart-${chart.key}`">
        <legend class="uh-chart-legend">
          <span class="uh-chart-title">{{ chart.title }}</span>
          <span class="uh-chart-rule" aria-hidden="true" />
          <span v-if="summaryText(chart)" class="uh-chart-summary">{{ summaryText(chart) }}</span>
        </legend>
        <Sparkline
          :values="chart.values"
          :start-ms="history.startMs"
          :step-ms="history.stepSeconds * 1000"
          :format="chart.format"
          :color="chart.color"
          :references="chart.references"
          :markers="chart.markers"
          :shade-until-ms="history.podsKnownSinceMs"
          shade-label="Earlier pods of this workload are not known: their ReplicaSets are gone"
          :label="`${chart.title} over the last ${window}`"
        />
      </fieldset>
    </div>

    <template v-if="history && !history.tooLarge && charts.length > 0">
      <p v-if="fillText" class="uh-forecast" data-testid="usage-history-forecast">{{ fillText }}</p>
      <ul class="uh-notes">
        <li v-if="dataSince">No data before {{ dataSince }}.</li>
        <li v-if="knownSinceText">{{ knownSinceText }}</li>
        <li v-if="restartsHint">Restart marks need kube-state-metrics in the metrics store.</li>
        <li v-if="currentRequestsHint">Requests and limits are the current pods' — their history needs kube-state-metrics.</li>
        <li v-if="history.partial">Part of the data could not be read this time.</li>
      </ul>
    </template>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * UsageHistoryPanel — see the template comment. Polling is in
 * useUsageHistory; which charts a history makes is in lib/usageHistory.ts.
 */
import { computed, ref } from 'vue'
import Sparkline from '@/components/charts/Sparkline.vue'
import { formatChartTime } from '@/components/charts/sparklineGeometry'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import type { UsageWindow } from '@/services/adapters/types-stats'
import { useUsageHistory, type UsageHistoryTarget } from '../../composables/useUsageHistory'
import {
  USAGE_WINDOWS, chartsFor, firstValueIndex, formatFillIn, hasRestartMarks, summarize, type ChartSpec, type ExtraReferences,
} from '../../lib/usageHistory'

const props = withDefaults(defineProps<{
  target: UsageHistoryTarget | null
  /** How the target is named in messages ("pod", "namespace", "cluster"). */
  kindLabel: string
  title?: string
  /** References the page already holds (quota, capacity). */
  extraReferences?: ExtraReferences
  /** When the target was created (ms); "no data before" is not said for data younger than it. */
  createdMs?: number
}>(), {
  title: 'Usage history',
  extraReferences: () => ({}),
  createdMs: undefined,
})

const window = ref<UsageWindow>('1h')
const { history, state, stale } = useUsageHistory(() => props.target, window)

function selectWindow(value: string | number) {
  if (USAGE_WINDOWS.includes(value as UsageWindow)) window.value = value as UsageWindow
}

const charts = computed<ChartSpec[]>(() => {
  const t = props.target
  return t && history.value ? chartsFor(t.kind, history.value, props.extraReferences) : []
})

/**
 * A shorter window helps unless it is the shortest already. For the cluster
 * it helps too when the store sums it (cAdvisor: one series, too heavy only
 * to compute); a cluster too big for node_exporter's per-node answer is rare
 * and noted in TODO.
 */
const shorterWindowHint = computed(() => window.value !== '1h')

function summaryText(chart: ChartSpec): string {
  const { last, peak } = summarize(chart.values)
  if (last === null || peak === null) return ''
  return `now ${chart.format(last)} · peak ${chart.format(peak)}`
}

/**
 * When the data starts well inside the window. Said neutrally:
 * a young object, a CronJob between runs or a store keeping less than the
 * window all look alike; and not said at all when the target itself, or the
 * pods known of it, are younger than the data.
 */
const dataSince = computed(() => {
  const h = history.value
  const main = charts.value[0]
  if (!h || !main) return ''
  const first = firstValueIndex(main.values)
  // A gap of a few points at the start is a scrape gap.
  if (first < Math.max(3, main.values.length / 20)) return ''
  const firstMs = h.startMs + first * h.stepSeconds * 1000
  const explained = Math.max(props.createdMs ?? 0, h.podsKnownSinceMs ?? 0)
  if (explained >= firstMs - h.stepSeconds * 1000) return ''
  return formatChartTime(firstMs)
})

const knownSinceText = computed(() => {
  const since = history.value?.podsKnownSinceMs
  if (since === undefined || !history.value || since <= history.value.startMs) return ''
  return `Pods before ${formatChartTime(since)} are not counted: the ReplicaSets that ran them are gone.`
})

/** Not when the KSM query itself failed: then "partial" says it. */
const restartsHint = computed(() => {
  const kind = props.target?.kind
  return kind !== undefined && hasRestartMarks(kind) && history.value !== null &&
    !history.value.restartsAvailable && !history.value.partial
})

const currentRequestsHint = computed(() => {
  const h = history.value
  return h !== null && h.requestsSource === 'current' && (h.current?.pods ?? 0) > 0
})

const fillText = computed(() => {
  const seconds = history.value?.fullInSeconds
  return seconds === undefined ? '' : `At the current rate this claim fills up in ${formatFillIn(seconds)}.`
})
</script>

<style scoped>
/* .section-card, .section-title — globals.css */
/*
 * The card's legend spans the top edge like the charts' (see .uh-chart): the
 * title at the left, the window switch at the right, a rule drawn between.
 */
.uh-legend { display: flex; align-items: center; width: 100%; padding: 0; }
.uh-legend-rule { flex: 1 1 auto; min-width: 0.5rem; border-top: 1px solid var(--border); }
.uh-note { flex: none; padding: 0 0.375rem; font-size: 0.75rem; color: var(--muted-foreground); }
.uh-windows { flex: none; padding: 0 0.375rem; }
.uh-charts { display: grid; gap: 0.75rem; margin-top: 0.25rem; grid-template-columns: repeat(auto-fit, minmax(16rem, 1fr)); }
/*
 * A chart's frame. The legend spans the whole top edge, so the fieldset's own
 * top line shows only at the corners; .uh-chart-rule draws it between the
 * name and the summary, at the legend's middle where the border runs.
 */
.uh-chart {
  min-width: 0;
  margin: 0;
  padding: 0.125rem 0.5rem 0.5rem;
  border: 1px solid var(--border);
  border-radius: 0.375rem;
}
.uh-chart-legend { display: flex; align-items: center; width: 100%; padding: 0; font-size: 0.75rem; line-height: 1; }
.uh-chart-title { flex: none; padding: 0 0.375rem; font-weight: 500; color: var(--foreground); }
.uh-chart-rule { flex: 1 1 auto; min-width: 0.5rem; border-top: 1px solid var(--border); }
.uh-chart-summary {
  flex: 0 1 auto;
  min-width: 0;
  padding: 0 0.375rem;
  color: var(--muted-foreground);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.uh-message { margin: 0.25rem 0; font-size: 0.8rem; color: var(--muted-foreground); }
.uh-forecast { margin: 0.5rem 0 0; font-size: 0.8rem; color: var(--foreground); }
.uh-notes { margin: 0.5rem 0 0; padding: 0; list-style: none; font-size: 0.7rem; color: var(--muted-foreground); }
.uh-notes li + li { margin-top: 0.125rem; }
</style>
