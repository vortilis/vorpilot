/**
 * useHealthNodes.test.ts — Unit tests for useHealthNodes composable.
 *
 * Tests cover:
 * - nodeSummary: dynamic STATUS column lookup via tableDefinition
 * - podSummary: ResourceRow → RawPodData → countPodsByPhase mapping
 * - nodeNames: extraction from nodes cache slot
 * - nodeCapacityMap: metric parsing from structuredData.metrics
 * - nodeRequestsMap: cpu_requests/memory_requests parsing from structuredData.metrics
 * - connectionHealth: null when not connected, worst-of-two slots
 * - start/stop: subscription lifecycle and cache registration
 * - handleStreamEnd: cancelBulkSync with captured clusterId + reconnect
 * - scheduleReconnect: identity guard (contextStore pattern)
 * - Generation counter: stale callback protection
 * - onUnmounted: cleanup via stop()
 */
import { describe, test, expect, beforeEach, vi, afterEach } from 'vitest'
import { ref, defineComponent } from 'vue'
import { mount } from '@vue/test-utils'

// ──────────────────────────────────────────
// Mocks — factories use vi.fn() directly inside mock factory (hoisting-safe)
// ──────────────────────────────────────────

const watchResourcesMock = vi.fn()
const getResourceSlotMock = vi.fn()
const getSlotIfExistsMock = vi.fn()
const setSlotSubscriptionMock = vi.fn()
const releaseSlotSubscriptionMock = vi.fn()
const cancelBulkSyncMock = vi.fn()
const handleGenericCellsEventMock = vi.fn()

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    watchResources: (...args: unknown[]) => watchResourcesMock(...args),
  }),
}))

vi.mock('@/stores/clusterCache', () => ({
  useClusterCacheStore: () => ({
    cacheVersion: ref(0),
    getResourceSlot: (...args: unknown[]) => getResourceSlotMock(...args),
    getSlotIfExists: (...args: unknown[]) => getSlotIfExistsMock(...args),
    setSlotSubscription: (...args: unknown[]) => setSlotSubscriptionMock(...args),
    releaseSlotSubscription: (...args: unknown[]) => releaseSlotSubscriptionMock(...args),
    cancelBulkSync: (...args: unknown[]) => cancelBulkSyncMock(...args),
  }),
}))

vi.mock('@/config/resourceEventHandlers', () => ({
  handleGenericCellsEvent: (...args: unknown[]) => handleGenericCellsEventMock(...args),
}))

// ──────────────────────────────────────────
// Import AFTER mocks
// ──────────────────────────────────────────
import { useHealthNodes } from '../useHealthNodes'

// ──────────────────────────────────────────
// Helpers
// ──────────────────────────────────────────

/** Mount composable in Vue setup context so lifecycle hooks register. */
function mountComposable(clusterId: string = 'cluster-1') {
  const clusterIdRef = ref(clusterId)
  let result: ReturnType<typeof useHealthNodes> | undefined
  const wrapper = mount(defineComponent({
    setup() {
      result = useHealthNodes(clusterIdRef)
      return {}
    },
    template: '<div />',
  }))
  return { result: result!, wrapper, clusterIdRef }
}

/** Build a minimal slot for getSlotIfExists. */
function makeSlot(
  data: unknown[] | null,
  connectionHealth: 'live' | 'reconnecting' | 'error' | null = 'live',
  columns?: { name: string }[]
) {
  return {
    data,
    connectionHealth,
    tableDefinition: columns ? { columns } : undefined,
  }
}

// ──────────────────────────────────────────
// Tests
// ──────────────────────────────────────────

