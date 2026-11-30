/**
 * useHealthStats.test.ts — Unit tests for useHealthStats composable.
 *
 * Tests cover:
 * - startPolling: calls runPollingCycle immediately
 * - stopPolling: clears interval + aborts controller
 * - onUnmounted: stopPolling called (no leak)
 * - watch(nodeNames): restarts polling when names change (if polling active)
 * - pollingProgress: state transitions idle → polling → done/error
 * - adapter.getNodeStats: called as method (this binding preserved) per node
 * - AbortController: aborted cycle is skipped without updating results
 * - stale data cache: retains last-known-good data for failed nodes with isStale marking
 */
import { describe, test, expect, beforeEach, vi, afterEach } from 'vitest'
import { ref, defineComponent, nextTick } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'

// ──────────────────────────────────────────
// Mocks — inline factory pattern (hoisting-safe)
// ──────────────────────────────────────────

const getNodeStatsMock = vi.fn()

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    getNodeStats: (...args: unknown[]) => getNodeStatsMock(...args),
  }),
}))

// ──────────────────────────────────────────
// Import AFTER mocks
// ──────────────────────────────────────────
import { useHealthStats } from '../useHealthStats'
import type { NodeStatsResponse } from '@/services/adapters/types'

// ──────────────────────────────────────────
// Helpers
// ──────────────────────────────────────────

/** Mount composable in Vue setup context so lifecycle hooks register. */
function mountComposable(
  clusterId: string = 'cluster-1',
  nodeNames: string[] = ['node-1', 'node-2'],
  capacityMap: Map<string, { cpuNanoCores: number; memoryBytes: number }> = new Map(),
  requestsMap: Map<string, { cpuNanoCores: number; memoryBytes: number }> = new Map()
) {
  const clusterIdRef = ref(clusterId)
  const nodeNamesRef = ref(nodeNames)
  const nodeCapacityMapRef = ref(capacityMap)
  const nodeRequestsMapRef = ref(requestsMap)
  let result: ReturnType<typeof useHealthStats> | undefined

  const wrapper = mount(defineComponent({
    setup() {
      result = useHealthStats(clusterIdRef, nodeNamesRef, nodeCapacityMapRef, nodeRequestsMapRef)
      return {}
    },
    template: '<div />',
  }))

  return { result: result!, wrapper, clusterIdRef, nodeNamesRef, nodeCapacityMapRef, nodeRequestsMapRef }
}

/** Build a minimal NodeStatsResponse. */
function makeNodeStats(nodeName: string): NodeStatsResponse {
  return {
    nodeName,
    cpu: { usageNanoCores: 500_000_000 },
    memory: { workingSetBytes: 1024 * 1024 * 512 },
    fs: { capacityBytes: 10 * 1024 * 1024 * 1024, usedBytes: 2 * 1024 * 1024 * 1024 },
    pods: [],
  } as unknown as NodeStatsResponse
}

/** Build NodeStatsResponse with a PVC and high disk usage (above 70% threshold). */
function makeNodeStatsWithPvc(nodeName: string, pvcName: string, usagePercent: number): NodeStatsResponse {
  const capacity = 10 * 1024 * 1024 * 1024 // 10 GiB
  const used = Math.round(capacity * usagePercent / 100)
  return {
    nodeName,
    cpu: { usageNanoCores: 500_000_000 },
    memory: { workingSetBytes: 512 * 1024 * 1024 },
    fs: { capacityBytes: capacity, usedBytes: used },
    pods: [{
      name: `pod-on-${nodeName}`,
      namespace: 'default',
      uid: `uid-${nodeName}`,
      cpu: { usageNanoCores: 100_000_000 },
      memory: { workingSetBytes: 128 * 1024 * 1024 },
      volumes: [{
        name: 'data',
        pvcName,
        pvcNamespace: 'default',
        fs: { capacityBytes: capacity, usedBytes: used, availableBytes: capacity - used },
      }],
    }],
  } as unknown as NodeStatsResponse
}

// ──────────────────────────────────────────
// Tests
// ──────────────────────────────────────────

