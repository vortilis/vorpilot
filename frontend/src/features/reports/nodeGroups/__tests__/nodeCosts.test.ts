/**
 * nodeCosts.test.ts — a group's cost chart and summary, the cluster's total, and
 * what is said of the nodes without a price.
 */
import { describe, expect, it } from 'vitest'
import type { NodeCost, NodeGroupUsage } from '@/services/adapters/types-stats'
import { formatDollars, dollarTicks } from '@/features/resources/lib/usageHistory'
import { clusterCostText, costChart, costNotes, costSummary, pricesText, unpricedText } from '../nodeCosts'
import { enlargedCharts, groupCharts } from '../nodeGroups'

const cost = (overrides: Partial<NodeCost> = {}): NodeCost => ({ spotNodes: 0, unpriced: [], ...overrides })

function group(overrides: Partial<NodeGroupUsage> = {}): NodeGroupUsage {
  return {
    values: ['blue'], nodes: 2, nodesWithoutUsage: 0, costIncompletePoints: [], costGuessed: false, pastNodesWithoutPrice: 0,
    series: [{ metric: 'cost', values: [null, 1, 3] }], cost: cost({ perHour: 3 }), ...overrides,
  }
}

describe('formatDollars', () => {
  it('no more exact than an estimate is', () => {
    expect([0, 0.004, 0.2011, 9.99, 46.08, 999.4, 1407.6, 23_456].map(formatDollars))
      .toEqual(['$0', '<$0.01', '$0.20', '$9.99', '$46', '$999', '$1,410', '$23,500'])
  })

  it('an axis in exact steps', () => {
    expect(dollarTicks(0.22).map(t => t.text)).toEqual(['$0', '$0.05', '$0.1', '$0.15', '$0.2'])
    expect(dollarTicks(9000).at(-1)?.text).toBe('$8,000')
  })
})

describe('the cost of a group', () => {
  it('is drawn per day, with the points that lack a node paler', () => {
    const chart = costChart(group({ costIncompletePoints: [2] }))!
    expect(chart.values).toEqual([null, 24, 72])
    expect(chart.paleAt).toEqual([2])
  })

  it('reads per day at the moment, and per month by the average of the window', () => {
    // 3 $/h is 72 a day; on average 2 $/h, by 730 hours a month.
    expect(costSummary(costChart(group())!, group().cost)).toBe('≈ $72/day now · ≈ $1,460/month')
  })

  it('is the least there is when nodes without a price are left out', () => {
    const some = cost({ perHour: 3, unpriced: [{ reason: 'windows', nodes: 1 }] })
    expect(costSummary(costChart(group({ costIncompletePoints: [2] }))!, some)).toBe('at least $72/day now · at least $1,460/month')
    // The nodes without a price are gone by now.
    expect(costSummary(costChart(group({ costIncompletePoints: [1] }))!, group().cost)).toBe('≈ $72/day now · at least $1,460/month')
    expect(clusterCostText(some)).toBe('Cluster: at least $72/day now')
  })

  it('says nothing of now when no node has a price now', () => {
    for (const now of [undefined, cost({ unpriced: [{ reason: 'windows', nodes: 2 }] })]) {
      expect(costSummary(costChart(group())!, now)).toBe('≈ $1,460/month')
    }
  })

  it('comes after CPU and memory, on the page and shown large', () => {
    const both = group({ series: [{ metric: 'cost', values: [1, 1] }, { metric: 'cpu', values: [1, 2] }] })
    expect(groupCharts(both, 2).map(c => c.key)).toEqual(['cpu', 'cost'])
    expect(enlargedCharts([both], 2).at(-1)?.summary).toContain('/month')
  })

  it('has no chart without a price', () => {
    expect(costChart(group({ series: [] }))).toBeNull()
    expect(costChart(group({ series: [{ metric: 'cost', values: [null, null] }] }))).toBeNull()
  })
})

describe('what is said', () => {
  it('of the cluster', () => {
    expect(clusterCostText(cost({ perHour: 0.5 }))).toBe('Cluster: ≈ $12/day now')
    expect(clusterCostText(cost())).toBe('')
  })

  it('of the nodes without a price, and why', () => {
    expect(unpricedText(undefined)).toBe('')
    expect(unpricedText(cost())).toBe('')
    expect(unpricedText(cost({ unpriced: [{ reason: 'windows', nodes: 1 }] }))).toBe('1 node has no known price: running Windows.')
    expect(unpricedText(cost({ unpriced: [{ reason: 'windows', nodes: 2 }, { reason: 'gpu', nodes: 1 }] })))
      .toBe('3 nodes have no known price: 2 running Windows, 1 with GPUs of unknown price.')
  })

  it('of the nodes that are gone', () => {
    expect(costNotes(group())).toEqual([])
    expect(costNotes(group({ pastNodesWithoutPrice: 1, costGuessed: true, costIncompletePoints: [1] }))).toEqual([
      '1 node that is gone has no known price: none of the same size with a price is known in the pool now.',
      'Paler bars leave out the nodes without a price.',
      'Nodes that are gone are priced like similar nodes still in the group.',
    ])
    expect(costNotes(group({ pastNodesWithoutPrice: 4 }))[0]).toMatch(/^4 nodes that are gone have no known price/)
    expect(costNotes(group({ costIncompletePoints: [1], series: [] }))).toEqual([]) // no bars to speak of
  })

  it('of the prices: their day, and that spot ones move', () => {
    expect(pricesText('2026-12-17', cost({ perHour: 1 }))).toMatch(/as of .*17.*2026.*, without discounts/)
    expect(pricesText('2026-12-17', cost({ perHour: 1 }))).not.toContain('Spot')
    expect(pricesText('2026-12-17', cost({ perHour: 1, spotNodes: 1 }))).toContain('Spot prices change all the time')
  })
})
