/**
 * healthAggregation-core.test.ts — Unit tests for core aggregation functions.
 * Tests cover: deduplicatePvcs, extractNodeDiskUsage, aggregateClusterResources,
 * isRelevantHealthEvent, groupEventsByReason, countPodsByPhase.
 */
import { describe, test, expect } from 'vitest'
import {
  deduplicatePvcs,
  extractNodeDiskUsage,
  aggregateClusterResources,
  groupEventsByReason,
  countPodsByPhase,
  isRelevantHealthEvent,
} from '../healthAggregation'
import { makeNodeStats, makeEvent, makePod } from './healthAggregation-helpers'

// ============================================================
// deduplicatePvcs
// ============================================================

describe('deduplicatePvcs', () => {
  test('empty input → empty output', () => {
    expect(deduplicatePvcs([])).toEqual([])
  })

  test('single node, single PVC → returns PVC', () => {
    const stats = makeNodeStats({
      pods: [{
        name: 'pod-1', namespace: 'default', uid: 'uid-1',
        cpu: { usageNanoCores: 0 }, memory: { workingSetBytes: 0, availableBytes: 0 },
        volumes: [{
          name: 'data',
          pvcName: 'my-pvc',
          pvcNamespace: 'default',
          fs: { usedBytes: 80_000, capacityBytes: 100_000, availableBytes: 20_000 },
        }],
      }],
    })
    const result = deduplicatePvcs([stats])
    expect(result).toHaveLength(1)
    expect(result[0].name).toBe('my-pvc')
    expect(result[0].namespace).toBe('default')
    expect(result[0].usagePercent).toBe(80)
    expect(result[0].freeBytes).toBe(20_000)
  })

  test('RWX PVC on 2 nodes → returns ONE entry (dedup by ns/name)', () => {
    const vol = {
      name: 'data', pvcName: 'shared-pvc', pvcNamespace: 'prod',
      fs: { usedBytes: 70_000, capacityBytes: 100_000, availableBytes: 30_000 },
    }
    const pod1 = {
      name: 'pod-1', namespace: 'prod', uid: 'u1',
      cpu: { usageNanoCores: 0 }, memory: { workingSetBytes: 0, availableBytes: 0 },
      volumes: [vol],
    }
    const pod2 = {
      name: 'pod-2', namespace: 'prod', uid: 'u2',
      cpu: { usageNanoCores: 0 }, memory: { workingSetBytes: 0, availableBytes: 0 },
      volumes: [{ ...vol, fs: { usedBytes: 72_000, capacityBytes: 100_000, availableBytes: 28_000 } }],
    }
    const result = deduplicatePvcs([
      makeNodeStats({ nodeName: 'n1', pods: [pod1] }),
      makeNodeStats({ nodeName: 'n2', pods: [pod2] }),
    ])
    expect(result).toHaveLength(1)
    expect(result[0].usedBytes).toBe(72_000) // higher wins
  })

  test('keeps entry with higher usedBytes on collision', () => {
    const makePvcPod = (used: number) => ({
      name: 'pod', namespace: 'ns', uid: 'u',
      cpu: { usageNanoCores: 0 }, memory: { workingSetBytes: 0, availableBytes: 0 },
      volumes: [{
        name: 'v', pvcName: 'pvc', pvcNamespace: 'ns',
        fs: { usedBytes: used, capacityBytes: 100_000, availableBytes: 100_000 - used },
      }],
    })
    const result = deduplicatePvcs([
      makeNodeStats({ pods: [makePvcPod(75_000)] }),
      makeNodeStats({ nodeName: 'n2', pods: [makePvcPod(80_000)] }),
    ])
    expect(result[0].usedBytes).toBe(80_000)
  })

  test('filters PVCs below STORAGE_WARN_THRESHOLD (default)', () => {
    const makePvcPod = (used: number, cap: number) => ({
      name: 'pod', namespace: 'ns', uid: 'u',
      cpu: { usageNanoCores: 0 }, memory: { workingSetBytes: 0, availableBytes: 0 },
      volumes: [{
        name: 'v', pvcName: `pvc-${used}`, pvcNamespace: 'ns',
        fs: { usedBytes: used, capacityBytes: cap, availableBytes: cap - used },
      }],
    })
    const result = deduplicatePvcs([
      makeNodeStats({ pods: [makePvcPod(50_000, 100_000), makePvcPod(80_000, 100_000)] }),
    ])
    // 50% is below 70% threshold, should be filtered
    expect(result).toHaveLength(1)
    expect(result[0].usagePercent).toBe(80)
  })

  test('minUsagePercent=0 returns all PVCs (no filtering)', () => {
    const makePvcPod = (used: number, cap: number, name: string) => ({
      name: 'pod', namespace: 'ns', uid: 'u',
      cpu: { usageNanoCores: 0 }, memory: { workingSetBytes: 0, availableBytes: 0 },
      volumes: [{
        name: 'v', pvcName: name, pvcNamespace: 'ns',
        fs: { usedBytes: used, capacityBytes: cap, availableBytes: cap - used },
      }],
    })
    const result = deduplicatePvcs([
      makeNodeStats({ pods: [makePvcPod(10_000, 100_000, 'low'), makePvcPod(90_000, 100_000, 'high')] }),
    ], 0)
    expect(result).toHaveLength(2)
  })

  test('severity: ok/warning/critical based on thresholds', () => {
    const makePvcPod = (used: number, cap: number, name: string) => ({
      name: 'pod', namespace: 'ns', uid: 'u',
      cpu: { usageNanoCores: 0 }, memory: { workingSetBytes: 0, availableBytes: 0 },
      volumes: [{
        name: 'v', pvcName: name, pvcNamespace: 'ns',
        fs: { usedBytes: used, capacityBytes: cap, availableBytes: cap - used },
      }],
    })
    const result = deduplicatePvcs([
      makeNodeStats({
        pods: [
          makePvcPod(50_000, 100_000, 'ok-pvc'),       // 50% → ok
          makePvcPod(75_000, 100_000, 'warn-pvc'),     // 75% → warning
          makePvcPod(95_000, 100_000, 'crit-pvc'),     // 95% → critical
        ],
      }),
    ], 0)
    const bySeverity = Object.fromEntries(result.map(p => [p.name, p.severity]))
    expect(bySeverity['ok-pvc']).toBe('ok')
    expect(bySeverity['warn-pvc']).toBe('warning')
    expect(bySeverity['crit-pvc']).toBe('critical')
  })

  test('sorts by usagePercent descending', () => {
    const makePvcPod = (used: number, cap: number, name: string) => ({
      name: 'pod', namespace: 'ns', uid: 'u',
      cpu: { usageNanoCores: 0 }, memory: { workingSetBytes: 0, availableBytes: 0 },
      volumes: [{
        name: 'v', pvcName: name, pvcNamespace: 'ns',
        fs: { usedBytes: used, capacityBytes: cap, availableBytes: cap - used },
      }],
    })
    const result = deduplicatePvcs([
      makeNodeStats({
        pods: [
          makePvcPod(70_000, 100_000, 'a'),
          makePvcPod(90_000, 100_000, 'b'),
          makePvcPod(80_000, 100_000, 'c'),
        ],
      }),
    ])
    expect(result.map(p => p.usagePercent)).toEqual([90, 80, 70])
  })
})

