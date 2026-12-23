<!--
  NestedRingGauge — pure SVG concentric-ring renderer for Cluster Dashboard.

  Dumb over props: rings (RingSpec[]), size, notch (gap degrees at the bottom;
  0 = closed 360° donut), thickness, centerText, centerSub. No domain logic —
  callers assemble RingSpec[] (HealthHeroGauges + panel headers).

  notch=0 renders each ring as a <circle> (a single 360° <path A> arc with
  start==end collapses to nothing). notch>0 renders an <path> arc spanning the
  non-notch sweep. Degraded/empty is a caller concern: pass frac=0 rings +
  centerText='—'.

  Segmented mode: pass `segments` (fractions of the SAME sweep, laid end-to-end
  on the outer radius) to render one ring split into status-colored sectors — the
  unfilled remainder shows as track (e.g. free pod-slot capacity). When segments
  are present, `rings` (concentric mode) is ignored.
-->
<script setup lang="ts">
import { computed } from 'vue'
import type { RingSpec } from '../../lib/ringMath'

interface Props {
  rings: RingSpec[]       // outer → inner (concentric mode)
  segments?: RingSpec[]   // sequential sectors on one ring (segmented mode); fracs of the full sweep
  minSegmentDeg?: number  // min arc (deg) for a non-zero segment, so a lone problem pod stays visible
  size?: number           // px, square viewBox
  notch?: number          // gap degrees at the bottom; 0 = closed donut
  thickness?: number      // ring stroke width px; default derived from size
  gap?: number            // px gap between concentric rings
  trackColor?: string     // unfilled-arc color; theme token
  centerText?: string     // big center label (e.g. "6/6" or "—")
  centerSub?: string       // small caption under centerText
}

const props = withDefaults(defineProps<Props>(), {
  size: 150,
  notch: 135,
  gap: 4,
  trackColor: 'var(--border)',
  centerText: '',
  centerSub: '',
})

// Geometry constants (named, not hardcoded).
const CLOSED_CAP_DEG = 359.9          // safe cap for a would-be 360° arc
const CENTER_TEXT_DY = -1             // px, big label baseline nudge above center
const CENTER_SUB_DY_FACTOR = 0.13     // centerSub baseline = cy + size*0.13

const cx = computed(() => props.size / 2)
const cy = computed(() => props.size / 2)
const strokeW = computed(() => props.thickness ?? props.size * 0.072)

// Per-ring radius: outer ring largest, each inner ring one (thickness+gap) smaller.
function radiusFor(index: number): number {
  return props.size / 2 - strokeW.value / 2 - index * (strokeW.value + props.gap)
}

// Polar → cartesian on the ring circle. 0° = bottom, sweeping clockwise, so the
// notch is centered at the bottom: arc base angle = 90 + notch/2 .. 450 - notch/2.
function pointAt(r: number, deg: number): [number, number] {
  const rad = ((deg - 90) * Math.PI) / 180
  return [cx.value + r * Math.cos(rad), cy.value + r * Math.sin(rad)]
}

function arcPath(r: number, frac: number): string {
  const sweepTotal = Math.min(360 - props.notch, CLOSED_CAP_DEG)
  const start = 90 + props.notch / 2
  const end = start + sweepTotal * Math.min(Math.max(frac, 0), 1)
  const [x0, y0] = pointAt(r, start)
  const [x1, y1] = pointAt(r, end)
  const largeArc = end - start > 180 ? 1 : 0
  return `M ${x0} ${y0} A ${r} ${r} 0 ${largeArc} 1 ${x1} ${y1}`
}

// track sweep (full non-notch span) — same path with frac=1.
function trackPath(r: number): string {
  return arcPath(r, 1)
}

