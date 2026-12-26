/**
 * nodeGroups.ts — pure helpers of the Node groups tab: the labels offered to
 * group by and in what order, the choice in the link, how a group is named, the
 * charts it makes, and what to tell a user whose metrics lack the labels.
 */
import type {
  NodeGroupLabel, NodeGroupUsage, NodeGroupUsageResponse, UsageMetric, UsageWindow,
} from '@/services/adapters/types-stats'
import type { SparklineReference } from '@/components/charts/sparklineGeometry'
import {
  USAGE_WINDOWS, byteTicks, coreTicks, firstValueIndex, formatBytesValue, formatCores, summarize,
  type ChartSpec, type EnlargedChart,
} from '@/features/resources/lib/usageHistory'
import { COST_CHART, costChart, costSummary } from './nodeCosts'

/** Scout's limit (GetNodeGroupUsage). */
export const MAX_GROUP_LABELS = 3

export const DEFAULT_WINDOW: UsageWindow = '24h'

/** The order labels are offered in: the ones in the metrics, of them those that name a pool, then by name. */
export function sortLabels(labels: NodeGroupLabel[]): NodeGroupLabel[] {
  const rank = (l: NodeGroupLabel) => (l.inMetrics ? 0 : 2) + (/pool/i.test(l.key) ? 0 : 1)
  return [...labels].sort((a, b) => rank(a) - rank(b) || a.key.localeCompare(b.key))
}

/** Label keys never hold a comma: the link carries them as one value. */
export function keysFromQuery(value: unknown): string[] {
  if (typeof value !== 'string') return []
  return [...new Set(value.split(',').map(k => k.trim()).filter(Boolean))].slice(0, MAX_GROUP_LABELS)
}

export function keysToQuery(keys: string[]): string {
  return keys.join(',')
}

export function windowFromQuery(value: unknown): UsageWindow {
  return USAGE_WINDOWS.includes(value as UsageWindow) ? value as UsageWindow : DEFAULT_WINDOW
}

/** "blue · europe-west6-a"; a node without the label (or with an empty one) reads "not set". */
export function groupTitle(group: NodeGroupUsage): string {
  return group.values.map(value => value || 'not set').join(' · ')
}

function count(nodes: number): string {
  return `${nodes} ${nodes === 1 ? 'node' : 'nodes'}`
}

/** "3 nodes", and how many of them count as allocatable only. */
export function nodesText(group: NodeGroupUsage): string {
  if (group.nodes === 0) return 'no nodes now'
  return group.nodesWithoutUsage > 0
    ? `${count(group.nodes)}, ${group.nodesWithoutUsage} without usage data`
    : count(group.nodes)
}

/**
 * What the picker ticks at first: the current choice, without the labels no
 * node has any more — they are not in the list, so could not be unticked.
 */
export function initialKeys(chosen: string[], labels: NodeGroupLabel[]): string[] {
  return chosen.filter(key => labels.some(label => label.key === key))
}

const RESOURCES = [
  { key: 'cpu', title: 'CPU', color: 'var(--chart-1)', format: formatCores, ticks: coreTicks },
  { key: 'memory', title: 'Memory', color: 'var(--chart-2)', format: formatBytesValue, ticks: byteTicks },
] as const

/** The CPU and memory of a group — usage as bars, allocatable and requests as lines over them — and its cost. */
export function groupCharts(group: NodeGroupUsage, points: number): ChartSpec[] {
  const values = (metric: UsageMetric) => {
    const series = group.series.find(s => s.metric === metric)?.values
    return series && firstValueIndex(series) >= 0 ? series : undefined
  }
  const charts: ChartSpec[] = []
  for (const { key, ...resource } of RESOURCES) {
    const used = values(key)
    const allocatable = values(`${key}_allocatable`)
    const requests = values(`${key}_requests`)
    if (!used && !allocatable && !requests) continue
    const references: SparklineReference[] = []
    if (allocatable) references.push({ label: 'Allocatable', tone: 'capacity', values: allocatable })
    if (requests) references.push({ label: 'Requests', tone: 'request', values: requests })
    charts.push({
      key, ...resource, references, markers: [], values: used ?? Array<number | null>(points).fill(null),
    })
  }
  const cost = costChart(group)
  return cost ? [...charts, cost] : charts
}