// ============================================================
// extractNodeDiskUsage
// ============================================================

describe('extractNodeDiskUsage', () => {
  test('empty input → empty output', () => {
    expect(extractNodeDiskUsage([])).toEqual([])
  })

  test('extracts node fs stats correctly', () => {
    const result = extractNodeDiskUsage([
      makeNodeStats({
        nodeName: 'worker-1',
        fs: { usedBytes: 80_000, capacityBytes: 100_000, availableBytes: 20_000 },
      }),
    ])
    expect(result).toHaveLength(1)
    expect(result[0].nodeName).toBe('worker-1')
    expect(result[0].usagePercent).toBe(80)
  })

  test('filters disks below STORAGE_WARN_THRESHOLD (default)', () => {
    const result = extractNodeDiskUsage([
      makeNodeStats({ nodeName: 'low', fs: { usedBytes: 50_000, capacityBytes: 100_000, availableBytes: 50_000 } }),
      makeNodeStats({ nodeName: 'high', fs: { usedBytes: 80_000, capacityBytes: 100_000, availableBytes: 20_000 } }),
    ])
    expect(result).toHaveLength(1)
    expect(result[0].nodeName).toBe('high')
  })

  test('minUsagePercent=0 returns all nodes (no filtering)', () => {
    const result = extractNodeDiskUsage([
      makeNodeStats({ nodeName: 'low', fs: { usedBytes: 10_000, capacityBytes: 100_000, availableBytes: 90_000 } }),
      makeNodeStats({ nodeName: 'high', fs: { usedBytes: 80_000, capacityBytes: 100_000, availableBytes: 20_000 } }),
    ], 0)
    expect(result).toHaveLength(2)
  })

  test('severity: ok/warning/critical based on thresholds', () => {
    const result = extractNodeDiskUsage([
      makeNodeStats({ nodeName: 'ok', fs: { usedBytes: 50_000, capacityBytes: 100_000, availableBytes: 50_000 } }),
      makeNodeStats({ nodeName: 'warn', fs: { usedBytes: 75_000, capacityBytes: 100_000, availableBytes: 25_000 } }),
      makeNodeStats({ nodeName: 'crit', fs: { usedBytes: 95_000, capacityBytes: 100_000, availableBytes: 5_000 } }),
    ], 0)
    const bySeverity = Object.fromEntries(result.map(d => [d.nodeName, d.severity]))
    expect(bySeverity['ok']).toBe('ok')
    expect(bySeverity['warn']).toBe('warning')
    expect(bySeverity['crit']).toBe('critical')
  })

  test('sorts by usagePercent descending', () => {
    const result = extractNodeDiskUsage([
      makeNodeStats({ nodeName: 'a', fs: { usedBytes: 70_000, capacityBytes: 100_000, availableBytes: 30_000 } }),
      makeNodeStats({ nodeName: 'b', fs: { usedBytes: 90_000, capacityBytes: 100_000, availableBytes: 10_000 } }),
      makeNodeStats({ nodeName: 'c', fs: { usedBytes: 80_000, capacityBytes: 100_000, availableBytes: 20_000 } }),
    ])
    expect(result.map(d => d.usagePercent)).toEqual([90, 80, 70])
  })

  test('freeBytes = capacityBytes - usedBytes', () => {
    const result = extractNodeDiskUsage([
      makeNodeStats({ fs: { usedBytes: 75_000, capacityBytes: 100_000, availableBytes: 20_000 } }),
    ])
    expect(result[0].freeBytes).toBe(25_000) // capacity - used, not availableBytes
  })
})

