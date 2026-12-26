/**
 * grpcWeb-stats-node-groups.test.ts — ListNodeGroupLabels and GetNodeGroupUsage
 * over gRPC-Web: the request, and the answers mapped to the Wails shape.
 */
import { describe, expect, test, vi } from 'vitest'
import { create } from '@bufbuild/protobuf'
import { getNodeGroupUsage, listNodeGroupLabels } from '../grpcWeb-stats'
import {
  GetNodeGroupUsageResponseSchema, ListNodeGroupLabelsResponseSchema, NodePriceGap, UsageMetric, UsageRequestsSource, UsageSource, UsageWindow,
} from '@/gen/scout/v1/stats_pb.js'

type StatsClient = Parameters<typeof getNodeGroupUsage>[0]

describe('node groups', () => {
  test('the labels', async () => {
    const client = {
      listNodeGroupLabels: vi.fn().mockResolvedValue(create(ListNodeGroupLabelsResponseSchema, {
        source: UsageSource.STORE, nodeStateMetrics: true, labels: [{ key: 'zone', groups: 2, inMetrics: true }],
      })),
    }
    expect(await listNodeGroupLabels(client as unknown as StatsClient, 'c1')).toEqual({
      source: 'store', reason: '', nodeStateMetrics: true, labels: [{ key: 'zone', groups: 2, inMetrics: true }], tooLarge: false,
    })
  })

  test('the usage: gaps as null, times in ms', async () => {
    const client = {
      getNodeGroupUsage: vi.fn().mockResolvedValue(create(GetNodeGroupUsageResponseSchema, {
        source: UsageSource.STORE, start: { seconds: 1000n, nanos: 0 }, stepSeconds: 30n, points: 2, nodeStateMetrics: true,
        labelsSince: { seconds: 1030n, nanos: 0 }, requestsSource: UsageRequestsSource.HISTORY, groupsTotal: 1,
        labelsPending: true,
        groups: [{ values: ['blue', ''], nodes: 2, nodesWithoutUsage: 1, series: [{ metric: UsageMetric.CPU_ALLOCATABLE, values: [0, 8], gaps: [0] }] }],
      })),
    }
    const signal = new AbortController().signal
    const result = await getNodeGroupUsage(client as unknown as StatsClient, { clusterId: 'c1', labelKeys: ['pool', 'zone'], window: '7d' }, signal)
    expect(client.getNodeGroupUsage).toHaveBeenCalledWith({ clusterId: 'c1', labelKeys: ['pool', 'zone'], window: UsageWindow.WEEK }, { signal })
    expect(result).toEqual({
      source: 'store', reason: '', missingLabels: [], nodeStateMetrics: true, startMs: 1_000_000, stepSeconds: 30, points: 2,
      groups: [{
        values: ['blue', ''], nodes: 2, nodesWithoutUsage: 1, series: [{ metric: 'cpu_allocatable', values: [null, 8] }],
        cost: undefined, costIncompletePoints: [], costGuessed: false, pastNodesWithoutPrice: 0,
      }],
      groupsTotal: 1, labelsSinceMs: 1_030_000, labelsPending: true, requestsSource: 'history', partial: false, tooLarge: false,
      clusterCost: undefined, pricesAsOf: '',
    })
  })

  test('the cost: an unknown one stays unknown, a new reason is still a node without a price', async () => {
    const client = {
      getNodeGroupUsage: vi.fn().mockResolvedValue(create(GetNodeGroupUsageResponseSchema, {
        source: UsageSource.STORE, pricesAsOf: '2026-12-17',
        clusterCost: { perHour: 1.5, spotNodes: 2, unpriced: [{ reason: NodePriceGap.BILLED_BY_POD, nodes: 3 }] },
        groups: [{
          values: ['blue'], cost: { unpriced: [{ reason: 99 as NodePriceGap, nodes: 1 }] }, costIncompletePoints: [4], costGuessed: true,
          pastNodesWithoutPrice: 5, series: [{ metric: UsageMetric.COST, values: [1.5] }],
        }],
      })),
    }
    const result = await getNodeGroupUsage(client as unknown as StatsClient, { clusterId: 'c1', labelKeys: ['pool'], window: '1h' })
    expect(result.pricesAsOf).toBe('2026-12-17')
    expect(result.clusterCost).toEqual({ perHour: 1.5, spotNodes: 2, unpriced: [{ reason: 'billed_by_pod', nodes: 3 }] })
    expect(result.groups[0]).toMatchObject({
      cost: { perHour: undefined, unpriced: [{ reason: 'unknown_type', nodes: 1 }] }, costIncompletePoints: [4], costGuessed: true,
      pastNodesWithoutPrice: 5, series: [{ metric: 'cost', values: [1.5] }],
    })
  })
})
