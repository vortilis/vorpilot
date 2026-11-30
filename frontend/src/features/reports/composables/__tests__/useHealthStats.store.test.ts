/**
 * useHealthStats.store.test.ts — the metrics-store path of useHealthStats:
 * covered nodes skip kubelet, the store's PVCs replace kubelet's,
 * a caller without nodes still gets PVCs, a failed GetClusterUsage falls back
 * to kubelet for every node.
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { ref, defineComponent } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'

const getNodeStatsMock = vi.fn()
const getClusterUsageMock = vi.fn()

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    getNodeStats: (...args: unknown[]) => getNodeStatsMock(...args),
    getClusterUsage: (...args: unknown[]) => getClusterUsageMock(...args),
  }),
}))

import { useHealthStats } from '../useHealthStats'
import type { ClusterUsageResponse, NodeStatsResponse } from '@/services/adapters/types'

const GiB = 1024 * 1024 * 1024

function mountComposable(nodeNames: string[]) {
  let result: ReturnType<typeof useHealthStats> | undefined
  const capacity = new Map(nodeNames.map(n => [n, { cpuNanoCores: 4e9, memoryBytes: 8 * GiB }]))
  mount(defineComponent({
    setup() {
      result = useHealthStats(ref('c1'), ref(nodeNames), ref(capacity), ref(new Map()))
      return {}
    },
    template: '<div />',
  }))
  return result!
}

function kubeletStats(nodeName: string, pvc?: { name: string; namespace: string }): NodeStatsResponse {
  return {
    nodeName,
    cpu: { usageNanoCores: 1e9 },
    memory: { workingSetBytes: 1 * GiB, availableBytes: 0 },
    fs: { usedBytes: 1 * GiB, capacityBytes: 10 * GiB, availableBytes: 9 * GiB },
    pods: pvc ? [{
      name: 'p', namespace: pvc.namespace, uid: 'u',
      cpu: { usageNanoCores: 0 }, memory: { workingSetBytes: 0, availableBytes: 0 },
      volumes: [{ name: 'v', pvcName: pvc.name, pvcNamespace: pvc.namespace, fs: { usedBytes: 95, capacityBytes: 100, availableBytes: 5 } }],
    }] : [],
  }
}

function storeUsage(overrides: Partial<ClusterUsageResponse> = {}): ClusterUsageResponse {
  return {
    source: 'store',
    reason: '',
    store: { kind: 'prometheus', namespace: 'monitoring', service: 'prometheus-operated' },
    nodesHidden: false,
    cpuMemoryFamily: 'cadvisor',
    nodes: [{ name: 'node-a', cpuNanoCores: 2e9, memoryBytes: 2 * GiB, fsUsedBytes: 9 * GiB, fsCapacityBytes: 10 * GiB }],
    pvcFamilyPresent: true,
    pvcsHidden: false,
    pvcs: [{ namespace: 'team-a', name: 'db', usedBytes: 90, capacityBytes: 100 }],
    ...overrides,
  }
}

describe('useHealthStats with a metrics store', () => {
  beforeEach(() => {
    getNodeStatsMock.mockReset()
    getClusterUsageMock.mockReset()
    getNodeStatsMock.mockImplementation((_c: string, node: string) =>
      Promise.resolve(kubeletStats(node, { name: 'kubelet-claim', namespace: 'team-b' })))
  })

  test('covered nodes skip kubelet; the store PVCs replace the kubelet ones', async () => {
    getClusterUsageMock.mockResolvedValue(storeUsage())
    const stats = mountComposable(['node-a', 'node-b'])
    stats.startPolling()
    await flushPromises()

    expect(getNodeStatsMock).toHaveBeenCalledTimes(1)
    expect(getNodeStatsMock).toHaveBeenCalledWith('c1', 'node-b')
    expect(stats.cpuTotal.value.usage).toBe(3e9) // 2e9 store + 1e9 kubelet
    expect(stats.pvcList.value.map(p => `${p.namespace}/${p.name}`)).toEqual(['team-a/db'])
    expect(stats.diskList.value.map(d => d.nodeName)).toEqual(['node-a']) // 90% ≥ 70%
    expect(stats.usageSource.value).toMatchObject({ kind: 'mixed', kubeletNodeCount: 1 })
    expect(stats.pollingProgress.value.state).toBe('done')
    stats.stopPolling()
  })

  test('every node covered: no kubelet call at all', async () => {
    getClusterUsageMock.mockResolvedValue(storeUsage())
    const stats = mountComposable(['node-a'])
    stats.startPolling()
    await flushPromises()
    expect(getNodeStatsMock).not.toHaveBeenCalled()
    expect(stats.usageSource.value.kind).toBe('store')
    expect(stats.pollingProgress.value).toMatchObject({ state: 'done', total: 0 })
    stats.stopPolling()
  })

  test('a caller without nodes still gets the PVCs of its namespaces', async () => {
    getClusterUsageMock.mockResolvedValue(storeUsage({ nodesHidden: true, nodes: [], store: undefined }))
    const stats = mountComposable([])
    stats.startPolling()
    await flushPromises()
    expect(getClusterUsageMock).toHaveBeenCalledWith('c1')
    expect(getNodeStatsMock).not.toHaveBeenCalled()
    expect(stats.pvcList.value.map(p => p.name)).toEqual(['db'])
    expect(stats.usageSource.value.kind).toBe('hidden')
    stats.stopPolling()
  })

  test('a kubelet refusal is not retried; the store fills in what it has', async () => {
    getClusterUsageMock.mockResolvedValue(storeUsage({
      nodes: [
        { name: 'node-a', cpuNanoCores: 2e9, memoryBytes: 2 * GiB, fsUsedBytes: 9 * GiB, fsCapacityBytes: 10 * GiB },
        { name: 'node-b', cpuNanoCores: 1e9, memoryBytes: 1 * GiB }, // no disk pair
      ],
    }))
    getNodeStatsMock.mockRejectedValue(new Error('GetNodeStats error: rpc error: code = PermissionDenied desc = nodes/proxy'))
    const stats = mountComposable(['node-a', 'node-b'])
    stats.startPolling()
    await flushPromises()
    expect(getNodeStatsMock).toHaveBeenCalledTimes(1) // node-b only, once
    expect(stats.cpuTotal.value.usage).toBe(3e9) // node-b's CPU from the store after the refusal
    expect(stats.pollingProgress.value.state).toBe('done')
    expect(stats.pollingProgress.value.failedNodes).toEqual([])
    stats.stopPolling()
  })

  test('the first refusal stops the batch: no request per node', async () => {
    getClusterUsageMock.mockResolvedValue(storeUsage({ source: 'none', reason: 'not_found', nodes: [], pvcs: [] }))
    getNodeStatsMock.mockRejectedValue(new Error('rpc error: code = PermissionDenied desc = nodes/proxy'))
    const names = Array.from({ length: 50 }, (_, i) => `node-${i}`)
    const stats = mountComposable(names)
    stats.startPolling()
    await flushPromises()
    expect(getNodeStatsMock.mock.calls.length).toBeLessThanOrEqual(6) // MAX_CONCURRENT_STATS in flight
    expect(stats.pollingProgress.value.failedNodes).toEqual([])
    expect(stats.usageSource.value.kind).toBe('unavailable')
    stats.stopPolling()
  })

  test('a failed GetClusterUsage (older Scout, refused) reads every node from kubelet', async () => {
    getClusterUsageMock.mockRejectedValue(new Error('unimplemented'))
    const stats = mountComposable(['node-a', 'node-b'])
    stats.startPolling()
    await flushPromises()
    expect(getNodeStatsMock).toHaveBeenCalledTimes(2)
    expect(stats.pvcList.value.map(p => p.name)).toEqual(['kubelet-claim'])
    expect(stats.usageSource.value.kind).toBe('kubelet')
    stats.stopPolling()
  })
})