// ============================================================
// aggregateClusterResources
// ============================================================

describe('aggregateClusterResources', () => {
  test('empty input → zero usage, zero capacity, 0%', () => {
    const result = aggregateClusterResources([], new Map(), new Map())
    expect(result.cpu).toEqual({ usage: 0, capacity: 0, requests: 0, usagePercent: 0 })
    expect(result.ram).toEqual({ usage: 0, capacity: 0, requests: 0, usagePercent: 0 })
  })

  test('sums CPU/RAM usage from multiple nodes', () => {
    const capMap = new Map([
      ['n1', { cpuNanoCores: 4_000_000_000, memoryBytes: 16_000_000_000 }],
      ['n2', { cpuNanoCores: 4_000_000_000, memoryBytes: 16_000_000_000 }],
    ])
    const result = aggregateClusterResources([
      makeNodeStats({ nodeName: 'n1', cpu: { usageNanoCores: 1_000_000_000 }, memory: { workingSetBytes: 4_000_000_000, availableBytes: 12_000_000_000 } }),
      makeNodeStats({ nodeName: 'n2', cpu: { usageNanoCores: 2_000_000_000 }, memory: { workingSetBytes: 8_000_000_000, availableBytes: 8_000_000_000 } }),
    ], capMap, new Map())
    expect(result.cpu.usage).toBe(3_000_000_000)
    expect(result.cpu.capacity).toBe(8_000_000_000)
    expect(result.cpu.usagePercent).toBe(38) // 3/8 = 37.5 → 38
    expect(result.ram.usage).toBe(12_000_000_000)
    expect(result.ram.capacity).toBe(32_000_000_000)
    expect(result.ram.usagePercent).toBe(38)
  })

  test('node in stats but missing from capacityMap → capacity not counted', () => {
    const capMap = new Map([
      ['n1', { cpuNanoCores: 4_000_000_000, memoryBytes: 16_000_000_000 }],
    ])
    const result = aggregateClusterResources([
      makeNodeStats({ nodeName: 'n1', cpu: { usageNanoCores: 1_000_000_000 }, memory: { workingSetBytes: 4_000_000_000, availableBytes: 12_000_000_000 } }),
      makeNodeStats({ nodeName: 'n2', cpu: { usageNanoCores: 1_000_000_000 }, memory: { workingSetBytes: 4_000_000_000, availableBytes: 12_000_000_000 } }),
    ], capMap, new Map())
    // n2 usage counted, but n2 capacity not in map
    expect(result.cpu.usage).toBe(2_000_000_000)
    expect(result.cpu.capacity).toBe(4_000_000_000) // only n1
    expect(result.cpu.usagePercent).toBe(50)
  })

  test('handles missing capacity gracefully (0%)', () => {
    const result = aggregateClusterResources([
      makeNodeStats({ nodeName: 'n1' }),
    ], new Map(), new Map()) // empty cap map + empty req map
    expect(result.cpu.usagePercent).toBe(0)
    expect(result.ram.usagePercent).toBe(0)
  })

  test('aggregates CPU/RAM requests from nodeRequestsMap', () => {
    const capMap = new Map([
      ['n1', { cpuNanoCores: 4_000_000_000, memoryBytes: 16_000_000_000 }],
      ['n2', { cpuNanoCores: 4_000_000_000, memoryBytes: 16_000_000_000 }],
    ])
    const reqMap = new Map([
      ['n1', { cpuNanoCores: 2_000_000_000, memoryBytes: 8_000_000_000 }],
      ['n2', { cpuNanoCores: 1_000_000_000, memoryBytes: 4_000_000_000 }],
    ])
    const result = aggregateClusterResources([
      makeNodeStats({ nodeName: 'n1', cpu: { usageNanoCores: 1_000_000_000 }, memory: { workingSetBytes: 4_000_000_000, availableBytes: 12_000_000_000 } }),
      makeNodeStats({ nodeName: 'n2', cpu: { usageNanoCores: 2_000_000_000 }, memory: { workingSetBytes: 8_000_000_000, availableBytes: 8_000_000_000 } }),
    ], capMap, reqMap)
    expect(result.cpu.requests).toBe(3_000_000_000)
    expect(result.ram.requests).toBe(12_000_000_000)
  })

  test('node missing from requestsMap → requests not counted for that node', () => {
    const capMap = new Map([
      ['n1', { cpuNanoCores: 4_000_000_000, memoryBytes: 16_000_000_000 }],
    ])
    const reqMap = new Map([
      ['n1', { cpuNanoCores: 2_000_000_000, memoryBytes: 8_000_000_000 }],
    ])
    const result = aggregateClusterResources([
      makeNodeStats({ nodeName: 'n1', cpu: { usageNanoCores: 1_000_000_000 }, memory: { workingSetBytes: 4_000_000_000, availableBytes: 12_000_000_000 } }),
      makeNodeStats({ nodeName: 'n2', cpu: { usageNanoCores: 1_000_000_000 }, memory: { workingSetBytes: 4_000_000_000, availableBytes: 12_000_000_000 } }),
    ], capMap, reqMap)
    expect(result.cpu.requests).toBe(2_000_000_000) // only n1
    expect(result.ram.requests).toBe(8_000_000_000) // only n1
  })

  test('empty requestsMap → requests are zero', () => {
    const result = aggregateClusterResources([], new Map(), new Map())
    expect(result.cpu.requests).toBe(0)
    expect(result.ram.requests).toBe(0)
  })
})

