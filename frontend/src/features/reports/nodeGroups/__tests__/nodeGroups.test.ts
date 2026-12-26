/**
 * nodeGroups.test.ts — the order labels are offered in, the choice in a link, a
 * group's name, charts and summary, and the settings a user is told to add.
 */
import { describe, expect, it } from 'vitest'
import type { NodeGroupLabel, NodeGroupUsage, NodeGroupUsageResponse } from '@/services/adapters/types-stats'
import {
  DEFAULT_WINDOW, allowlistFlag, allowlistValues, chartSummary, groupCharts, groupTitle, initialKeys, keysFromQuery, labelsSince,
  noStoreText, nodesText, sortLabels, windowFromQuery,
} from '../nodeGroups'

const label = (key: string, inMetrics = false, groups = 2): NodeGroupLabel => ({ key, inMetrics, groups })

function group(overrides: Partial<NodeGroupUsage> = {}): NodeGroupUsage {
  return {
    values: ['blue'], nodes: 2, nodesWithoutUsage: 0, costIncompletePoints: [], costGuessed: false, pastNodesWithoutPrice: 0,
    series: [
      { metric: 'cpu', values: [1, 2] },
      { metric: 'cpu_allocatable', values: [8, 8] },
      { metric: 'cpu_requests', values: [4, 5] },
    ],
    ...overrides,
  }
}

describe('the labels offered', () => {
  it('the ones in the metrics first, node pools before others, then by name', () => {
    const sorted = sortLabels([
      label('zone'), label('arch', true), label('karpenter.sh/nodepool'), label('cloud.google.com/gke-nodepool', true), label('app'),
    ])
    expect(sorted.map(l => l.key)).toEqual(['cloud.google.com/gke-nodepool', 'arch', 'karpenter.sh/nodepool', 'app', 'zone'])
  })

  it('starts from the choice without the labels no node has: they could not be unticked', () => {
    const labels = [label('workerPool'), label('zone', true)]
    expect(initialKeys(['zone', 'gone'], labels)).toEqual(['zone'])
    // Nothing is suggested instead.
    expect(initialKeys(['gone'], labels)).toEqual([])
  })
})

describe('the link', () => {
  it('carries up to three distinct labels', () => {
    expect(keysFromQuery('cloud.google.com/gke-nodepool,zone')).toEqual(['cloud.google.com/gke-nodepool', 'zone'])
    expect(keysFromQuery('a,a, ,b,c,d')).toEqual(['a', 'b', 'c'])
    expect(keysFromQuery(undefined)).toEqual([])
    expect(keysFromQuery(['a'])).toEqual([])
  })

  it('an unknown window is the default one', () => {
    expect(windowFromQuery('7d')).toBe('7d')
    expect(windowFromQuery('30d')).toBe(DEFAULT_WINDOW)
  })
})

describe('a group', () => {
  it('is named by its values', () => {
    expect(groupTitle(group({ values: ['blue', 'z1'] }))).toBe('blue · z1')
    expect(groupTitle(group({ values: ['', 'z1'] }))).toBe('not set · z1')
  })

  it('says how many nodes it has, and which of them count as allocatable only', () => {
    expect(nodesText(group({ nodes: 0 }))).toBe('no nodes now')
    expect(nodesText(group({ nodes: 1 }))).toBe('1 node')
    expect(nodesText(group({ nodes: 5, nodesWithoutUsage: 2 }))).toBe('5 nodes, 2 without usage data')
  })

  it('charts usage against allocatable and requests, and only what there is', () => {
    const charts = groupCharts(group(), 2)
    expect(charts.map(c => c.key)).toEqual(['cpu'])
    expect(charts[0].values).toEqual([1, 2])
    expect(charts[0].references.map(r => r.label)).toEqual(['Allocatable', 'Requests'])
    expect(groupCharts(group({ series: [] }), 2)).toEqual([])
  })

  it('without usage still shows allocatable', () => {
    const [chart] = groupCharts(group({ series: [{ metric: 'memory_allocatable', values: [null, 1024] }] }), 2)
    expect(chart.key).toBe('memory')
    expect(chart.values).toEqual([null, null])
    expect(chartSummary(chart, 1)).toBe('1.0 KiB allocatable')
  })

  it('sums up as now, used and requested', () => {
    const [chart] = groupCharts(group(), 2)
    expect(chartSummary(chart, 2)).toBe('now 2 of 8 cores · 25% used · 63% requested')
    const [small] = groupCharts(group({ series: [{ metric: 'cpu', values: [0.2, 0.2] }, { metric: 'cpu_allocatable', values: [8, 8] }] }), 2)
    expect(chartSummary(small, 2)).toBe('now 200m of 8 cores · 3% used')
    expect(chartSummary(chart, 0)).toBe('peak 2 cores')
    const [bare] = groupCharts(group({ series: [{ metric: 'cpu', values: [1, 2] }, { metric: 'cpu_requests', values: [1, 3] }] }), 2)
    expect(chartSummary(bare, 2)).toBe('now 2 cores · 3 cores requested')
  })
})

describe('what is said', () => {
  const usage = (labelsSinceMs?: number) => ({ startMs: 0, stepSeconds: 60, points: 120, labelsSinceMs }) as NodeGroupUsageResponse

  it('that the labels are new, unless it is a scrape gap at the start', () => {
    expect(labelsSince(usage())).toBeNull()
    expect(labelsSince(usage(120_000))).toBeNull()
    expect(labelsSince(usage(3_600_000))).toBe(3_600_000)
  })

  it('the settings with every missing label', () => {
    expect(allowlistFlag(['a/pool', 'zone'])).toBe('--metric-labels-allowlist=nodes=[a/pool,zone]')
    expect(allowlistValues(['a/pool'])).toBe('kube-state-metrics:\n  metricLabelsAllowlist:\n    - nodes=[a/pool]\n')
  })

  it('why there is no store', () => {
    expect(noStoreText('not_found')).toContain('Prometheus or VictoriaMetrics')
    expect(noStoreText('forbidden')).toContain('not allowed')
    expect(noStoreText('unavailable')).toContain('did not answer')
  })
})
