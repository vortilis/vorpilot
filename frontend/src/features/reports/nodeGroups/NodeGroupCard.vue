<!--
  NodeGroupCard — one group of nodes: its name, how many nodes it has now, its
  CPU and memory over the window (usage as bars, allocatable and requests as
  lines), and what its nodes are estimated to cost when they are a cloud's.
-->
<script setup lang="ts">
import { computed } from 'vue'
import UsageChart from '@/features/resources/components/details/UsageChart.vue'
import type { NodeGroupUsage, UsageWindow } from '@/services/adapters/types-stats'
import { COST_CHART, costNotes } from './nodeCosts'
import { NO_USAGE_TEXT, enlargedId, groupChartSummary, groupCharts, groupTitle, nodesText } from './nodeGroups'

const props = defineProps<{
  group: NodeGroupUsage
  startMs: number
  stepMs: number
  points: number
  window: UsageWindow
}>()
const emit = defineEmits<{ enlarge: [chartId: string] }>()

const title = computed(() => groupTitle(props.group))
const charts = computed(() => groupCharts(props.group, props.points))
const three = computed(() => charts.value.length > 2)
const used = computed(() => charts.value.some(chart => chart.key !== COST_CHART))
const notes = computed(() => costNotes(props.group))
</script>

<template>
  <section class="flex min-w-0 flex-col gap-2 rounded-md border p-3" data-testid="node-group">
    <header class="flex items-baseline gap-2">
      <h3 class="min-w-0 truncate text-sm font-medium" :title="title">{{ title }}</h3>
      <span class="shrink-0 text-xs text-muted-foreground">{{ nodesText(group) }}</span>
    </header>
    <!-- Where three do not fit in a row with their summaries, the cost has one of its own. -->
    <div v-if="charts.length > 0" class="grid gap-3 md:grid-cols-2" :class="three && '2xl:grid-cols-3'">
      <UsageChart
        v-for="chart in charts"
        :key="chart.key"
        :class="three && chart.key === COST_CHART && 'md:col-span-2 2xl:col-span-1'"
        :chart="chart"
        :chart-id="enlargedId(group, chart.key)"
        :start-ms="startMs"
        :step-ms="stepMs"
        :summary="groupChartSummary(chart, group)"
        :label="`${chart.title} of ${title} over the last ${window}`"
        @enlarge="emit('enlarge', enlargedId(group, chart.key))"
      />
    </div>
    <p v-if="!used" class="text-xs text-muted-foreground" data-testid="node-group-no-usage">{{ NO_USAGE_TEXT }}</p>
    <ul v-if="notes.length > 0" class="text-xs text-muted-foreground" data-testid="node-group-cost-notes">
      <li v-for="note in notes" :key="note">{{ note }}</li>
    </ul>
  </section>
</template>