// ============================================================
// isRelevantHealthEvent
// ============================================================

describe('isRelevantHealthEvent', () => {
  test('accepts Warning Pod events with critical reasons', () => {
    expect(isRelevantHealthEvent(makeEvent({ reason: 'CrashLoopBackOff' }))).toBe(true)
  })

  test('accepts Warning Pod events with warning reasons', () => {
    expect(isRelevantHealthEvent(makeEvent({ reason: 'FailedScheduling' }))).toBe(true)
  })

  test('accepts Warning Node events', () => {
    expect(isRelevantHealthEvent(makeEvent({
      reason: 'NodeNotReady', involvedObjectKind: 'Node',
    }))).toBe(true)
  })

  test('rejects Normal events', () => {
    expect(isRelevantHealthEvent(makeEvent({ type: 'Normal' }))).toBe(false)
  })

  test('rejects events without involvedObjectKind', () => {
    expect(isRelevantHealthEvent(makeEvent({ involvedObjectKind: undefined }))).toBe(false)
  })

  test('rejects non-Pod/Node kinds', () => {
    expect(isRelevantHealthEvent(makeEvent({ involvedObjectKind: 'Service' }))).toBe(false)
  })

  test('rejects unknown reasons even if Warning+Pod', () => {
    expect(isRelevantHealthEvent(makeEvent({ reason: 'SomeRandomReason' }))).toBe(false)
  })
})

