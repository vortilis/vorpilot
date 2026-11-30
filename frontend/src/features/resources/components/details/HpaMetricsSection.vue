<template>
  <!--
    HpaMetricsSection — HPA metrics table: type/name/current/target.
    Supports Resource, Pods, Object, External, ContainerResource metric types.
    Self-hides when spec.metrics absent or status.currentMetrics absent.
  -->
  <fieldset v-if="rows.length > 0" class="section-card">
    <legend class="section-title">Metrics</legend>
    <table class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Type</th>
          <th class="detail-th">Name</th>
          <th class="detail-th">Current</th>
          <th class="detail-th">Target</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(row, i) in rows" :key="i" class="detail-row">
          <td class="detail-td text-muted-foreground">{{ row.type }}</td>
          <td class="detail-td font-mono">{{ row.name }}</td>
          <td class="detail-td font-mono">{{ row.current ?? '—' }}</td>
          <td class="detail-td font-mono text-muted-foreground">{{ row.target }}</td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * HpaMetricsSection — renders spec.metrics merged with status.currentMetrics.
 * Registered via 'hpa-metrics' SectionType.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

const props = defineProps<{ resource: ParsedResource }>()

interface MetricRow { type: string; name: string; current?: string; target: string }

/** Extract name + target from HPA metric spec per type */
function parseMetricSpec(m: Record<string, unknown>): Omit<MetricRow, 'current'> {
  const type = (m.type as string) ?? 'Unknown'
  switch (type) {
    case 'Resource': {
      const r = m.resource as Record<string, unknown> | undefined
      const name = (r?.name as string) ?? '—'
      const target = r?.target as Record<string, unknown> | undefined
      const avg = target?.averageUtilization as number | undefined
      const avgVal = target?.averageValue as string | undefined
      const val = target?.value as string | undefined
      const targetStr = avg != null ? `${avg}%` : avgVal ?? val ?? '—'
      return { type, name, target: targetStr }
    }
    case 'Pods': {
      const p = m.pods as Record<string, unknown> | undefined
      const metric = p?.metric as Record<string, unknown> | undefined
      const name = (metric?.name as string) ?? '—'
      const target = p?.target as Record<string, unknown> | undefined
      return { type, name, target: (target?.averageValue as string) ?? '—' }
    }
    case 'Object': {
      const o = m.object as Record<string, unknown> | undefined
      const metric = o?.metric as Record<string, unknown> | undefined
      const name = (metric?.name as string) ?? '—'
      const target = o?.target as Record<string, unknown> | undefined
      return { type, name, target: (target?.value as string) ?? (target?.averageValue as string) ?? '—' }
    }
    case 'External': {
      const e = m.external as Record<string, unknown> | undefined
      const metric = e?.metric as Record<string, unknown> | undefined
      const name = (metric?.name as string) ?? '—'
      const target = e?.target as Record<string, unknown> | undefined
      return { type, name, target: (target?.value as string) ?? (target?.averageValue as string) ?? '—' }
    }
    case 'ContainerResource': {
      const cr = m.containerResource as Record<string, unknown> | undefined
      const name = (cr?.name as string) ?? '—'
      const container = (cr?.container as string) ?? ''
      const target = cr?.target as Record<string, unknown> | undefined
      const avg = target?.averageUtilization as number | undefined
      const avgVal = target?.averageValue as string | undefined
      const targetStr = avg != null ? `${avg}%` : avgVal ?? '—'
      return { type, name: container ? `${name} (${container})` : name, target: targetStr }
    }
    default:
      return { type, name: '—', target: '—' }
  }
}

const rows = computed<MetricRow[]>(() => {
  const specMetrics = (props.resource.spec as Record<string, unknown> | undefined)?.metrics
  if (!Array.isArray(specMetrics)) return []
  const currentMetrics = (props.resource.status as Record<string, unknown> | undefined)?.currentMetrics as Record<string, unknown>[] | undefined
  return specMetrics.map((m, i) => {
    const parsed = parseMetricSpec(m as Record<string, unknown>)
    // Merge current value from status.currentMetrics by index correlation
    const cm = currentMetrics?.[i] as Record<string, unknown> | undefined
    let current: string | undefined
    if (cm) {
      // K8s uses camelCase field keys (e.g. "containerResource", not "containerresource")
      const TYPE_TO_FIELD: Record<string, string> = {
        Resource: 'resource', Pods: 'pods', Object: 'object',
        External: 'external', ContainerResource: 'containerResource',
      }
      const cmType = cm[TYPE_TO_FIELD[parsed.type] ?? parsed.type.toLowerCase()] as Record<string, unknown> | undefined
      const cmCurrent = cmType?.current as Record<string, unknown> | undefined
      current = (cmCurrent?.averageUtilization as number | undefined) != null
        ? `${cmCurrent!.averageUtilization}%`
        : (cmCurrent?.averageValue as string) ?? (cmCurrent?.value as string) ?? undefined
    }
    return { ...parsed, current }
  })
})
</script>
