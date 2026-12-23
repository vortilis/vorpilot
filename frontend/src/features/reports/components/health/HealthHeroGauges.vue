<!--
  HealthHeroGauges — the 4 triple-ring hero gauges (Nodes / Pods / CPU / RAM)
  for the Cluster Dashboard top bar. Assembles RingSpec[] inline from ringMath leaves
  (the view model stays in the component) and renders them via NestedRingGauge.
  Owns center/caption/legend/tooltip markup and the degraded / empty render.
  Colors are theme tokens only; CPU/RAM delegate to resourceRingColor, which
  reuses the shared metricBarUtils.getNodeBarColor 4-state logic.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { formatCpuCores, formatMemHuman } from '@/lib/k8sResourceParsers'
import NestedRingGauge from './NestedRingGauge.vue'
import { ringFraction, countRingColor, resourceRingColor, type RingSpec } from '../../lib/ringMath'
import type { NodeSummary, PodSummary, ResourceUsage } from '../../lib/healthTypes'

interface Props {
  nodeSummary: NodeSummary
  podSummary: PodSummary
  cpuTotal: ResourceUsage
  ramTotal: ResourceUsage
}
const props = defineProps<Props>()

const HERO_SIZE = 150
const HERO_NOTCH = 135
// Min arc for a non-zero pod-status sector — a lone crashloop among hundreds of pods would
// otherwise be a sub-degree, invisible sliver. Eats into the free-capacity remainder only.
const PODS_MIN_SEGMENT_DEG = 8

// Tooltip breakdown row (per-gauge hover detail).
interface TooltipRow { label: string; value: string }

const NO_SEGMENTS: RingSpec[] = []

// — Nodes gauge: ready/total count ring —
const nodesGauge = computed(() => {
  const ready = props.nodeSummary.ready
  const total = props.nodeSummary.total
  const notReady = total - ready
  const rings: RingSpec[] = [
    { frac: ringFraction(ready, total), color: countRingColor(notReady, total) },
  ]
  const tooltip: TooltipRow[] = [
    { label: 'Ready', value: `${ready}` },
    ...(notReady > 0 ? [{ label: 'Not ready', value: `${notReady}` }] : []),
    { label: 'Total', value: `${total}` },
  ]
  return { rings, segments: NO_SEGMENTS, minSegmentDeg: 0, centerText: total > 0 ? `${ready}/${total}` : '—', centerSub: 'Nodes', degraded: total === 0, tooltip }
})

// — Pods gauge: ONE ring split into status-colored sectors (healthy / crashloop / failed /
// pending), each a fraction of the cluster pod ceiling (Σ Node.Status.Capacity["pods"]). The
// unfilled remainder is the free pod-slot capacity (headroom), so the ring is NOT "99% of the
// current count" but the true fill vs the limit. Center = "{current}/{ceiling}" (mirrors Nodes);
// exact per-phase counts live in the tooltip so it reconciles with the Workloads pods table.
// Ceiling unknown (nodes not reported) → fall back to the current count (no NaN, no empty).
const podsGauge = computed(() => {
  const s = props.podSummary
  const crash = s.crashLooping.length
  const current = s.running + s.pending + s.failed
  const healthy = Math.max(0, s.running - crash)
  const ceiling = s.podsCapacity && s.podsCapacity > 0 ? s.podsCapacity : current
  const segments: RingSpec[] = [
    { frac: ringFraction(healthy, ceiling), color: 'var(--status-success)' },
    { frac: ringFraction(crash, ceiling), color: 'var(--status-error)' },
    { frac: ringFraction(s.failed, ceiling), color: 'var(--status-error)' },
    { frac: ringFraction(s.pending, ceiling), color: 'var(--status-warning)' },
  ]
  const tooltip: TooltipRow[] = [
    { label: 'Healthy', value: `${healthy}` },
    ...(crash > 0 ? [{ label: 'CrashLoop', value: `${crash}` }] : []),
    ...(s.pending > 0 ? [{ label: 'Pending', value: `${s.pending}` }] : []),
    ...(s.failed > 0 ? [{ label: 'Failed', value: `${s.failed}` }] : []),
    { label: 'Running', value: `${current}` },
    ...(s.podsCapacity && s.podsCapacity > 0 ? [{ label: 'Capacity', value: `${s.podsCapacity}` }] : []),
  ]
  return {
    rings: NO_SEGMENTS,
    segments,
    minSegmentDeg: PODS_MIN_SEGMENT_DEG,
    centerText: current > 0 ? `${current}/${ceiling}` : '—',
    centerSub: 'Pods',
    degraded: current === 0,
    tooltip,
  }
})

