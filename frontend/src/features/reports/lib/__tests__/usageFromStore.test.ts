/**
 * usageFromStore.test.ts — the plan built from a GetClusterUsage answer:
 * covered vs kubelet nodes, the PVC carrier, hidden views, and
 * the header line.
 */
import { describe, test, expect } from 'vitest'
import { describeUsageSource, planFromUsage } from '../usageFromStore'
import type { ClusterUsageResponse } from '@/services/adapters/types-stats'

function usage(overrides: Partial<ClusterUsageResponse> = {}): ClusterUsageResponse {
  return {
    source: 'store',
    reason: '',
    store: { kind: 'prometheus', namespace: 'monitoring', service: 'prometheus-operated' },
    nodesHidden: false,
    cpuMemoryFamily: 'node_exporter',
    nodes: [
      { name: 'node-a', cpuNanoCores: 1e9, memoryBytes: 2e9, fsUsedBytes: 3e9, fsCapacityBytes: 4e9 },
      { name: 'node-b', cpuNanoCores: 1e9, memoryBytes: 2e9 }, // no disk pair → kubelet
    ],
    pvcFamilyPresent: true,
    pvcsHidden: false,
    pvcs: [{ namespace: 'team-a', name: 'db', usedBytes: 90, capacityBytes: 100 }],
    ...overrides,
  }
}

describe('planFromUsage', () => {
  test('fully covered nodes come from the store, the rest from kubelet', () => {
    const plan = planFromUsage(usage(), ['node-a', 'node-b', 'node-c'])
    expect(plan.covered.map(n => n.nodeName)).toEqual(['node-a'])
    expect(plan.covered[0]).toMatchObject({
      cpu: { usageNanoCores: 1e9 },
      memory: { workingSetBytes: 2e9 },
      fs: { usedBytes: 3e9, capacityBytes: 4e9, availableBytes: 1e9 },
      pods: [],
    })
    expect(plan.kubeletNodes).toEqual(['node-b', 'node-c'])
    expect(plan.source).toMatchObject({ kind: 'mixed', kubeletNodeCount: 2, family: 'node_exporter' })
    expect(plan.pvcCarrier?.pods[0].volumes).toEqual([
      expect.objectContaining({ pvcName: 'db', pvcNamespace: 'team-a', fs: expect.objectContaining({ usedBytes: 90 }) }),
    ])
  })

  test('no store, a failed call or detecting: everything from kubelet', () => {
    for (const answer of [null, usage({ source: 'none', reason: 'not_found' }), usage({ source: 'detecting' })]) {
      const plan = planFromUsage(answer, ['node-a'])
      expect(plan.covered).toEqual([])
      expect(plan.kubeletNodes).toEqual(['node-a'])
      expect(plan.pvcCarrier).toBeNull()
      expect(plan.source.kind).toBe('kubelet')
    }
  })

  test('a store without volume stats is treated as none: kubelet must visit every node for PVCs', () => {
    const plan = planFromUsage(usage({ pvcFamilyPresent: false, pvcs: [] }), ['node-a'])
    expect(plan.covered).toEqual([])
    expect(plan.kubeletNodes).toEqual(['node-a'])
    expect(plan.pvcCarrier).toBeNull()
  })

  test('nodes hidden: no node data and no kubelet polling, PVCs still from the store', () => {
    const plan = planFromUsage(usage({ nodesHidden: true, nodes: [], store: undefined }), [])
    expect(plan.covered).toEqual([])
    expect(plan.kubeletNodes).toEqual([])
    expect(plan.pvcCarrier?.pods[0].volumes).toHaveLength(1)
    expect(plan.source.kind).toBe('hidden')
  })

  test('PVCs hidden: an empty carrier, never the kubelet PVCs', () => {
    const plan = planFromUsage(usage({ pvcsHidden: true, pvcs: [] }), ['node-a'])
    expect(plan.pvcCarrier?.pods[0].volumes).toEqual([])
    expect(plan.covered.map(n => n.nodeName)).toEqual(['node-a'])
  })
})

describe('planFromUsage without kubelet', () => {
  test('partly covered nodes show what the store has; nothing is polled', () => {
    const plan = planFromUsage(usage(), ['node-a', 'node-b', 'node-c'], false)
    expect(plan.covered.map(n => n.nodeName)).toEqual(['node-a', 'node-b']) // node-b: CPU/RAM, no disk
    expect(plan.covered[1].fs.capacityBytes).toBe(0)
    expect(plan.kubeletNodes).toEqual([])
    expect(plan.source.kind).toBe('store')
  })

  test('no store: nothing to show and nothing polled', () => {
    const plan = planFromUsage(null, ['node-a'], false)
    expect(plan.covered).toEqual([])
    expect(plan.kubeletNodes).toEqual([])
    expect(plan.source.kind).toBe('unavailable')
  })

  test('a store without volume stats still gives its nodes when kubelet is out of reach', () => {
    const plan = planFromUsage(usage({ pvcFamilyPresent: false, pvcs: [] }), ['node-a'], false)
    expect(plan.covered.map(n => n.nodeName)).toEqual(['node-a'])
    expect(plan.pvcCarrier).toBeNull()
  })
})

describe('describeUsageSource', () => {
  test('kubelet out of reach, and PVCs from the store with nodes from kubelet', () => {
    expect(describeUsageSource({ kind: 'unavailable', kubeletNodeCount: 0 }))
      .toBe('Node usage needs access to kubelet or a metrics store in the cluster')
    expect(describeUsageSource({
      kind: 'kubelet', kubeletNodeCount: 2, pvcsFromStore: true,
      store: { kind: 'prometheus', namespace: 'monitoring', service: 'prometheus-operated' },
    })).toBe('Source: kubelet · PVCs from Prometheus · monitoring/prometheus-operated')
  })

  test('names the store, its family and the kubelet remainder', () => {
    expect(describeUsageSource({
      kind: 'mixed', kubeletNodeCount: 1, family: 'cadvisor',
      store: { kind: 'victoriametrics', namespace: 'vm', service: 'vmsingle-x' },
    })).toBe('Source: VictoriaMetrics (cAdvisor) · vm/vmsingle-x + kubelet for 1 node')
    expect(describeUsageSource({
      kind: 'store', kubeletNodeCount: 0, family: 'node_exporter',
      store: { kind: 'prometheus', namespace: 'monitoring', service: 'prometheus-operated' },
    })).toBe('Source: Prometheus (node_exporter) · monitoring/prometheus-operated')
  })

  test('kubelet, and nothing for a hidden view', () => {
    expect(describeUsageSource({ kind: 'kubelet', kubeletNodeCount: 3 })).toBe('Source: kubelet')
    expect(describeUsageSource({ kind: 'hidden', kubeletNodeCount: 0 })).toBeNull()
  })
})