/** The line beside a chart's name. */
export function groupChartSummary(chart: ChartSpec, group: NodeGroupUsage): string {
  return chart.key === COST_CHART ? costSummary(chart, group.cost) : chartSummary(chart, group.nodes)
}

/** Names a group among the others, in lists and for its charts shown large. */
export function groupId(group: NodeGroupUsage): string {
  return group.values.join('\u0000')
}

export function enlargedId(group: NodeGroupUsage, chartKey: string): string {
  return `${groupId(group)}\u0000${chartKey}`
}

/** Every chart of the tab in the order of the page, to be shown large. */
export function enlargedCharts(groups: NodeGroupUsage[], points: number): EnlargedChart[] {
  return groups.flatMap(group => groupCharts(group, points).map(chart => ({
    id: enlargedId(group, chart.key), chart, subject: groupTitle(group), summary: groupChartSummary(chart, group),
  })))
}

/** "3.2 of 8 cores": a unit both share is said once. */
function ofTotal(value: string, total: string): string {
  const [amount, unit] = value.split(' ')
  return `${unit && total.endsWith(` ${unit}`) ? amount : value} of ${total}`
}

/**
 * "now 3.2 of 8 cores · 40% used · 62% requested"; for a group with no nodes
 * any more, its peak.
 */
export function chartSummary(chart: ChartSpec, nodes: number): string {
  const { last, peak } = summarize(chart.values)
  if (nodes === 0) return peak === null ? '' : `peak ${chart.format(peak)}`
  const lastOf = (label: string) => summarize(chart.references.find(r => r.label === label)?.values ?? []).last
  const allocatable = lastOf('Allocatable')
  const requests = lastOf('Requests')
  const share = (value: number) => `${Math.round((value / (allocatable as number)) * 100)}%`
  const parts: string[] = []
  if (last !== null) parts.push(`now ${allocatable ? ofTotal(chart.format(last), chart.format(allocatable)) : chart.format(last)}`)
  else if (allocatable) parts.push(`${chart.format(allocatable)} allocatable`)
  if (allocatable && last !== null) parts.push(`${share(last)} used`)
  if (requests !== null) parts.push(allocatable ? `${share(requests)} requested` : `${chart.format(requests)} requested`)
  return parts.join(' · ')
}

/** When the labels reached the metrics well inside the window; a point or two at its start is a scrape gap. */
export function labelsSince(usage: NodeGroupUsageResponse): number | null {
  if (usage.labelsSinceMs === undefined) return null
  const late = usage.labelsSinceMs - usage.startMs
  return late >= Math.max(3, usage.points / 20) * usage.stepSeconds * 1000 ? usage.labelsSinceMs : null
}

/** A group that is there, but only by its labels. */
export const NO_USAGE_TEXT = 'The metrics store has no CPU or memory data for these nodes.'

/** A failed call being repeated: the cluster, its permissions or its store may be behind it. */
export const RETRYING_TEXT = 'No answer about the nodes yet. VorPilot keeps trying.'

/** When the first point with labels that have just reached the metrics comes: one step after the window. */
export function firstPointMs(usage: NodeGroupUsageResponse): number {
  return usage.startMs + usage.points * usage.stepSeconds * 1000
}

/** Why there is no store to read, by Scout's reason code. */
export function noStoreText(reason: string): string {
  switch (reason) {
    case 'disabled':
      return 'Node groups are read from the cluster\'s metrics store, and reading metrics stores is turned off here.'
    case 'forbidden':
      return 'The cluster has a metrics store, but VorPilot is not allowed to reach it.'
    case 'not_found':
      return 'No metrics store was found in the cluster. Node groups need Prometheus or VictoriaMetrics running in it.'
    default:
      return 'The cluster\'s metrics store did not answer. VorPilot keeps trying.'
  }
}

/** kube-state-metrics' flag that exports the labels. */
export function allowlistFlag(keys: string[]): string {
  return `--metric-labels-allowlist=nodes=[${keys.join(',')}]`
}

/** The same in the values of the kube-prometheus-stack chart. */
export function allowlistValues(keys: string[]): string {
  return `kube-state-metrics:\n  metricLabelsAllowlist:\n    - nodes=[${keys.join(',')}]\n`
}