// — Resource gauge recipe (CPU + RAM share it) — usage + request rings, color parity —
function resourceGauge(u: ResourceUsage, label: string, fmt: (v: number) => string) {
  const degraded = u.capacity <= 0
  const rings: RingSpec[] = [
    { frac: ringFraction(u.usage, u.capacity), color: resourceRingColor(u) },
    { frac: ringFraction(u.requests, u.capacity), color: 'var(--muted-foreground)' },
  ]
  const tooltip: TooltipRow[] = degraded ? [] : [
    { label: 'Usage', value: `${fmt(u.usage)} (${Math.round(u.usagePercent)}%)` },
    { label: 'Requests', value: fmt(u.requests) },
    { label: 'Capacity', value: fmt(u.capacity) },
  ]
  return {
    rings,
    segments: NO_SEGMENTS,
    minSegmentDeg: 0,
    centerText: degraded ? '—' : `${Math.round(u.usagePercent)}%`,
    centerSub: label,
    degraded,
    tooltip,
  }
}
const cpuGauge = computed(() =>
  resourceGauge(props.cpuTotal, 'CPU', (v) => formatCpuCores(`${Math.round(v / 1_000_000)}m`)),
)
const ramGauge = computed(() =>
  resourceGauge(props.ramTotal, 'RAM', (v) => formatMemHuman(`${Math.round(v / 1024)}Ki`)),
)

// One homogeneous list drives the template (all four share {rings,segments,centerText,centerSub,degraded,tooltip};
// Pods uses segments, the others use concentric rings).
const gauges = computed(() => [nodesGauge.value, podsGauge.value, cpuGauge.value, ramGauge.value])

// Legend entries (theme tokens only)
const legend = [
  { label: 'Healthy', color: 'var(--status-success)' },
  { label: 'Warning', color: 'var(--status-warning)' },
  { label: 'Critical', color: 'var(--status-error)' },
  { label: 'Requests', color: 'var(--muted-foreground)' },
]
</script>

<template>
  <div class="flex items-center gap-6 flex-wrap">
    <!-- one cell per gauge; each carries a hover tooltip with the full breakdown -->
    <Tooltip v-for="g in gauges" :key="g.centerSub" :delay-duration="500" :disabled="g.degraded || g.tooltip.length === 0">
      <TooltipTrigger as-child>
        <div class="shrink-0">
          <NestedRingGauge
            :rings="g.degraded ? [{ frac: 0, color: 'var(--muted-foreground)' }] : g.rings"
            :segments="g.degraded ? undefined : g.segments"
            :min-segment-deg="g.minSegmentDeg"
            :size="HERO_SIZE" :notch="HERO_NOTCH"
            :center-text="g.centerText" :center-sub="g.centerSub"
          />
        </div>
      </TooltipTrigger>
      <TooltipContent side="top" :side-offset="4" class="text-xs space-y-1">
        <p v-for="row in g.tooltip" :key="row.label">
          <span class="text-muted-foreground">{{ row.label }}:</span>
          <span class="ml-1 font-mono">{{ row.value }}</span>
        </p>
      </TooltipContent>
    </Tooltip>

    <!-- Hero legend strip -->
    <div class="flex items-center gap-3 text-[10px] text-muted-foreground">
      <span v-for="l in legend" :key="l.label" class="flex items-center gap-1">
        <span class="size-2 rounded-full shrink-0" :style="{ backgroundColor: l.color }" />
        {{ l.label }}
      </span>
    </div>
  </div>
</template>
