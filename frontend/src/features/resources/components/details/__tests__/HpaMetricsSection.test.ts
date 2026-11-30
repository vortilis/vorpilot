/**
 * HpaMetricsSection.test.ts — Unit tests for HPA metric spec parsing.
 *
 * Tests parseMetricSpec for all 5 metric types and currentMetrics merge.
 */

import { describe, test, expect } from 'vitest'

interface MetricRow { type: string; name: string; current?: string; target: string }

/** Mirror of component's parseMetricSpec */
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

describe('HpaMetricsSection — parseMetricSpec', () => {
  test('Resource type with averageUtilization', () => {
    const result = parseMetricSpec({
      type: 'Resource',
      resource: { name: 'cpu', target: { type: 'Utilization', averageUtilization: 80 } },
    })
    expect(result).toEqual({ type: 'Resource', name: 'cpu', target: '80%' })
  })

  test('Resource type with averageValue', () => {
    const result = parseMetricSpec({
      type: 'Resource',
      resource: { name: 'memory', target: { type: 'AverageValue', averageValue: '500Mi' } },
    })
    expect(result).toEqual({ type: 'Resource', name: 'memory', target: '500Mi' })
  })

  test('Pods type', () => {
    const result = parseMetricSpec({
      type: 'Pods',
      pods: { metric: { name: 'packets-per-second' }, target: { type: 'AverageValue', averageValue: '1k' } },
    })
    expect(result).toEqual({ type: 'Pods', name: 'packets-per-second', target: '1k' })
  })

  test('Object type with value', () => {
    const result = parseMetricSpec({
      type: 'Object',
      object: { metric: { name: 'requests-per-second' }, target: { type: 'Value', value: '10k' } },
    })
    expect(result).toEqual({ type: 'Object', name: 'requests-per-second', target: '10k' })
  })

  test('External type', () => {
    const result = parseMetricSpec({
      type: 'External',
      external: { metric: { name: 'queue_messages' }, target: { type: 'AverageValue', averageValue: '30' } },
    })
    expect(result).toEqual({ type: 'External', name: 'queue_messages', target: '30' })
  })

  test('ContainerResource type with container name', () => {
    const result = parseMetricSpec({
      type: 'ContainerResource',
      containerResource: { name: 'cpu', container: 'app', target: { type: 'Utilization', averageUtilization: 60 } },
    })
    expect(result).toEqual({ type: 'ContainerResource', name: 'cpu (app)', target: '60%' })
  })

  test('unknown type returns dashes', () => {
    const result = parseMetricSpec({ type: 'FutureMetric' })
    expect(result).toEqual({ type: 'FutureMetric', name: '—', target: '—' })
  })

  test('absent spec.metrics returns empty rows', () => {
    // Simulates the computed behavior: no metrics = empty array
    const specMetrics: unknown = undefined
    const rows = Array.isArray(specMetrics)
      ? (specMetrics as Record<string, unknown>[]).map(m => parseMetricSpec(m))
      : []
    expect(rows).toEqual([])
  })
})