describe('useHealthStats', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    // Default: getNodeStats resolves immediately
    getNodeStatsMock.mockImplementation((_clusterId: string, nodeName: string) =>
      Promise.resolve(makeNodeStats(nodeName))
    )
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  // ── initial state ───────────────────────

  test('starts with idle polling state', () => {
    const { result } = mountComposable('cluster-1', [])
    expect(result.pollingProgress.value.state).toBe('idle')
    expect(result.pollingProgress.value.completed).toBe(0)
    expect(result.pollingProgress.value.total).toBe(0)
  })

  // ── startPolling ────────────────────────

  describe('startPolling', () => {
    test('calls getNodeStats immediately for each node', async () => {
      vi.useFakeTimers()
      const { result } = mountComposable('cluster-1', ['node-a', 'node-b'])
      result.startPolling()
      await flushPromises()

      expect(getNodeStatsMock).toHaveBeenCalledWith('cluster-1', 'node-a')
      expect(getNodeStatsMock).toHaveBeenCalledWith('cluster-1', 'node-b')
    })

    test('sets pollingProgress.state to "done" after successful cycle', async () => {
      vi.useFakeTimers()
      const { result } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      await flushPromises()

      expect(result.pollingProgress.value.state).toBe('done')
      expect(result.pollingProgress.value.completed).toBe(1)
      expect(result.pollingProgress.value.total).toBe(1)
      expect(result.pollingProgress.value.failedNodes).toHaveLength(0)
    })

    test('sets pollingProgress.state to "retrying" when nodes fail (retry enqueued)', async () => {
      vi.useFakeTimers()
      getNodeStatsMock.mockRejectedValue(new Error('timeout'))
      const { result } = mountComposable('cluster-1', ['bad-node'])
      result.startPolling()
      await flushPromises()

      expect(result.pollingProgress.value.state).toBe('retrying')
      expect(result.pollingProgress.value.failedNodes).toContain('bad-node')
      expect(result.pollingProgress.value.retryingNodes).toContain('bad-node')
    })

    test('updates lastUpdated after successful cycle', async () => {
      vi.useFakeTimers()
      const { result } = mountComposable('cluster-1', ['node-1'])
      expect(result.pollingProgress.value.lastUpdated).toBeNull()

      result.startPolling()
      await flushPromises()

      expect(result.pollingProgress.value.lastUpdated).toBeInstanceOf(Date)
    })

    test('does not call getNodeStats when nodeNames is empty', async () => {
      vi.useFakeTimers()
      const { result } = mountComposable('cluster-1', [])
      result.startPolling()
      await flushPromises()

      expect(getNodeStatsMock).not.toHaveBeenCalled()
    })

    test('pollingProgress state is "polling" immediately after startPolling', async () => {
      vi.useFakeTimers()
      // Make getNodeStats take time so we can observe 'polling' state
      getNodeStatsMock.mockImplementation(() =>
        new Promise(resolve => setTimeout(() => resolve(makeNodeStats('node-1')), 500))
      )

      const { result } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      // State is set to 'polling' synchronously at start of runPollingCycle
      expect(result.pollingProgress.value.state).toBe('polling')
    })

    test('schedules recurring polling via setTimeout chain', async () => {
      vi.useFakeTimers()
      const { result } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      await flushPromises()

      const callsAfterFirst = getNodeStatsMock.mock.calls.length
      expect(callsAfterFirst).toBeGreaterThan(0)

      // Advance one full interval (60 seconds) and flush
      vi.advanceTimersByTime(60_000)
      await flushPromises()

      expect(getNodeStatsMock.mock.calls.length).toBeGreaterThan(callsAfterFirst)
    })

    test('increases interval for slow cycles (>60s → ceil+60s)', async () => {
      vi.useFakeTimers()
      // Cycle takes 72s
      getNodeStatsMock.mockImplementation(() =>
        new Promise(r => setTimeout(() => r(makeNodeStats('node-1')), 72_000))
      )
      const { result } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      await vi.advanceTimersByTimeAsync(72_000) // complete first cycle

      const callsAfterFirst = getNodeStatsMock.mock.calls.length
      // 60s later — NOT enough (interval = 180s)
      await vi.advanceTimersByTimeAsync(60_000)
      expect(getNodeStatsMock.mock.calls.length).toBe(callsAfterFirst)
      // 180s total after cycle end → triggers
      await vi.advanceTimersByTimeAsync(120_000)
      expect(getNodeStatsMock.mock.calls.length).toBeGreaterThan(callsAfterFirst)
    })
  })

  // ── stopPolling ─────────────────────────

  describe('stopPolling', () => {
    test('clears the polling timeout', async () => {
      vi.useFakeTimers()
      const clearTimeoutSpy = vi.spyOn(global, 'clearTimeout')
      const { result } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      await flushPromises()  // first cycle completes, setTimeout scheduled
      result.stopPolling()

      expect(clearTimeoutSpy).toHaveBeenCalled()
      clearTimeoutSpy.mockRestore()
    })

    test('stops recurring polling (no more getNodeStats calls after stop)', async () => {
      vi.useFakeTimers()
      const { result } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      await flushPromises()
      const callsAfterFirst = getNodeStatsMock.mock.calls.length

      result.stopPolling()
      vi.advanceTimersByTime(60_000)
      await flushPromises()

      // No additional calls after stop
      expect(getNodeStatsMock.mock.calls.length).toBe(callsAfterFirst)
    })
  })

  // ── onUnmounted ─────────────────────────

  describe('onUnmounted', () => {
    test('calls stopPolling when component unmounts (no timer leak)', async () => {
      vi.useFakeTimers()
      const clearTimeoutSpy = vi.spyOn(global, 'clearTimeout')
      const { result, wrapper } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      await flushPromises()  // first cycle completes, setTimeout scheduled

      wrapper.unmount()

      expect(clearTimeoutSpy).toHaveBeenCalled()
      clearTimeoutSpy.mockRestore()
    })

    test('no getNodeStats calls after unmount', async () => {
      vi.useFakeTimers()
      const { result, wrapper } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      await flushPromises()
      const callsBeforeUnmount = getNodeStatsMock.mock.calls.length

      wrapper.unmount()
      vi.advanceTimersByTime(60_000)
      await flushPromises()

      expect(getNodeStatsMock.mock.calls.length).toBe(callsBeforeUnmount)
    })
  })

  // ── watch(nodeNames) ────────────────────

  describe('watch(nodeNames)', () => {
    test('restarts polling when nodeNames change while polling is active', async () => {
      vi.useFakeTimers()
      const { result, nodeNamesRef } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      await flushPromises()

      const callsBefore = getNodeStatsMock.mock.calls.length

      // Add a new node
      nodeNamesRef.value = ['node-1', 'node-2']
      await nextTick()
      await flushPromises()

      // Polling restarted — should see calls for both nodes
      expect(getNodeStatsMock.mock.calls.length).toBeGreaterThan(callsBefore)
    })

    test('does NOT restart polling if polling is not active (stopPolling already called)', async () => {
      vi.useFakeTimers()
      const { nodeNamesRef } = mountComposable('cluster-1', ['node-1'])
      // Note: startPolling is NOT called

      nodeNamesRef.value = ['node-1', 'node-2']
      await nextTick()
      await flushPromises()

      expect(getNodeStatsMock).not.toHaveBeenCalled()
    })
  })

  // ── this binding preservation ───────────

  describe('adapter.getNodeStats method binding', () => {
    test('calls getNodeStats with correct clusterId and nodeName', async () => {
      vi.useFakeTimers()
      const { result } = mountComposable('cluster-1', ['node-x'])
      result.startPolling()
      await flushPromises()

      // Verifies adapter.getNodeStats!(clusterId, nodeName) is called (preserves this)
      expect(getNodeStatsMock).toHaveBeenCalledWith('cluster-1', 'node-x')
    })
  })

  // ── aggregation ─────────────────────────

  describe('aggregation after polling cycle', () => {
    test('populates cpuTotal and ramTotal from successful results', async () => {
      vi.useFakeTimers()
      const capacityMap = new Map([
        ['node-1', { cpuNanoCores: 4_000_000_000, memoryBytes: 8 * 1024 * 1024 * 1024 }],
      ])
      const { result } = mountComposable('cluster-1', ['node-1'], capacityMap)

      result.startPolling()
      await flushPromises()

      expect(result.cpuTotal.value.capacity).toBe(4_000_000_000)
      expect(result.ramTotal.value.capacity).toBe(8 * 1024 * 1024 * 1024)
      // usageNanoCores=500_000_000, capacity=4_000_000_000 → 12.5% → rounds to 13%
      expect(result.cpuTotal.value.usagePercent).toBe(13)
    })

    test('returns empty pvcList/diskList when no PVCs/disks exceed threshold', async () => {
      vi.useFakeTimers()
      const { result } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      await flushPromises()

      // makeNodeStats returns no pods → no PVCs; disk usage 20% → below 70% threshold
      expect(result.pvcList.value).toHaveLength(0)
      expect(result.diskList.value).toHaveLength(0)
    })
  })

  // ── stale data cache ──────────────────────

  describe('stale data cache', () => {
    test('retains PVC and disk data with isStale when a node fails', async () => {
      vi.useFakeTimers()

      // Cycle 1: both nodes succeed with high usage (>70% threshold)
      getNodeStatsMock.mockImplementation((_cid: string, nodeName: string) =>
        Promise.resolve(makeNodeStatsWithPvc(nodeName, `pvc-${nodeName}`, 85))
      )
      const { result } = mountComposable('cluster-1', ['node-1', 'node-2'])
      result.startPolling()
      await flushPromises()

      expect(result.pvcList.value).toHaveLength(2)
      expect(result.diskList.value).toHaveLength(2)
      expect(result.pvcList.value.every(p => !p.isStale)).toBe(true)
      expect(result.diskList.value.every(d => !d.isStale)).toBe(true)

      // Cycle 2: node-2 fails
      getNodeStatsMock.mockImplementation((_cid: string, nodeName: string) => {
        if (nodeName === 'node-2') return Promise.reject(new Error('timeout'))
        return Promise.resolve(makeNodeStatsWithPvc(nodeName, `pvc-${nodeName}`, 85))
      })
      vi.advanceTimersByTime(60_000)
      await flushPromises()

      // node-2 data retained from cache but marked stale
      expect(result.pvcList.value).toHaveLength(2)
      expect(result.diskList.value).toHaveLength(2)

      const stalePvc = result.pvcList.value.find(p => p.name === 'pvc-node-2')
      expect(stalePvc).toBeDefined()
      expect(stalePvc!.isStale).toBe(true)

      const freshPvc = result.pvcList.value.find(p => p.name === 'pvc-node-1')
      expect(freshPvc).toBeDefined()
      expect(freshPvc!.isStale).toBeFalsy()

      const staleDisk = result.diskList.value.find(d => d.nodeName === 'node-2')
      expect(staleDisk).toBeDefined()
      expect(staleDisk!.isStale).toBe(true)

      const freshDisk = result.diskList.value.find(d => d.nodeName === 'node-1')
      expect(freshDisk).toBeDefined()
      expect(freshDisk!.isStale).toBeFalsy()
    })

    test('clears stale flag when node recovers', async () => {
      vi.useFakeTimers()

      // Cycle 1: both succeed
      getNodeStatsMock.mockImplementation((_cid: string, nodeName: string) =>
        Promise.resolve(makeNodeStatsWithPvc(nodeName, `pvc-${nodeName}`, 85))
      )
      const { result } = mountComposable('cluster-1', ['node-1', 'node-2'])
      result.startPolling()
      await flushPromises()

      // Cycle 2: node-2 fails
      getNodeStatsMock.mockImplementation((_cid: string, nodeName: string) => {
        if (nodeName === 'node-2') return Promise.reject(new Error('timeout'))
        return Promise.resolve(makeNodeStatsWithPvc(nodeName, `pvc-${nodeName}`, 85))
      })
      vi.advanceTimersByTime(60_000)
      await flushPromises()

      expect(result.diskList.value.find(d => d.nodeName === 'node-2')!.isStale).toBe(true)

      // Cycle 3: node-2 recovers
      getNodeStatsMock.mockImplementation((_cid: string, nodeName: string) =>
        Promise.resolve(makeNodeStatsWithPvc(nodeName, `pvc-${nodeName}`, 85))
      )
      vi.advanceTimersByTime(60_000)
      await flushPromises()

      // All items should be fresh (no isStale)
      expect(result.pvcList.value.every(p => !p.isStale)).toBe(true)
      expect(result.diskList.value.every(d => !d.isStale)).toBe(true)
    })

    test('retry success clears stale flag and updates pollingProgress to done', async () => {
      vi.useFakeTimers()

      // Cycle 1: both nodes succeed with high usage
      getNodeStatsMock.mockImplementation((_cid: string, nodeName: string) =>
        Promise.resolve(makeNodeStatsWithPvc(nodeName, `pvc-${nodeName}`, 85))
      )
      const { result } = mountComposable('cluster-1', ['node-1', 'node-2'])
      result.startPolling()
      await flushPromises()

      // Cycle 2: node-2 fails → state becomes 'retrying'
      getNodeStatsMock.mockImplementation((_cid: string, nodeName: string) => {
        if (nodeName === 'node-2') return Promise.reject(new Error('timeout'))
        return Promise.resolve(makeNodeStatsWithPvc(nodeName, `pvc-${nodeName}`, 85))
      })
      vi.advanceTimersByTime(60_000)
      await flushPromises()

      expect(result.pollingProgress.value.state).toBe('retrying')
      expect(result.diskList.value.find(d => d.nodeName === 'node-2')!.isStale).toBe(true)

      // Retry: node-2 recovers after 3s
      getNodeStatsMock.mockImplementation((_cid: string, nodeName: string) =>
        Promise.resolve(makeNodeStatsWithPvc(nodeName, `pvc-${nodeName}`, 85))
      )
      await vi.advanceTimersByTimeAsync(3000)

      expect(result.pollingProgress.value.state).toBe('done')
      expect(result.pollingProgress.value.failedNodes).toHaveLength(0)
      expect(result.diskList.value.every(d => !d.isStale)).toBe(true)
    })

    test('PVC stale marking correct during retry (main-cycle successes stay fresh)', async () => {
      vi.useFakeTimers()

      // Cycle 1: both succeed with high usage
      getNodeStatsMock.mockImplementation((_cid: string, nodeName: string) =>
        Promise.resolve(makeNodeStatsWithPvc(nodeName, `pvc-${nodeName}`, 85))
      )
      const { result } = mountComposable('cluster-1', ['node-1', 'node-2'])
      result.startPolling()
      await flushPromises()

      // Cycle 2: node-2 fails
      getNodeStatsMock.mockImplementation((_cid: string, nodeName: string) => {
        if (nodeName === 'node-2') return Promise.reject(new Error('timeout'))
        return Promise.resolve(makeNodeStatsWithPvc(nodeName, `pvc-${nodeName}`, 85))
      })
      vi.advanceTimersByTime(60_000)
      await flushPromises()

      // Retry fires, node-2 still fails
      await vi.advanceTimersByTimeAsync(3000)

      // node-1 PVC should NOT be stale (data in cache from main cycle)
      const freshPvc = result.pvcList.value.find(p => p.name === 'pvc-node-1')
      expect(freshPvc).toBeDefined()
      expect(freshPvc!.isStale).toBeFalsy()

      // node-2 PVC should be stale
      const stalePvc = result.pvcList.value.find(p => p.name === 'pvc-node-2')
      expect(stalePvc).toBeDefined()
      expect(stalePvc!.isStale).toBe(true)
    })

    test('stopPolling disposes retry queue (no retry after stop)', async () => {
      vi.useFakeTimers()
      getNodeStatsMock.mockRejectedValue(new Error('timeout'))
      const { result } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      await flushPromises()

      const callsAfterStart = getNodeStatsMock.mock.calls.length
      result.stopPolling()

      // Advance past retry timer — no more calls
      vi.advanceTimersByTime(10_000)
      await flushPromises()
      expect(getNodeStatsMock.mock.calls.length).toBe(callsAfterStart)
    })

    test('prunes cache when node removed from nodeNames', async () => {
      vi.useFakeTimers()

      getNodeStatsMock.mockImplementation((_cid: string, nodeName: string) =>
        Promise.resolve(makeNodeStatsWithPvc(nodeName, `pvc-${nodeName}`, 85))
      )
      const { result, nodeNamesRef } = mountComposable('cluster-1', ['node-1', 'node-2'])
      result.startPolling()
      await flushPromises()

      expect(result.diskList.value).toHaveLength(2)

      // Remove node-2 from cluster
      nodeNamesRef.value = ['node-1']
      await nextTick()
      await flushPromises()

      // node-2 data should be gone (pruned from cache, not stale)
      expect(result.diskList.value).toHaveLength(1)
      expect(result.diskList.value[0].nodeName).toBe('node-1')
      expect(result.pvcList.value).toHaveLength(1)
      expect(result.pvcList.value[0].name).toBe('pvc-node-1')
    })
  })

  // ── startPolling SWR (anti-flicker on same-cluster re-subscribe) ──
  //
  // A restart against the SAME cluster (subscription-gate flap, node add/remove, manual
  // refresh) must NOT blank CPU/RAM/Storage — else the dashboard flickers on every restart.
  // Only a real cluster change zeroes the refs (no cross-cluster bleed).
  describe('startPolling SWR (anti-flicker)', () => {
    test('same-cluster restart does NOT blank stats (retains until fresh data lands)', async () => {
      vi.useFakeTimers()
      const capacityMap = new Map([
        ['node-1', { cpuNanoCores: 4_000_000_000, memoryBytes: 8 * 1024 * 1024 * 1024 }],
      ])
      const { result } = mountComposable('cluster-1', ['node-1'], capacityMap)
      result.startPolling()
      await flushPromises()
      const cpuBefore = result.cpuTotal.value.usage
      expect(cpuBefore).toBeGreaterThan(0)

      // Re-subscribe against the SAME cluster — synchronously (before the new cycle resolves)
      // the last-known-good CPU must still be visible.
      result.startPolling()
      expect(result.cpuTotal.value.usage).toBe(cpuBefore)
      await flushPromises()
    })

    test('cluster change zeroes stats (no cross-cluster bleed)', async () => {
      vi.useFakeTimers()
      const capacityMap = new Map([
        ['node-1', { cpuNanoCores: 4_000_000_000, memoryBytes: 8 * 1024 * 1024 * 1024 }],
      ])
      const { result, clusterIdRef } = mountComposable('cluster-1', ['node-1'], capacityMap)
      result.startPolling()
      await flushPromises()
      expect(result.cpuTotal.value.usage).toBeGreaterThan(0)

      clusterIdRef.value = 'cluster-2'
      result.startPolling()
      // synchronously blanked before cluster-2's first cycle completes
      expect(result.cpuTotal.value.usage).toBe(0)
      expect(result.diskSummary.value.total).toBe(0)
      await flushPromises()
    })
  })

  // ── reactive capacity re-aggregate (fresh-cluster metrics race) ──
  //
  // On a fresh cluster the first GetNodeStats poll (usage) completes before the nodes-watch
  // metrics enricher delivers cpu/memory allocatable, so that cycle aggregates capacity=0 and
  // CPU/RAM render "no metrics". When capacity lands afterwards, CPU/RAM must recompute from the
  // CACHED usage WITHOUT waiting for the next poll (else "—" sticks for 60s+ / until remount).
  describe('reactive capacity re-aggregate', () => {
    test('recomputes CPU/RAM when capacity arrives after the first poll (no new poll)', async () => {
      vi.useFakeTimers()
      // Start with an EMPTY capacity map — enricher hasn't delivered allocatable yet.
      const { result, nodeCapacityMapRef } = mountComposable('cluster-1', ['node-1'], new Map())
      result.startPolling()
      await flushPromises()
      // First cycle: usage cached, capacity still 0 → gauges would show "no metrics".
      expect(result.cpuTotal.value.capacity).toBe(0)
      const pollCallsAfterFirst = getNodeStatsMock.mock.calls.length

      // Capacity arrives (enricher MODIFIED) → new map reference.
      nodeCapacityMapRef.value = new Map([
        ['node-1', { cpuNanoCores: 4_000_000_000, memoryBytes: 8 * 1024 * 1024 * 1024 }],
      ])
      await nextTick()

      // CPU/RAM recomputed from cached usage — no extra GetNodeStats poll fired.
      expect(result.cpuTotal.value.capacity).toBe(4_000_000_000)
      expect(result.cpuTotal.value.usagePercent).toBe(13)  // 500e6 / 4e9 = 12.5% → 13
      expect(result.ramTotal.value.capacity).toBe(8 * 1024 * 1024 * 1024)
      expect(getNodeStatsMock.mock.calls.length).toBe(pollCallsAfterFirst)
    })

    test('does nothing before the first poll (no cached usage yet)', async () => {
      vi.useFakeTimers()
      const { result, nodeCapacityMapRef } = mountComposable('cluster-1', ['node-1'], new Map())
      // No startPolling → nodeStatsCache empty.
      nodeCapacityMapRef.value = new Map([
        ['node-1', { cpuNanoCores: 4_000_000_000, memoryBytes: 8 * 1024 * 1024 * 1024 }],
      ])
      await nextTick()
      // Guard: without cached usage the gauges stay at their initial empty state (no phantom 0%).
      expect(result.cpuTotal.value.capacity).toBe(0)
    })
  })

  // ── kick() — non-destructive immediate re-poll ──
  //
  // kick() is the orchestrator-driven primitive used on a green ClusterUpdate
  // after sign-in-expiry resume: drop the active per-node GetNodeStats backoff
  // and re-poll AT ONCE, WITHOUT blanking the visible CPU/RAM (the contrast with
  // startPolling, which zeroes the cache). Backoff reset is delegated to
  // runPollingCycle's existing retryQueue.cancel(); overlap is prevented by its
  // isPollingInProgress guard.
  describe('kick() — non-destructive immediate re-poll', () => {
    test('clears the pending pollTimer and forces an immediate runPollingCycle', async () => {
      vi.useFakeTimers()
      const { result } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      await flushPromises()         // first cycle completes → next cycle's setTimeout pending
      getNodeStatsMock.mockClear()  // ignore the startPolling cycle's calls

      result.kick()
      await flushPromises()
      // (a) "forces an immediate poll": a fresh GetNodeStats poll ran AT ONCE.
      const callsRightAfterKick = getNodeStatsMock.mock.calls.length
      expect(callsRightAfterKick).toBeGreaterThan(0)
      // (b) "clears the pending pollTimer": the pre-kick timer was cancelled, so
      //     crossing the original interval fires only the kick's re-scheduled
      //     cycle, not the stale one + the kick's (no double-fire / timer leak).
      getNodeStatsMock.mockClear()
      await vi.advanceTimersByTimeAsync(60_000)
      expect(getNodeStatsMock.mock.calls.length).toBeLessThanOrEqual(callsRightAfterKick)
    })

    test('does NOT blank the stats cache (cpu/ram/pvc/disk stay populated)', async () => {
      vi.useFakeTimers()
      const capacityMap = new Map([
        ['node-1', { cpuNanoCores: 4_000_000_000, memoryBytes: 8 * 1024 * 1024 * 1024 }],
      ])
      const { result } = mountComposable('cluster-1', ['node-1'], capacityMap)
      result.startPolling()
      await flushPromises()
      const cpuBefore = result.cpuTotal.value.usage
      expect(cpuBefore).toBeGreaterThan(0)

      result.kick()  // before the in-flight poll resolves…
      // …the previously-aggregated cache is still visible (no zeroing like startPolling)
      expect(result.cpuTotal.value.usage).toBe(cpuBefore)
      await flushPromises()
    })

    test('is a no-op while a cycle is already in progress (isPollingInProgress guard)', async () => {
      vi.useFakeTimers()
      let resolvePoll: (v: unknown) => void = () => {}
      getNodeStatsMock.mockImplementation(() => new Promise((r) => { resolvePoll = r }))
      const { result } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()       // first cycle starts and HANGS (unresolved)
      await Promise.resolve()
      const callsAfterStart = getNodeStatsMock.mock.calls.length

      result.kick()               // lands mid-cycle → guarded out
      expect(getNodeStatsMock.mock.calls.length).toBe(callsAfterStart)
      resolvePoll(makeNodeStats('node-1'))
      await flushPromises()
    })

    test('resets the per-node retry backoff (retryQueue.cancel via runPollingCycle)', async () => {
      vi.useFakeTimers()
      // Drive a failure so a retry is enqueued (state === 'retrying'), then kick()
      // and assert the next cycle starts from a clean backoff.
      getNodeStatsMock.mockRejectedValueOnce(new Error('401'))
        .mockResolvedValue(makeNodeStats('node-1'))
      const { result } = mountComposable('cluster-1', ['node-1'])
      result.startPolling()
      await flushPromises()
      expect(result.pollingProgress.value.state).toBe('retrying')

      result.kick()
      await flushPromises()
      // (1) fresh cycle started — state leaves 'retrying' (runPollingCycle ran retryQueue.cancel())
      expect(result.pollingProgress.value.state).toBe('done')
      // (2) the old 3s retry tier is dead — no stale retry poll fires after the kick's cycle.
      getNodeStatsMock.mockClear()
      await vi.advanceTimersByTimeAsync(3000)
      expect(getNodeStatsMock).not.toHaveBeenCalled()
    })
  })
})