// ============================================================
// groupEventsByReason
// ============================================================

describe('groupEventsByReason', () => {
  test('empty events → empty groups', () => {
    expect(groupEventsByReason([])).toEqual([])
  })

  test('groups by reason correctly', () => {
    const events = [
      makeEvent({ reason: 'CrashLoopBackOff', count: 3 }),
      makeEvent({ reason: 'CrashLoopBackOff', count: 2, involvedObjectName: 'pod-2' }),
    ]
    const groups = groupEventsByReason(events)
    expect(groups).toHaveLength(1)
    expect(groups[0].reason).toBe('CrashLoopBackOff')
    expect(groups[0].count).toBe(5)
    expect(groups[0].affectedResources).toHaveLength(2)
  })

  test('Critical before Warning in sorted output', () => {
    const events = [
      makeEvent({ reason: 'FailedScheduling', lastTimestamp: '2026-03-14T11:00:00Z' }), // warning
      makeEvent({ reason: 'CrashLoopBackOff', lastTimestamp: '2026-03-14T10:00:00Z' }), // critical
    ]
    const groups = groupEventsByReason(events)
    expect(groups[0].severity).toBe('critical')
    expect(groups[1].severity).toBe('warning')
  })

  test('same reason, multiple resources → count accumulates', () => {
    const events = [
      makeEvent({ reason: 'OOMKilling', involvedObjectName: 'pod-a', count: 1 }),
      makeEvent({ reason: 'OOMKilling', involvedObjectName: 'pod-b', count: 2 }),
    ]
    const groups = groupEventsByReason(events)
    expect(groups[0].count).toBe(3)
    expect(groups[0].affectedResources).toHaveLength(2)
  })

  test('storage category for FailedAttachVolume/FailedMount', () => {
    const events = [
      makeEvent({ reason: 'FailedAttachVolume' }),
      makeEvent({ reason: 'FailedMount' }),
    ]
    const groups = groupEventsByReason(events)
    expect(groups.every(g => g.category === 'storage')).toBe(true)
  })

  test('skips non-relevant events (inline isRelevantHealthEvent filter)', () => {
    const events = [
      makeEvent({ type: 'Normal', reason: 'Pulled' }),
      makeEvent({ reason: 'CrashLoopBackOff' }),
    ]
    const groups = groupEventsByReason(events)
    expect(groups).toHaveLength(1)
    expect(groups[0].reason).toBe('CrashLoopBackOff')
  })

  test('duplicate events (same reason+resource) → count accumulates (no dedup by identity)', () => {
    const events = [
      makeEvent({ reason: 'CrashLoopBackOff', involvedObjectName: 'pod-1', count: 2 }),
      makeEvent({ reason: 'CrashLoopBackOff', involvedObjectName: 'pod-1', count: 3 }),
    ]
    const groups = groupEventsByReason(events)
    expect(groups[0].count).toBe(5)
    // Same resource — count accumulated on resource ref
    expect(groups[0].affectedResources).toHaveLength(1)
    expect(groups[0].affectedResources[0].count).toBe(5)
  })
})