describe('useHealthNodes', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    watchResourcesMock.mockReturnValue(vi.fn())
    getSlotIfExistsMock.mockReturnValue(null)
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  // ── nodeSummary ─────────────────────────

  describe('nodeSummary', () => {
    test('counts Ready nodes via dynamic STATUS column lookup from tableDefinition', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('nodes')) {
          return makeSlot(
            [
              { name: 'node-1', cells: ['node-1', 'Ready'], structuredData: undefined },
              { name: 'node-2', cells: ['node-2', 'NotReady'], structuredData: undefined },
              { name: 'node-3', cells: ['node-3', 'Ready'], structuredData: undefined },
            ],
            'live',
            [{ name: 'NAME' }, { name: 'STATUS' }]  // STATUS at index 1
          )
        }
        return null
      })

      const { result } = mountComposable()
      expect(result.nodeSummary.value.ready).toBe(2)
      expect(result.nodeSummary.value.total).toBe(3)
    })

    test('returns ready=0 when tableDefinition is missing', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('nodes')) {
          return makeSlot(
            [{ name: 'node-1', cells: ['node-1', 'Ready'], structuredData: undefined }],
            'live',
            undefined  // no tableDefinition
          )
        }
        return null
      })

      const { result } = mountComposable()
      expect(result.nodeSummary.value.ready).toBe(0)
      expect(result.nodeSummary.value.total).toBe(1)
    })

    test('returns { ready: 0, total: 0 } when slot has no data', () => {
      getSlotIfExistsMock.mockReturnValue(null)
      const { result } = mountComposable()
      expect(result.nodeSummary.value).toEqual({ ready: 0, total: 0 })
    })
  })

  // ── podSummary ──────────────────────────

  describe('podSummary', () => {
    test('maps ResourceRow → countPodsByPhase correctly', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('pods')) {
          return makeSlot([
            { name: 'pod-running', namespace: 'default', cells: [], structuredData: { status: { phase: 'Running', containerStatuses: [] } } },
            { name: 'pod-pending', namespace: 'default', cells: [], structuredData: { status: { phase: 'Pending', containerStatuses: [] } } },
            { name: 'pod-failed', namespace: 'default', cells: [], structuredData: { status: { phase: 'Failed', containerStatuses: [] } } },
            {
              name: 'pod-crash', namespace: 'default', cells: [],
              structuredData: {
                status: {
                  phase: 'Running',
                  containerStatuses: [
                    { name: 'app', state: { waiting: { reason: 'CrashLoopBackOff' } }, restartCount: 5 },
                  ],
                },
              },
            },
          ])
        }
        return null
      })

      const { result } = mountComposable()
      const summary = result.podSummary.value
      expect(summary.running).toBe(2)  // phase=Running (includes crash-looping)
      expect(summary.pending).toBe(1)
      expect(summary.failed).toBe(1)
      expect(summary.crashLooping).toHaveLength(1)
      expect(summary.crashLooping[0].name).toBe('pod-crash')
      expect(summary.crashLooping[0].restartCount).toBe(5)
    })

    test('returns empty summary when pods slot has no data', () => {
      getSlotIfExistsMock.mockReturnValue(null)
      const { result } = mountComposable()
      expect(result.podSummary.value).toEqual({
        running: 0, pending: 0, failed: 0, crashLooping: [], pendingPods: [], podsCapacity: 0,
      })
    })

    test('podsCapacity sums pods_capacity across node rows (cluster pod ceiling)', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('nodes')) {
          return makeSlot([
            { name: 'node-1', cells: [], structuredData: { metrics: { pods_capacity: 110 } } },
            { name: 'node-2', cells: [], structuredData: { metrics: { pods_capacity: 250 } } },
            { name: 'node-3', cells: [], structuredData: { metrics: {} } },  // missing → skipped
          ])
        }
        return null
      })
      const { result } = mountComposable()
      expect(result.podSummary.value.podsCapacity).toBe(360)
    })
  })

  // ── nodeNames ───────────────────────────

  describe('nodeNames', () => {
    test('extracts row.name from nodes cache slot', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('nodes')) {
          return makeSlot([
            { name: 'node-a', cells: [], structuredData: undefined },
            { name: 'node-b', cells: [], structuredData: undefined },
          ])
        }
        return null
      })

      const { result } = mountComposable()
      expect(result.nodeNames.value).toEqual(['node-a', 'node-b'])
    })

    test('returns empty array when slot has no data', () => {
      getSlotIfExistsMock.mockReturnValue(null)
      const { result } = mountComposable()
      expect(result.nodeNames.value).toEqual([])
    })
  })

  // ── nodeCapacityMap ─────────────────────

  describe('nodeCapacityMap', () => {
    test('parses cpu_allocatable/memory_allocatable from structuredData.metrics', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('nodes')) {
          return makeSlot([
            {
              name: 'node-x', cells: [],
              structuredData: { metrics: { cpu_allocatable: '2000m', memory_allocatable: '4Gi' } },
            },
          ])
        }
        return null
      })

      const { result } = mountComposable()
      const cap = result.nodeCapacityMap.value.get('node-x')
      expect(cap).toBeDefined()
      // parseCpuValue('2000m') = 2000 millicores × 1_000_000 = 2_000_000_000 nanoCores
      expect(cap!.cpuNanoCores).toBe(2_000_000_000)
      // parseMemValue('4Gi') = 4 × 1024^3 bytes
      expect(cap!.memoryBytes).toBe(4 * 1024 * 1024 * 1024)
    })

    test('returns empty Map when slot has no data', () => {
      getSlotIfExistsMock.mockReturnValue(null)
      const { result } = mountComposable()
      expect(result.nodeCapacityMap.value.size).toBe(0)
    })

    test('skips rows where parseCpuValue/parseMemValue return null (sentinel values)', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('nodes')) {
          return makeSlot([
            {
              name: 'node-unknown', cells: [],
              structuredData: { metrics: { cpu_allocatable: '<unknown>', memory_allocatable: '<none>' } },
            },
          ])
        }
        return null
      })

      const { result } = mountComposable()
      expect(result.nodeCapacityMap.value.size).toBe(0)
    })

    test('skips rows without metrics data', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('nodes')) {
          return makeSlot([
            { name: 'node-no-metrics', cells: [], structuredData: undefined },
          ])
        }
        return null
      })

      const { result } = mountComposable()
      expect(result.nodeCapacityMap.value.size).toBe(0)
    })
  })

  // ── nodeRequestsMap ─────────────────────

  describe('nodeRequestsMap', () => {
    test('parses cpu_requests/memory_requests from structuredData.metrics', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('nodes')) {
          return makeSlot([
            {
              name: 'node-y', cells: [],
              structuredData: { metrics: { cpu_requests: '1500m', memory_requests: '2Gi' } },
            },
          ])
        }
        return null
      })

      const { result } = mountComposable()
      const req = result.nodeRequestsMap.value.get('node-y')
      expect(req).toBeDefined()
      // parseCpuValue('1500m') = 1500 millicores × 1_000_000 = 1_500_000_000 nanoCores
      expect(req!.cpuNanoCores).toBe(1_500_000_000)
      // parseMemValue('2Gi') = 2 × 1024^3 bytes
      expect(req!.memoryBytes).toBe(2 * 1024 * 1024 * 1024)
    })

    test('returns empty Map when slot has no data', () => {
      getSlotIfExistsMock.mockReturnValue(null)
      const { result } = mountComposable()
      expect(result.nodeRequestsMap.value.size).toBe(0)
    })

    test('skips rows where parseCpuValue/parseMemValue return null (sentinel values)', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('nodes')) {
          return makeSlot([
            {
              name: 'node-bad', cells: [],
              structuredData: { metrics: { cpu_requests: '<unknown>', memory_requests: '<none>' } },
            },
          ])
        }
        return null
      })

      const { result } = mountComposable()
      expect(result.nodeRequestsMap.value.size).toBe(0)
    })

    test('skips rows without metrics data', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('nodes')) {
          return makeSlot([
            { name: 'node-empty', cells: [], structuredData: undefined },
          ])
        }
        return null
      })

      const { result } = mountComposable()
      expect(result.nodeRequestsMap.value.size).toBe(0)
    })

    test('skips rows where only cpu_requests is present (missing memory_requests)', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('nodes')) {
          return makeSlot([
            {
              name: 'node-partial', cells: [],
              structuredData: { metrics: { cpu_requests: '500m' } },
            },
          ])
        }
        return null
      })

      const { result } = mountComposable()
      expect(result.nodeRequestsMap.value.size).toBe(0)
    })

    test('multiple nodes populate map correctly', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => {
        if (slotKey.includes('nodes')) {
          return makeSlot([
            {
              name: 'node-1', cells: [],
              structuredData: { metrics: { cpu_requests: '2000m', memory_requests: '4Gi' } },
            },
            {
              name: 'node-2', cells: [],
              structuredData: { metrics: { cpu_requests: '3000m', memory_requests: '6Gi' } },
            },
          ])
        }
        return null
      })

      const { result } = mountComposable()
      expect(result.nodeRequestsMap.value.size).toBe(2)
      expect(result.nodeRequestsMap.value.get('node-1')!.cpuNanoCores).toBe(2_000_000_000)
      expect(result.nodeRequestsMap.value.get('node-2')!.cpuNanoCores).toBe(3_000_000_000)
      expect(result.nodeRequestsMap.value.get('node-2')!.memoryBytes).toBe(6 * 1024 * 1024 * 1024)
    })
  })

  // ── connectionHealth ────────────────────

  describe('connectionHealth', () => {
    test('returns null when both slots are null (not yet connected)', () => {
      getSlotIfExistsMock.mockReturnValue(null)
      const { result } = mountComposable()
      expect(result.connectionHealth.value).toBeNull()
    })

    test('returns null when both slots have connectionHealth null', () => {
      getSlotIfExistsMock.mockReturnValue({ data: null, connectionHealth: null })
      const { result } = mountComposable()
      expect(result.connectionHealth.value).toBeNull()
    })

    test('returns "error" when nodes slot has error', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => ({
        data: null,
        connectionHealth: slotKey.includes('nodes') ? 'error' : 'live',
      }))
      const { result } = mountComposable()
      expect(result.connectionHealth.value).toBe('error')
    })

    test('returns "reconnecting" when nodes slot is reconnecting (no error)', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => ({
        data: null,
        connectionHealth: slotKey.includes('nodes') ? 'reconnecting' : 'live',
      }))
      const { result } = mountComposable()
      expect(result.connectionHealth.value).toBe('reconnecting')
    })

    test('returns "live" when both slots are live', () => {
      getSlotIfExistsMock.mockReturnValue({ data: null, connectionHealth: 'live' })
      const { result } = mountComposable()
      expect(result.connectionHealth.value).toBe('live')
    })

    // An RBAC refusal is not a connection problem
    test('a refused nodes slot is listed in deniedKinds and left out of connectionHealth', () => {
      getSlotIfExistsMock.mockImplementation((_c: string, slotKey: string) => (slotKey.includes('nodes')
        ? { data: [], connectionHealth: 'error', lastError: { code: 'PERMISSION_DENIED', message: 'nodes is forbidden', isRetryable: false } }
        : { data: [], connectionHealth: 'live' }))
      const { result } = mountComposable()
      expect(result.deniedKinds.value).toEqual(['Nodes'])
      expect(result.connectionHealth.value).toBe('live')
    })
  })

  describe('stream end after a refusal', () => {
    test('a terminal error is not reconnected; a retryable end is', () => {
      vi.useFakeTimers()
      const { result } = mountComposable()
      result.start()
      const onEndNodes = watchResourcesMock.mock.calls[0][2] as (reason: 'error' | 'closed') => void
      watchResourcesMock.mockClear()

      getSlotIfExistsMock.mockReturnValue({ data: [], connectionHealth: 'error', lastError: { code: 'PERMISSION_DENIED', message: 'x', isRetryable: false } })
      onEndNodes('closed')
      vi.advanceTimersByTime(2_000)
      expect(watchResourcesMock).not.toHaveBeenCalled()

      getSlotIfExistsMock.mockReturnValue({ data: [], connectionHealth: 'reconnecting', lastError: null })
      onEndNodes('error')
      vi.advanceTimersByTime(1_000)
      expect(watchResourcesMock).toHaveBeenCalledTimes(2)
    })
  })

  // ── start / stop ────────────────────────

  describe('start / stop', () => {
    test('start() registers nodes and pods slots and subscriptions', () => {
      const { result } = mountComposable()
      result.start()

      expect(getResourceSlotMock).toHaveBeenCalledWith('cluster-1', 'core/v1/nodes/cluster')
      expect(getResourceSlotMock).toHaveBeenCalledWith('cluster-1', 'core/v1/pods/ns:*')
      expect(watchResourcesMock).toHaveBeenCalledTimes(2)
      expect(setSlotSubscriptionMock).toHaveBeenCalledTimes(2)
    })

    test('stop() calls unsub functions for both streams', () => {
      const unsubNodes = vi.fn()
      const unsubPods = vi.fn()
      watchResourcesMock.mockReturnValueOnce(unsubNodes).mockReturnValueOnce(unsubPods)

      const { result } = mountComposable()
      result.start()
      result.stop()

      expect(unsubNodes).toHaveBeenCalled()
      expect(unsubPods).toHaveBeenCalled()
    })

    test('stop() hands both slots back with the handles it registered', () => {
      const unsubNodes = vi.fn()
      const unsubPods = vi.fn()
      watchResourcesMock.mockReturnValueOnce(unsubNodes).mockReturnValueOnce(unsubPods)

      const { result } = mountComposable('cluster-a')
      result.start()
      result.stop()

      expect(releaseSlotSubscriptionMock).toHaveBeenCalledWith('cluster-a', 'core/v1/nodes/cluster', unsubNodes)
      expect(releaseSlotSubscriptionMock).toHaveBeenCalledWith('cluster-a', 'core/v1/pods/ns:*', unsubPods)
      releaseSlotSubscriptionMock.mockClear()
      result.stop()
      expect(releaseSlotSubscriptionMock).not.toHaveBeenCalled()
    })

    test('hold() claims the cached slots with placeholders; start() replaces them, stop() releases', () => {
      getSlotIfExistsMock.mockImplementation((_id: string, key: string) =>
        key === 'core/v1/pods/ns:*' ? { data: [{ uid: 'p' }] } : undefined)
      const { result } = mountComposable('cluster-a')

      result.hold()
      expect(watchResourcesMock).not.toHaveBeenCalled()
      expect(setSlotSubscriptionMock).toHaveBeenCalledTimes(1) // only the cached pods slot
      const [, key, placeholder] = setSlotSubscriptionMock.mock.calls[0]
      expect(key).toBe('core/v1/pods/ns:*')

      result.stop()
      expect(releaseSlotSubscriptionMock).toHaveBeenCalledWith('cluster-a', 'core/v1/pods/ns:*', placeholder)
      getSlotIfExistsMock.mockReset()
    })

    test('a pause keeps the slots; a restart on the same cluster re-registers without releasing', () => {
      const first = [vi.fn(), vi.fn()]
      const second = [vi.fn(), vi.fn()]
      watchResourcesMock
        .mockReturnValueOnce(first[0]).mockReturnValueOnce(first[1])
        .mockReturnValueOnce(second[0]).mockReturnValueOnce(second[1])

      const { result } = mountComposable('cluster-a')
      result.start()
      result.stop(false) // gate closed
      expect(first[0]).toHaveBeenCalled()
      expect(releaseSlotSubscriptionMock).not.toHaveBeenCalled()

      result.start() // gate open again
      expect(releaseSlotSubscriptionMock).not.toHaveBeenCalled()

      result.stop()
      expect(releaseSlotSubscriptionMock).toHaveBeenCalledWith('cluster-a', 'core/v1/nodes/cluster', second[0])
      expect(releaseSlotSubscriptionMock).toHaveBeenCalledWith('cluster-a', 'core/v1/pods/ns:*', second[1])
    })
  })

  // ── handleStreamEnd / scheduleReconnect ─

  describe('handleStreamEnd + scheduleReconnect', () => {
    test('calls cancelBulkSync with captured clusterId on stream end', () => {
      vi.useFakeTimers()
      const { result } = mountComposable('cluster-captured')
      result.start()

      // Nodes stream end callback is the 3rd argument to first watchResources call
      const onStreamEnd = watchResourcesMock.mock.calls[0][2] as (reason: 'error' | 'closed') => void
      onStreamEnd('error')

      expect(cancelBulkSyncMock).toHaveBeenCalledWith('cluster-captured', 'core/v1/nodes/cluster')
    })

    test('reconnects after 1s delay', () => {
      vi.useFakeTimers()
      const { result } = mountComposable('cluster-x')
      result.start()

      const callsBefore = watchResourcesMock.mock.calls.length
      const onStreamEnd = watchResourcesMock.mock.calls[0][2] as (reason: 'error' | 'closed') => void
      onStreamEnd('closed')

      expect(watchResourcesMock.mock.calls.length).toBe(callsBefore)

      vi.advanceTimersByTime(1000)
      expect(watchResourcesMock.mock.calls.length).toBeGreaterThan(callsBefore)
    })

    test('skips reconnect if clusterId changed before timer fires (identity guard)', () => {
      vi.useFakeTimers()
      const { result, clusterIdRef } = mountComposable('cluster-old')
      result.start()

      const onStreamEnd = watchResourcesMock.mock.calls[0][2] as (reason: 'error' | 'closed') => void
      const callsBefore = watchResourcesMock.mock.calls.length

      onStreamEnd('closed')
      clusterIdRef.value = 'cluster-new'  // cluster switched before timer fires

      vi.advanceTimersByTime(1000)
      // identity guard: 'cluster-old' !== 'cluster-new' → no reconnect
      expect(watchResourcesMock.mock.calls.length).toBe(callsBefore)
    })
  })

  // ── stale callback protection ───────────

  describe('generation counter (stale callback protection)', () => {
    test('ignores event callbacks from stale subscriptions after stop()', () => {
      const capturedCallbacks: Array<(e: unknown) => void> = []
      watchResourcesMock.mockImplementation((_req: unknown, cb: (e: unknown) => void) => {
        capturedCallbacks.push(cb)
        return vi.fn()
      })

      const { result } = mountComposable()
      result.start()
      result.stop()  // increments subscriptionGen — all captured callbacks become stale

      // Fire event callback from stale subscription
      if (capturedCallbacks.length > 0) {
        capturedCallbacks[0]({ type: 'MODIFIED' })
      }

      // handleGenericCellsEvent must NOT be called for stale callbacks
      expect(handleGenericCellsEventMock).not.toHaveBeenCalled()
    })
  })

  // ── onUnmounted ─────────────────────────

  describe('onUnmounted', () => {
    test('calls stop() (unsubscribes streams) when component unmounts', () => {
      const unsubNodes = vi.fn()
      const unsubPods = vi.fn()
      watchResourcesMock.mockReturnValueOnce(unsubNodes).mockReturnValueOnce(unsubPods)

      const { result, wrapper } = mountComposable()
      result.start()

      wrapper.unmount()

      expect(unsubNodes).toHaveBeenCalled()
      expect(unsubPods).toHaveBeenCalled()
    })
  })
})
