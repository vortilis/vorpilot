<!--
  Sparkline — a small SVG bar chart over a fixed set of points: a bar per
  point with a value (none for a gap), dashed reference lines (requests,
  limits, capacity) stepping with the bars, restart marks, an optional shaded
  span at the start, and a hover readout over the bar under the pointer. No
  chart library: the geometry is sparklineGeometry.ts. The SVG stretches to
  its container's width (preserveAspectRatio="none", strokes not scaled);
  colors come from theme tokens.
-->
<template>
  <div class="sparkline" :style="{ height: `${height}px` }">
    <svg
      ref="svgRef"
      class="sparkline-svg"
      :viewBox="`0 0 ${WIDTH} ${height}`"
      preserveAspectRatio="none"
      role="img"
      :aria-label="label"
      @pointermove="onPointerMove"
      @pointerleave="hover = null"
    >
      <rect
        v-if="shadeX !== null && shadeX > 0"
        class="sparkline-shade"
        x="0"
        y="0"
        :width="shadeX"
        :height="height"
      >
        <title>{{ shadeLabel }}</title>
      </rect>
      <path :d="geometry.bars" class="sparkline-bars" :style="{ fill: color }" />
      <path v-if="geometry.paleBars" :d="geometry.paleBars" class="sparkline-bars-pale" :style="{ fill: color }" data-testid="sparkline-pale" />
      <rect
        v-if="hoverBar"
        class="sparkline-bar-hover"
        :x="hoverBar.x"
        :y="hoverBar.y"
        :width="hoverBar.width"
        :height="hoverBar.height"
        :style="{ fill: color }"
      />
      <!-- References over the bars, so a bar never hides its request or limit. -->
      <path
        v-for="(d, i) in geometry.references"
        :key="`ref-${i}`"
        :d="d"
        class="sparkline-ref"
        :style="{ stroke: stroke(i)?.stroke, strokeDasharray: stroke(i)?.dash }"
        vector-effect="non-scaling-stroke"
      />
      <line
        v-for="(marker, i) in placedMarkers"
        :key="`marker-${i}`"
        :x1="marker.x"
        :x2="marker.x"
        y1="0"
        :y2="height"
        class="sparkline-marker"
        :class="{ 'sparkline-marker-oom': marker.oom }"
        vector-effect="non-scaling-stroke"
      >
        <title>{{ marker.label }}</title>
      </line>
      <line
        v-if="hover !== null"
        :x1="hoverX"
        :x2="hoverX"
        y1="0"
        :y2="height"
        class="sparkline-cursor"
        vector-effect="non-scaling-stroke"
      />
    </svg>
    <div v-if="hover !== null" class="sparkline-readout" :style="readoutPosition">
      <span class="sparkline-time">{{ hoverTime }}</span>
      <span>{{ hoverValue }}</span>
      <span v-if="paleLabel && paleAt.includes(hover)" class="sparkline-readout-ref">{{ paleLabel }}</span>
      <span v-for="ref in hoverReferences" :key="ref.label" class="sparkline-readout-ref">{{ ref.label }} {{ ref.text }}</span>
      <span
        v-for="(marker, i) in hoverMarkers"
        :key="`hm-${i}`"
        class="sparkline-readout-marker"
        :class="{ oom: marker.oom }"
      >{{ marker.label }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * Sparkline — see the template comment. Dumb over props: the caller passes
 * values on evenly spaced points (startMs + i·stepMs) and formats them.
 */
import { computed, ref } from 'vue'
import {
  HEADROOM, REFERENCE_STROKES, barAt, formatChartTime, indexAtX, sparklineGeometry, xAt, xAtTime, xBeforeTime,
  type SparklineBox, type SparklineMarker, type SparklineReference,
} from './sparklineGeometry'

const props = withDefaults(defineProps<{
  values: (number | null)[]
  startMs: number
  stepMs: number
  format: (v: number) => string
  /** The chart's accessible name. */
  label: string
  color?: string
  references?: SparklineReference[]
  markers?: SparklineMarker[]
  /** Shade the chart before this time (e.g. pods not known then). */
  shadeUntilMs?: number
  shadeLabel?: string
  /** Points whose value is not whole: their bars are paler, and the readout says why. */
  paleAt?: number[]
  paleLabel?: string
  height?: number
  /** Put the readout beside the pointer's bar; a small chart has it in the far corner, off the bars. */
  readoutAtCursor?: boolean
}>(), {
  color: 'var(--chart-1)',
  references: () => [],
  markers: () => [],
  shadeUntilMs: undefined,
  shadeLabel: '',
  paleAt: () => [],
  paleLabel: '',
  height: 64,
})

/** The viewBox width; the SVG is stretched to the container. */
const WIDTH = 600
/** The share of a slot left free between bars: a visible gap at a few pixels per bar. */
const GAP = 0.25

const svgRef = ref<SVGSVGElement | null>(null)
const hover = ref<number | null>(null)

const box = computed<SparklineBox>(() => ({ width: WIDTH, height: props.height, headroom: HEADROOM, gap: GAP }))

const geometry = computed(() => sparklineGeometry({ values: props.values, references: props.references, pale: props.paleAt }, box.value))

/** How reference i is drawn. */
function stroke(i: number) {
  const reference = props.references[i]
  return reference && REFERENCE_STROKES[reference.tone]
}

/** The bar under the pointer, drawn again in full color. */
const hoverBar = computed(() =>
  hover.value === null ? null : barAt(props.values, hover.value, geometry.value.yMax, box.value))

const n = computed(() => props.values.length)

const placedMarkers = computed(() => props.markers
  .map(m => ({ ...m, x: xAtTime(m.atMs, props.startMs, props.stepMs, n.value, WIDTH) }))
  .filter((m): m is SparklineMarker & { x: number } => m.x !== null))

const shadeX = computed(() => {
  if (props.shadeUntilMs === undefined) return null
  return xBeforeTime(props.shadeUntilMs, props.startMs, props.stepMs, n.value, WIDTH)
})

function onPointerMove(event: PointerEvent) {
  const svg = svgRef.value
  if (!svg) return
  const rect = svg.getBoundingClientRect()
  hover.value = indexAtX(((event.clientX - rect.left) / rect.width) * WIDTH, n.value, WIDTH)
}

const hoverX = computed(() => (hover.value === null ? 0 : xAt(hover.value, n.value, WIDTH)))

const readoutPosition = computed(() => {
  const share = (hoverX.value / WIDTH) * 100
  const onLeft = share > 50
  if (!props.readoutAtCursor) return onLeft ? { left: '4px' } : { right: '4px' }
  return onLeft ? { right: `calc(${100 - share}% + 10px)` } : { left: `calc(${share}% + 10px)` }
})

const hoverTime = computed(() =>
  hover.value === null ? '' : formatChartTime(props.startMs + hover.value * props.stepMs))

const hoverValue = computed(() => {
  if (hover.value === null) return ''
  const v = props.values[hover.value]
  return v === null || v === undefined ? 'no data' : props.format(v)
})

/** Marks within half a step of the hovered point (a 1px mark is hard to point at). */
const hoverMarkers = computed(() => {
  const i = hover.value
  if (i === null) return []
  const at = props.startMs + i * props.stepMs
  return props.markers.filter(m => Math.abs(m.atMs - at) <= props.stepMs / 2)
})

const hoverReferences = computed(() => {
  const i = hover.value
  if (i === null) return []
  return props.references.flatMap(ref => {
    const v = ref.values ? ref.values[i] : ref.value
    return v === null || v === undefined ? [] : [{ label: ref.label, text: props.format(v) }]
  })
})
</script>

<style scoped>
.sparkline { position: relative; width: 100%; }
.sparkline-svg { display: block; width: 100%; height: 100%; overflow: visible; }
.sparkline-bars { fill-opacity: 0.6; }
.sparkline-bars-pale { fill-opacity: 0.25; }
.sparkline-bar-hover { fill-opacity: 1; }
.sparkline-ref { fill: none; stroke-width: 1; }
.sparkline-marker { stroke: var(--color-status-warning); stroke-width: 1; }
.sparkline-marker-oom { stroke: var(--color-status-error); stroke-width: 1.5; }
.sparkline-cursor { stroke: var(--border); stroke-width: 1; }
.sparkline-shade { fill: var(--muted); opacity: 0.6; }
.sparkline-readout {
  position: absolute;
  top: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
  padding: 2px 6px;
  font-size: 0.7rem;
  line-height: 1.2;
  white-space: nowrap;
  pointer-events: none;
  background: var(--popover);
  color: var(--popover-foreground);
  border: 1px solid var(--border);
  border-radius: 4px;
}
.sparkline-time { color: var(--muted-foreground); }
.sparkline-readout-ref { color: var(--muted-foreground); }
.sparkline-readout-marker { color: var(--color-status-warning); }
.sparkline-readout-marker.oom { color: var(--color-status-error); }
</style>
