/**
 * grpcWeb-stats.test.ts — Unit tests for getNodeStats gRPC-Web adapter.
 * Tests mapping from proto GetNodeStatsResponse to NodeStatsResponse.
 */
import { describe, test, expect, vi } from 'vitest'
import { getNodeStats } from '../grpcWeb-stats'
import type { GetNodeStatsResponse } from '@/gen/scout/v1/stats_pb.js'

// Mock client that returns specified proto response
function mockClient(resp: Partial<GetNodeStatsResponse>) {
  return {
    getNodeStats: vi.fn().mockResolvedValue(resp),
  } as any
}

describe('getNodeStats', () => {
  test('maps proto response to NodeStatsResponse correctly', async () => {
    const client = mockClient({
      node: {
        name: 'worker-1',
        cpu: { usageNanoCores: BigInt(2_000_000_000) },
        memory: { workingSetBytes: BigInt(4_000_000_000), availableBytes: BigInt(12_000_000_000) },
        fs: { usedBytes: BigInt(50_000_000_000), capacityBytes: BigInt(100_000_000_000), availableBytes: BigInt(50_000_000_000) },
      } as any,
      pods: [{
        podRef: { name: 'my-pod', namespace: 'default', uid: 'pod-uid-1' },
        cpu: { usageNanoCores: BigInt(500_000_000) },
        memory: { workingSetBytes: BigInt(1_000_000_000), availableBytes: BigInt(3_000_000_000) },
        volume: [{
          name: 'data-vol',
          pvcRef: { name: 'my-pvc', namespace: 'default' },
          fs: { usedBytes: BigInt(10_000), capacityBytes: BigInt(100_000), availableBytes: BigInt(90_000) },
        }],
      }] as any,
    })

    const result = await getNodeStats(client, 'cluster-1', 'worker-1')

    expect(client.getNodeStats).toHaveBeenCalledWith({ clusterId: 'cluster-1', nodeName: 'worker-1' })
    expect(result.nodeName).toBe('worker-1')
    expect(result.cpu.usageNanoCores).toBe(2_000_000_000)
    expect(result.memory.workingSetBytes).toBe(4_000_000_000)
    expect(result.memory.availableBytes).toBe(12_000_000_000)
    expect(result.fs.usedBytes).toBe(50_000_000_000)
    expect(result.fs.capacityBytes).toBe(100_000_000_000)
    expect(result.pods).toHaveLength(1)
    expect(result.pods[0].name).toBe('my-pod')
    expect(result.pods[0].namespace).toBe('default')
    expect(result.pods[0].uid).toBe('pod-uid-1')
    expect(result.pods[0].cpu.usageNanoCores).toBe(500_000_000)
    expect(result.pods[0].volumes).toHaveLength(1)
    expect(result.pods[0].volumes[0].pvcName).toBe('my-pvc')
    expect(result.pods[0].volumes[0].fs.usedBytes).toBe(10_000)
  })

  test('handles empty node stats (null/undefined fields)', async () => {
    const client = mockClient({
      node: undefined,
      pods: [],
    })

    const result = await getNodeStats(client, 'cluster-1', 'missing-node')

    expect(result.nodeName).toBe('')
    expect(result.cpu.usageNanoCores).toBe(0)
    expect(result.memory.workingSetBytes).toBe(0)
    expect(result.memory.availableBytes).toBe(0)
    expect(result.fs.usedBytes).toBe(0)
    expect(result.fs.capacityBytes).toBe(0)
    expect(result.pods).toEqual([])
  })

  test('handles pods with volumes and PVC refs', async () => {
    const client = mockClient({
      node: { name: 'node-1' } as any,
      pods: [{
        podRef: { name: 'pod-a', namespace: 'ns-a', uid: 'uid-a' },
        cpu: {},
        memory: {},
        volume: [
          {
            name: 'vol-with-pvc',
            pvcRef: { name: 'pvc-1', namespace: 'ns-a' },
            fs: { usedBytes: BigInt(5000), capacityBytes: BigInt(10000), availableBytes: BigInt(5000) },
          },
          {
            name: 'vol-without-pvc',
            pvcRef: undefined,
            fs: { usedBytes: BigInt(100), capacityBytes: BigInt(1000), availableBytes: BigInt(900) },
          },
        ],
      }] as any,
    })

    const result = await getNodeStats(client, 'c1', 'node-1')

    expect(result.pods[0].volumes).toHaveLength(2)
    expect(result.pods[0].volumes[0].pvcName).toBe('pvc-1')
    expect(result.pods[0].volumes[0].pvcNamespace).toBe('ns-a')
    expect(result.pods[0].volumes[1].pvcName).toBeUndefined()
    expect(result.pods[0].volumes[1].pvcNamespace).toBeUndefined()
  })

  test('error propagation from gRPC', async () => {
    const client = {
      getNodeStats: vi.fn().mockRejectedValue(new Error('UNAVAILABLE: connection refused')),
    } as any

    await expect(getNodeStats(client, 'c1', 'n1')).rejects.toThrow('UNAVAILABLE: connection refused')
  })
})
