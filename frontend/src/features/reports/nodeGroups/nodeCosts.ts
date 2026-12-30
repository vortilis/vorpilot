/**
 * nodeCosts.ts — the estimated cost of nodes on the Node groups tab: a group's
 * chart and its summary, the cluster's total, and what is said of the nodes
 * without a price. Scout prices the nodes per hour; here a cost reads per day at
 * the moment, and per month by the window's average.
 */
import type { NodeCost, NodeGroupUsage, NodePriceGap } from '@/services/adapters/types-stats'
import { dollarTicks, formatDollars, type ChartSpec } from '@/features/resources/lib/usageHistory'

const HOURS_A_DAY = 24
/** A twelfth of a year. */
const DAYS_A_MONTH = 730 / HOURS_A_DAY

export const COST_CHART = 'cost'

/** The cost over the window, USD per day at each point; none when no node of the group had a price. */
export function costChart(group: NodeGroupUsage): ChartSpec | null {
  const perHour = group.series.find(s => s.metric === 'cost')?.values
  if (!perHour?.some(v => v !== null)) return null
  return {
    key: COST_CHART, title: 'Estimated cost per day', color: 'var(--chart-3)',
    values: perHour.map(v => (v === null ? null : v * HOURS_A_DAY)),
    format: formatDollars, ticks: dollarTicks, references: [], markers: [],
    barsLabel: 'Estimated cost per day', paleAt: group.costIncompletePoints, paleLabel: 'Without the nodes of unknown price',
  }
}

/**
 * "≈ $46/day now · ≈ $1,410/month", the month by the window's average; "at
 * least" where nodes without a price are left out. Without the first part when
 * the group has no nodes, or none with a price, now: the chart's last bar may be
 * days old.
 */
export function costSummary(chart: ChartSpec, cost: NodeCost | undefined): string {
  const known = chart.values.filter(v => v !== null)
  const average = known.reduce((sum, v) => sum + v, 0) / known.length
  const month = `${about(!chart.paleAt?.length)} ${formatDollars(average * DAYS_A_MONTH)}/month`
  return cost?.perHour === undefined ? month : `${perDayNow(cost, cost.perHour)} · ${month}`
}

function about(whole: boolean): string {
  return whole ? '≈' : 'at least'
}

function perDayNow(cost: NodeCost, perHour: number): string {
  return `${about(cost.unpriced.length === 0)} ${formatDollars(perHour * HOURS_A_DAY)}/day now`
}

/** "Cluster: ≈ $310/day now"; '' when no node has a price. */
export function clusterCostText(cost: NodeCost): string {
  return cost.perHour === undefined ? '' : `Cluster: ${perDayNow(cost, cost.perHour)}`
}

const GAPS: Record<NodePriceGap, string> = {
  unknown_type: 'of a machine type not in the price list',
  windows: 'running Windows',
  billed_by_pod: 'billed by pod, not by node (GKE Autopilot, Fargate, virtual nodes)',
  local_zone: 'in an AWS Local or Wavelength Zone',
  spot: 'spot, with no known spot price',
  gpu: 'with GPUs of unknown price',
}

function nodes(count: number, verb: [string, string]): string {
  return count === 1 ? `1 node ${verb[0]}` : `${count} nodes ${verb[1]}`
}

/** "3 nodes have no known price: 2 running Windows, 1 with GPUs of unknown price."; '' when all have one. */
export function unpricedText(cost: NodeCost | undefined): string {
  const unpriced = cost?.unpriced ?? []
  const total = unpriced.reduce((sum, gap) => sum + gap.nodes, 0)
  if (total === 0) return ''
  const reasons = unpriced.length === 1 ? GAPS[unpriced[0].reason] : unpriced.map(gap => `${gap.nodes} ${GAPS[gap.reason]}`).join(', ')
  return `${nodes(total, ['has', 'have'])} no known price: ${reasons}.`
}

/** What a group's cost leaves out or guesses. */
export function costNotes(group: NodeGroupUsage): string[] {
  const gone = group.pastNodesWithoutPrice
  return [
    unpricedText(group.cost),
    gone > 0 && `${nodes(gone, ['that is gone has', 'that are gone have'])} no known price: none of the same size with a price is known in the pool now.`,
    group.costIncompletePoints.length > 0 && costChart(group) && 'Paler bars leave out the nodes without a price.',
    group.costGuessed && 'Nodes that are gone are priced like similar nodes still in the group.',
  ].filter((note): note is string => !!note)
}

/** What the prices are, under the cluster's total. */
export function pricesText(pricesAsOf: string, cost: NodeCost): string {
  const [year, month, day] = pricesAsOf.split('-').map(Number)
  const date = new Date(year, month - 1, day).toLocaleDateString('en-US', { year: 'numeric', month: 'long', day: 'numeric' })
  const estimate = `Estimate: public prices as of ${date}, without discounts, management fees, disks, network and control plane. `
    + 'The cost per month is by the average of the chosen window.'
  return cost.spotNodes > 0 ? `${estimate} Spot prices change all the time: the real cost may differ a lot.` : estimate
}