// ============================================================
// countPodsByPhase
// ============================================================

describe('countPodsByPhase', () => {
  test('Running pods counted correctly', () => {
    const result = countPodsByPhase([makePod(), makePod({ name: 'pod-2' })])
    expect(result.running).toBe(2)
    expect(result.crashLooping).toHaveLength(0)
  })

  test('CrashLoopBackOff detected in containerStatuses', () => {
    const result = countPodsByPhase([
      makePod({
        containerStatuses: [{
          name: 'app',
          restartCount: 42,
          state: { waiting: { reason: 'CrashLoopBackOff' } },
        }],
      }),
    ])
    expect(result.running).toBe(1)
    expect(result.crashLooping).toHaveLength(1)
    expect(result.crashLooping[0].restartCount).toBe(42)
    expect(result.crashLooping[0].reason).toBe('CrashLoopBackOff')
  })

  test('Pending pods included in pendingPods list', () => {
    const result = countPodsByPhase([
      makePod({
        name: 'pending-pod', phase: 'Pending',
        containerStatuses: [{
          name: 'app', restartCount: 0,
          state: { waiting: { reason: 'ImagePullBackOff' } },
        }],
      }),
    ])
    expect(result.pending).toBe(1)
    expect(result.pendingPods).toHaveLength(1)
    expect(result.pendingPods[0].reason).toBe('ImagePullBackOff')
  })

  test('Failed pods counted correctly', () => {
    const result = countPodsByPhase([makePod({ phase: 'Failed' })])
    expect(result.failed).toBe(1)
    expect(result.running).toBe(0)
  })

  test('Succeeded pods not counted (expected completed)', () => {
    const result = countPodsByPhase([makePod({ phase: 'Succeeded' })])
    expect(result.running).toBe(0)
    expect(result.pending).toBe(0)
    expect(result.failed).toBe(0)
  })

  test('Unknown phase counted as pending and added to pendingPods', () => {
    const result = countPodsByPhase([makePod({ phase: 'SomethingWeird' })])
    expect(result.pending).toBe(1)
    expect(result.pendingPods).toHaveLength(1)
    expect(result.pendingPods[0].reason).toBe('Unknown phase: SomethingWeird')
  })

  test('Pod with empty containerStatuses — no crash', () => {
    const result = countPodsByPhase([makePod({ containerStatuses: [] })])
    expect(result.running).toBe(1)
    expect(result.crashLooping).toHaveLength(0)
  })

  test('Multiple containers, only one CrashLoopBackOff — still detected', () => {
    const result = countPodsByPhase([
      makePod({
        containerStatuses: [
          { name: 'sidecar', restartCount: 0, state: { running: { startedAt: '2026-03-14T10:00:00Z' } } },
          { name: 'app', restartCount: 15, state: { waiting: { reason: 'CrashLoopBackOff' } } },
        ],
      }),
    ])
    expect(result.crashLooping).toHaveLength(1)
    expect(result.crashLooping[0].restartCount).toBe(15)
  })
})
