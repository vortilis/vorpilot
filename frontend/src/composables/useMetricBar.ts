/**
 * composables/useMetricBar.ts — Shared composable for CPU/MEM metric bar cells.
 *
 * Encapsulates: parsing raw K8s quantity strings, fill % calculation,
 * 4-state color determination, overcommit detection, and text formatting.
 *
 * Used by NsMetricBarCell (after refactor) and WlMetricBarCell.
 * Namespace-specific fields (pending_*_requests) remain in NsMetricBarCell — not here.
 */
import { computed } from 'vue'
import type { Ref, ComputedRef } from 'vue'
import { parseCpuValue, parseMemValue, formatCpuSmart, formatMemHuman } from '@/lib/k8sResourceParsers'
import { getMetricBarColor, getMetricBarCssColor } from '@/lib/metricBarUtils'

type MaybeComputedRef<T> = Ref<T> | ComputedRef<T>

export function useMetricBar(
  usageRaw: MaybeComputedRef<string>,
  requestRaw: MaybeComputedRef<string>,
  metricType: MaybeComputedRef<'cpu' | 'mem'>,
) {
  const parser = computed(() =>
    metricType.value === 'cpu' ? parseCpuValue : parseMemValue
  )

  const fmt = computed(() =>
    metricType.value === 'cpu' ? formatCpuSmart : formatMemHuman
  )

  const usageNum = computed(() => parser.value(usageRaw.value))
  const requestNum = computed(() => parser.value(requestRaw.value))

  // Bar renders when requests > 0 AND usage is parseable.
  // Guards division by zero (best-effort QoS: requests = 0).
  const hasBar = computed(() =>
    requestNum.value !== null && requestNum.value > 0 && usageNum.value !== null
  )

  // Fill percent (0-100, capped at 100 for visual bar).
  // Real percent may exceed 100 (overcommit) — shown in tooltip via usageReqPct.
  const fillPercent = computed(() => {
    if (!hasBar.value) return 0
    return Math.min((usageNum.value! / requestNum.value!) * 100, 100)
  })

  const colorState = computed(() => {
    if (!hasBar.value || usageNum.value === null) return null
    return getMetricBarColor(usageNum.value, requestNum.value!)
  })

  const barColor = computed(() =>
    colorState.value ? getMetricBarCssColor(colorState.value) : 'transparent'
  )

  // Striped pattern when overcommit (usage > requests).
  const isOvercommit = computed(() =>
    hasBar.value && usageNum.value !== null && usageNum.value > requestNum.value!
  )

  const usageText = computed(() => {
    if (!usageRaw.value || usageRaw.value === '-') return ''
    return fmt.value(usageRaw.value)
  })

  const requestText = computed(() => {
    if (!requestRaw.value || requestRaw.value === '-') return ''
    return fmt.value(requestRaw.value)
  })

  // Tooltip: real percentage (may exceed 100 when usage > requests).
  const usageReqPct = computed((): string | null => {
    if (!hasBar.value) return null
    return `${((usageNum.value! / requestNum.value!) * 100).toFixed(1)}%`
  })

  return {
    hasBar,
    fillPercent,
    barColor,
    isOvercommit,
    usageText,
    requestText,
    usageReqPct,
  }
}