// Segmented mode: sequential sectors on the outer radius, each a fraction of the full
// sweep, laid end-to-end. Butt caps so adjacent sectors meet flush. Remainder = track.
const hasSegments = computed(() => (props.segments?.length ?? 0) > 0)
const segmentArcs = computed<{ d: string; color: string }[]>(() => {
  if (!props.segments?.length) return []
  const r = radiusFor(0)
  const sweepTotal = Math.min(360 - props.notch, CLOSED_CAP_DEG)
  const base = 90 + props.notch / 2
  const minDeg = props.minSegmentDeg ?? 0
  const arcs: { d: string; color: string }[] = []
  // Advance in degrees. A non-zero sector gets at least minDeg of arc so a lone problem pod stays
  // visible against a large ceiling; the extra is taken from the free-capacity remainder (track),
  // leaving the dominant sectors' proportions intact. Cumulative angle is clamped to the sweep.
  let cumDeg = 0
  for (const seg of props.segments) {
    const f = Math.min(Math.max(seg.frac, 0), 1)
    if (f <= 0) continue
    const arcDeg = Math.max(f * sweepTotal, minDeg)
    const a0 = base + Math.min(cumDeg, sweepTotal)
    const a1 = base + Math.min(cumDeg + arcDeg, sweepTotal)
    if (a1 > a0) {
      const [x0, y0] = pointAt(r, a0)
      const [x1, y1] = pointAt(r, a1)
      const largeArc = a1 - a0 > 180 ? 1 : 0
      arcs.push({ d: `M ${x0} ${y0} A ${r} ${r} 0 ${largeArc} 1 ${x1} ${y1}`, color: seg.color })
    }
    cumDeg += arcDeg
  }
  return arcs
})

const isClosed = computed(() => props.notch <= 0)
</script>

<template>
  <svg :width="size" :height="size" :viewBox="`0 0 ${size} ${size}`" role="img">
    <!-- Segmented mode: one ring split into status-colored sectors + track remainder -->
    <template v-if="hasSegments">
      <path
        :d="trackPath(radiusFor(0))"
        fill="none" :stroke="trackColor" :stroke-width="strokeW" stroke-linecap="butt"
      />
      <path
        v-for="(seg, i) in segmentArcs" :key="`seg-${i}`"
        :d="seg.d"
        fill="none" :stroke="seg.color" :stroke-width="strokeW" stroke-linecap="butt"
      />
    </template>
    <template v-for="(ring, i) in (hasSegments ? [] : rings)" :key="i">
      <!-- notch=0 → closed donut via <circle>; else arc <path> -->
      <template v-if="isClosed">
        <circle
          :cx="cx" :cy="cy" :r="radiusFor(i)"
          fill="none" :stroke="trackColor" :stroke-width="strokeW"
        />
        <circle
          :cx="cx" :cy="cy" :r="radiusFor(i)"
          fill="none" :stroke="ring.color" :stroke-width="strokeW"
          stroke-linecap="round"
          :stroke-dasharray="`${2 * Math.PI * radiusFor(i)}`"
          :stroke-dashoffset="`${2 * Math.PI * radiusFor(i) * (1 - Math.min(Math.max(ring.frac, 0), 1))}`"
          :transform="`rotate(-90 ${cx} ${cy})`"
        />
      </template>
      <template v-else>
        <path
          :d="trackPath(radiusFor(i))"
          fill="none" :stroke="trackColor" :stroke-width="strokeW" stroke-linecap="round"
        />
        <path
          v-if="ring.frac > 0"
          :d="arcPath(radiusFor(i), ring.frac)"
          fill="none" :stroke="ring.color" :stroke-width="strokeW" stroke-linecap="round"
        />
      </template>
    </template>

    <text
      v-if="centerText"
      :x="cx" :y="cy + CENTER_TEXT_DY"
      text-anchor="middle" dominant-baseline="middle"
      class="fill-foreground text-sm font-medium"
    >{{ centerText }}</text>
    <text
      v-if="centerSub"
      :x="cx" :y="cy + size * CENTER_SUB_DY_FACTOR"
      text-anchor="middle" dominant-baseline="middle"
      class="fill-muted-foreground text-[10px]"
    >{{ centerSub }}</text>
  </svg>
</template>
