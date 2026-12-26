<!--
  LargeChart — a Sparkline as large as its container, with what a small one has
  no room for: the value axis with grid lines, the time axis, and a legend of
  what is drawn. The labels are HTML over percentages: the SVG is stretched, and
  text in it would be too.
-->
<template>
  <div class="flex min-h-0 flex-col gap-3">
    <div class="grid min-h-0 flex-1 grid-cols-[auto_minmax(0,1fr)] grid-rows-[minmax(0,1fr)_auto] gap-x-2 gap-y-2 pr-6 pt-2 text-xs text-muted-foreground">
      <!-- The column is as wide as its widest label; the labels sit at their grid lines. -->
      <div class="relative" data-testid="chart-values">
        <span v-for="tick in valueAxis" :key="tick.value" class="invisible block h-0 whitespace-nowrap">{{ tick.text }}</span>
        <span
          v-for="tick in valueAxis"
          :key="`at-${tick.value}`"
          class="absolute right-0 translate-y-1/2 whitespace-nowrap leading-none"
          :style="{ bottom: percent(tick.at) }"
        >{{ tick.text }}</span>
      </div>
      <div ref="plotRef" class="relative min-h-40">
        <div
          v-for="tick in valueAxis"
          :key="tick.value"
          class="absolute inset-x-0 border-t border-border"
          data-testid="chart-grid"
          :style="{ bottom: percent(tick.at) }"
          aria-hidden="true"
        />
        <div class="absolute inset-0">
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
            :height="Math.round(height) || FALLBACK_HEIGHT"
            readout-at-cursor
          />
        </div>
      </div>
      <div class="relative col-start-2 h-4" data-testid="chart-times">
        <span
          v-for="tick in timeAxis"
          :key="tick.atMs"
          class="absolute top-0 -translate-x-1/2 whitespace-nowrap leading-none"
          :style="{ left: percent(tick.at) }"
        >{{ tick.text }}</span>
      </div>
    </div>

    <ul class="flex flex-wrap gap-x-5 gap-y-1 text-xs text-muted-foreground" data-testid="chart-legend">
      <li v-if="chart.values.some(v => v !== null)" class="flex items-center gap-1.5">
        <span class="h-2.5 w-3 rounded-[1px] opacity-60" :style="{ background: chart.color }" aria-hidden="true" />{{ usedLabel }}
      </li>
      <li v-if="chart.paleLabel && chart.paleAt?.length" class="flex items-center gap-1.5">
        <span class="h-2.5 w-3 rounded-[1px] opacity-25" :style="{ background: chart.color }" aria-hidden="true" />{{ chart.paleLabel }}
      </li>
      <li v-for="line in lines" :key="line.label" class="flex items-center gap-1.5">
        <svg class="h-2.5 w-5" viewBox="0 0 20 10" aria-hidden="true">
          <line x1="0" x2="20" y1="5" y2="5" stroke-width="1.5" :style="{ stroke: line.stroke, strokeDasharray: line.dash }" />
        </svg>{{ line.label }}
      </li>
      <li v-for="mark in marks" :key="mark.label" class="flex items-center gap-1.5">
        <span class="h-3 w-0.5" :style="{ background: mark.color }" aria-hidden="true" />{{ mark.label }}
      </li>
      <li v-if="shadeUntilMs !== undefined && shadeUntilMs > startMs" class="flex items-center gap-1.5">
        <span class="h-2.5 w-3 bg-muted" aria-hidden="true" />{{ shadeLabel }}
      </li>
    </ul>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useElementSize } from '@vueuse/core'
import Sparkline from './Sparkline.vue'
import { timeTicks, type ValueTick } from './chartAxes'
import { HEADROOM, REFERENCE_STROKES, scaleTop, xAtTime, type SparklineMarker, type SparklineReference } from './sparklineGeometry'

const props = defineProps<{
  chart: {
    values: (number | null)[]
    format: (v: number) => string
    /** The value axis for a scale up to yMax. */
    ticks: (yMax: number) => ValueTick[]
    color: string
    references: SparklineReference[]
    markers: SparklineMarker[]
    /** Points drawn paler, and what they are. */
    paleAt?: number[]
    paleLabel?: string
  }
  startMs: number
  stepMs: number
  /** The chart's accessible name. */
  label: string
  /** What the bars are, in the legend. */
  usedLabel: string
  shadeUntilMs?: number
  shadeLabel?: string
}>()

/** Before the first measure. */
const FALLBACK_HEIGHT = 320
/** The width a time label needs to stay apart from the next, px. */
const TIME_LABEL_WIDTH = 72

const plotRef = ref<HTMLElement | null>(null)
const { width, height } = useElementSize(plotRef)

/** The value axis on the scale the Sparkline draws with; at: 0 the bottom, 1 the top. */
const valueAxis = computed(() => {
  const top = scaleTop(props.chart, HEADROOM)
  return top > 0 ? props.chart.ticks(top).map(tick => ({ ...tick, at: tick.value / top })) : [{ value: 0, text: '0', at: 0 }]
})
const timeAxis = computed(() => {
  const max = width.value > 0 ? Math.min(12, Math.max(1, Math.floor(width.value / TIME_LABEL_WIDTH))) : 8
  return timeTicks(props.startMs, props.stepMs, props.chart.values.length, max)
})

const lines = computed(() => props.chart.references.map(r => ({ label: r.label, ...REFERENCE_STROKES[r.tone] })))
/** Of the marks on the chart: an older one has no line to explain. */
const marks = computed(() => {
  const { markers, values } = props.chart
  const drawn = markers.filter(m => xAtTime(m.atMs, props.startMs, props.stepMs, values.length, 1) !== null)
  return [
    drawn.some(m => !m.oom) && { label: 'Restart', color: 'var(--color-status-warning)' },
    drawn.some(m => m.oom) && { label: 'OOM kill and restart', color: 'var(--color-status-error)' },
  ].filter(mark => mark !== false)
})

function percent(share: number): string {
  return `${Math.round(share * 10_000) / 100}%`
}
</script>
