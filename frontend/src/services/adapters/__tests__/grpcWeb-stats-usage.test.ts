/**
 * grpcWeb-stats-usage.test.ts — mapping of the proto GetClusterUsageResponse:
 * enums to strings, bigints to numbers, uncovered pairs undefined.
 */
import { describe, test, expect, vi } from 'vitest'
import { create } from '@bufbuild/protobuf'
import { getClusterUsage } from '../grpcWeb-stats'
import {
  GetClusterUsageResponseSchema,
  UsageFamily,
  UsageSource,
} from '@/gen/scout/v1/stats_pb.js'

type StatsClient = Parameters<typeof getClusterUsage>[0]

describe('getClusterUsage', () => {
  test('maps a store answer', async () => {
    const resp = create(GetClusterUsageResponseSchema, {
      source: UsageSource.STORE,
      store: { kind: 'victoriametrics', namespace: 'monitoring', service: 'vmsingle' },
      cpuMemoryFamily: UsageFamily.CADVISOR,
      nodes: [{ name: 'node-a', cpuUsageNanoCores: 450_000_000n, memoryUsageBytes: 4_000_000_000n }],
      pvcFamilyPresent: true,
      pvcs: [{ namespace: 'team-a', name: 'db', usedBytes: 1n, capacityBytes: 2n }],
    })
    const client = { getClusterUsage: vi.fn().mockResolvedValue(resp) }
    const result = await getClusterUsage(client as unknown as StatsClient, 'c1')
    expect(client.getClusterUsage).toHaveBeenCalledWith({ clusterId: 'c1' })
    expect(result).toEqual({
      source: 'store',
      reason: '',
      store: { kind: 'victoriametrics', namespace: 'monitoring', service: 'vmsingle' },
      nodesHidden: false,
      cpuMemoryFamily: 'cadvisor',
      nodes: [{ name: 'node-a', cpuNanoCores: 450_000_000, memoryBytes: 4_000_000_000, fsUsedBytes: undefined, fsCapacityBytes: undefined }],
      pvcFamilyPresent: true,
      pvcsHidden: false,
      pvcs: [{ namespace: 'team-a', name: 'db', usedBytes: 1, capacityBytes: 2 }],
    })
  })

  test('maps none and detecting', async () => {
    const none = create(GetClusterUsageResponseSchema, { source: UsageSource.NONE, reason: 'not_found', nodesHidden: true })
    const detecting = create(GetClusterUsageResponseSchema, { source: UsageSource.DETECTING })
    const client = { getClusterUsage: vi.fn().mockResolvedValueOnce(none).mockResolvedValueOnce(detecting) } as unknown as StatsClient
    expect(await getClusterUsage(client, 'c1')).toMatchObject({ source: 'none', reason: 'not_found', nodesHidden: true, store: undefined })
    expect(await getClusterUsage(client, 'c1')).toMatchObject({ source: 'detecting', cpuMemoryFamily: '' })
  })
})
