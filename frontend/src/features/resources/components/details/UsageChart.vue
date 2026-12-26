<template>
  <!--
    UsageChart — one chart of the usage over time in its frame: its name on the
    top line at the left, a summary (now / peak) at the right, the sparkline
    inside. A click on it, or Enter, asks to show it large (UsageChartDialog).
    Used by UsageHistoryPanel and by the Node groups tab.
  -->
  <fieldset class="uh-chart" :data-testid="`usage-chart-${chart.key}`">
    <legend class="uh-chart-legend">
      <span class="uh-chart-title">{{ chart.title }}</span>
      <span class="uh-chart-rule" aria-hidden="true" />
      <span v-if="summary" class="uh-chart-summary" :title="summary">{{ summary }}</span>
      <Maximize2 class="uh-chart-enlarge" aria-hidden="true" />
    </legend>
    <div
      class="uh-chart-body"
      role="button"
      tabindex="0"
      :aria-label="`Enlarge: ${label}`"
      :data-chart-id="chartId"
      data-testid="usage-chart-enlarge"
      @click="emit('enlarge')"
      @keydown.enter.prevent="emit('enlarge')"
      @keydown.space.prevent="emit('enlarge')"
    >
      <Sparkline
        :values="chart.values"
        :start-ms="startMs"
        :step-ms="stepMs"
        :format="chart.format"
        :color="chart.color"
        :references="chart.references"
        :markers="chart.markers"
        :shade-until-ms="shadeUntilMs"
        :shade-label="shadeLabel"
        :pale-at="chart.paleAt"
        :pale-label="chart.paleLabel"
        :label="label"
      />
    </div>
  </fieldset>
</template>

<script setup lang="ts">
import { Maximize2 } from 'lucide-vue-next'
import Sparkline from '@/components/charts/Sparkline.vue'
import type { ChartSpec } from '../../lib/usageHistory'

defineProps<{
  chart: ChartSpec
  /** Names it among the page's charts (useEnlargedChart). */
  chartId: string
  startMs: number
  stepMs: number
  /** The chart's accessible name. */
  label: string
  summary?: string
  shadeUntilMs?: number
  shadeLabel?: string
}>()
const emit = defineEmits<{ enlarge: [] }>()
</script>

<style scoped>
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
/* Always takes its place, so that showing it moves nothing. */
.uh-chart-enlarge { flex: none; width: 0.75rem; height: 0.75rem; margin-right: 0.25rem; color: var(--muted-foreground); opacity: 0; }
.uh-chart:hover .uh-chart-enlarge,
.uh-chart:focus-within .uh-chart-enlarge { opacity: 1; }
.uh-chart-body { cursor: zoom-in; border-radius: 0.125rem; }
.uh-chart-body:focus-visible { outline: 2px solid var(--ring); outline-offset: 2px; }
</style>
