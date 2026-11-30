/**
 * clustersStore.validationProgress.test.ts — coverage for the VALIDATION_PROGRESS
 * branch of handleClusterEvent.
 *
 * The branch has four distinguishable input shapes and two independent outputs:
 *
 *   INPUTS                          OUTPUTS
 *   ─────────────────────────────   ────────────────────────────────────────
 *   in-flight  (total>0)            validationPassActive + validationProgress
 *   terminal   (finished)             — the spinner row, EPHEMERAL
 *   empty pass (total=0, skip=0)    lastPassSkipped
 *   all-skipped(total=0, skip>0)      — the footer badge, STICKY
 *
 * The pairing is the whole point: the two outputs have different
 * lifetimes on purpose, because a pass ending does not undo the skip that pass
 * reported. Tests that only check the spinner would pass on a build where the
 * badge is wired to `clearValidationPass` and therefore useless.
 *
 * A third output must NOT change: the cluster list. The event carries a
 * placeholder cluster, and only the branch's early returns keep it out.
 *
 * Mock pattern mirrors clustersStore.wakeListener.test.ts: the event handler is
 * captured from the watchClusters mock rather than called directly, so what is
 * exercised is the real subscription path.
 */

import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import type { ClusterInfo, ClusterEvent, ValidationProgress } from '@/services/adapters/types'

let mockIsWailsMode = true
const mockClient = {
  listClusters: vi.fn(),
  watchClusters: vi.fn(),
  forceRevalidateClusters: vi.fn(),
}

vi.mock('@/services/scoutClient', () => ({
  isWailsMode: new Proxy({}, {
    get: () => mockIsWailsMode,
  }),
  useScoutClient: () => mockClient,
}))

vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({
    reportSubscribe: vi.fn(),
    reportEvent: vi.fn(),
    confirmUnsubscribe: vi.fn(),
  }),
}))

import { useClustersStore } from '../clustersStore'

/**
 * Build a VALIDATION_PROGRESS event. The Go emitter sends
 * ClusterEvent{Action, Progress} with no Cluster at all — the zero value
 * serialises to an object with empty fields, which the `{}` cast stands in for.
 */
function progressEvent(overrides: Partial<ValidationProgress> = {}): ClusterEvent {
  return {
    action: 'VALIDATION_PROGRESS',
    cluster: {} as ClusterInfo,
    progress: {
      done: 0,
      total: 0,
      kind: 'VALIDATION_PASS_KIND_INITIAL',
      finished: false,
      skipped: 0,
      ...overrides,
    },
  }
}

describe('clustersStore — VALIDATION_PROGRESS', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    mockIsWailsMode = true

    mockClient.listClusters.mockReset()
    mockClient.listClusters.mockResolvedValue([])
    mockClient.watchClusters.mockReset()
    mockClient.watchClusters.mockReturnValue(() => {})
    mockClient.forceRevalidateClusters.mockReset()
    mockClient.forceRevalidateClusters.mockResolvedValue(undefined)

    vi.spyOn(window, 'addEventListener').mockImplementation(() => {})
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  /** Capture the handleClusterEvent callback: watchClusters(handler, onStreamEnd) */
  function getCapturedEventHandler(): (event: ClusterEvent) => void {
    const calls = mockClient.watchClusters.mock.calls
    expect(calls.length).toBeGreaterThan(0)
    return calls[calls.length - 1][0] as (event: ClusterEvent) => void
  }

  async function initStore() {
    const store = useClustersStore()
    await store.init()
    return { store, handler: getCapturedEventHandler() }
  }

  describe('the spinner row', () => {
    test('an in-flight INITIAL pass arms the row and fills in the numbers', async () => {
      const { store, handler } = await initStore()

      handler(progressEvent({ done: 3, total: 49 }))

      expect(store.validationPassActive).toBe(true)
      expect(store.validationProgress).toEqual({ done: 3, total: 49 })
    })

    test('the terminal message drops the row', async () => {
      const { store, handler } = await initStore()
      handler(progressEvent({ done: 3, total: 49 }))

      handler(progressEvent({ done: 49, total: 49, finished: true }))

      expect(store.validationPassActive).toBe(false)
      expect(store.validationProgress).toBeNull()
    })

    test('a PERIODIC pass never arms the row', async () => {
      const { store, handler } = await initStore()

      handler(progressEvent({ done: 3, total: 49, kind: 'VALIDATION_PASS_KIND_PERIODIC' }))

      expect(store.validationPassActive).toBe(false)
      expect(store.validationProgress).toBeNull()
    })

    test('an empty pass (total=0) shows nothing rather than "0/0"', async () => {
      const { store, handler } = await initStore()

      handler(progressEvent({ done: 0, total: 0 }))

      expect(store.validationPassActive).toBe(false)
      expect(store.validationProgress).toBeNull()
    })
  })

  describe('the skipped badge', () => {
    test('a healthy pass reports zero skipped', async () => {
      const { store, handler } = await initStore()

      handler(progressEvent({ done: 3, total: 49 }))

      expect(store.lastPassSkipped).toBe(0)
    })

    test('an in-flight pass carries the skip count — no need to wait for the terminal', async () => {
      const { store, handler } = await initStore()

      handler(progressEvent({ done: 3, total: 49, skipped: 9 }))

      expect(store.lastPassSkipped).toBe(9)
      // The denominator still describes what the pass DOES: skipped is not
      // folded into total, so done/total can reach 100%.
      expect(store.validationProgress).toEqual({ done: 3, total: 49 })
    })

    test('the badge OUTLIVES the pass that reported it', async () => {
      const { store, handler } = await initStore()
      handler(progressEvent({ done: 3, total: 49, skipped: 9 }))

      handler(progressEvent({ done: 49, total: 49, skipped: 9, finished: true }))

      // The row is gone...
      expect(store.validationPassActive).toBe(false)
      expect(store.validationProgress).toBeNull()
      // ...but the skip is not. This is the point: scout's cooldown survives
      // the end of the pass, so the number describing it has to as well.
      expect(store.lastPassSkipped).toBe(9)
    })

    test('the badge survives the progress-row backstop firing', async () => {
      const { store, handler } = await initStore()
      handler(progressEvent({ done: 3, total: 49, skipped: 9 }))
      expect(store.validationPassActive).toBe(true)

      // Terminal message dropped by scout's non-blocking fan-out; 90s backstop
      // clears the row instead.
      vi.advanceTimersByTime(90_001)

      expect(store.validationPassActive).toBe(false)
      expect(store.lastPassSkipped).toBe(9)
    })

    test('a pass that skipped EVERYTHING still reports the count (total=0, skipped>0)', async () => {
      const { store, handler } = await initStore()

      // scout returns early on an empty bucket sum, so this shape arrives as ONE
      // terminal event. Read the count after both the kind filter and the
      // terminal branch have had their chance to swallow it.
      handler(progressEvent({ done: 0, total: 0, skipped: 58, finished: true }))

      expect(store.lastPassSkipped).toBe(58)
      expect(store.validationPassActive).toBe(false)
      expect(store.validationProgress).toBeNull()
    })

    test('an empty kubeconfig is NOT the same event (total=0, skipped=0)', async () => {
      const { store, handler } = await initStore()

      handler(progressEvent({ done: 0, total: 0, skipped: 0, finished: true }))

      expect(store.lastPassSkipped).toBe(0)
    })

    test('a PERIODIC pass updates the badge even though it draws no row', async () => {
      const { store, handler } = await initStore()

      handler(progressEvent({
        done: 3,
        total: 49,
        skipped: 4,
        kind: 'VALIDATION_PASS_KIND_PERIODIC',
      }))

      // Without this, a user who never clicks "Recheck all" and never restarts
      // learns of the skip from nowhere — the periodic tick is the only pass
      // that runs on its own.
      expect(store.lastPassSkipped).toBe(4)
      expect(store.validationPassActive).toBe(false)
    })

    test('the first healthy pass clears the badge — no expiry logic needed', async () => {
      const { store, handler } = await initStore()
      handler(progressEvent({ done: 49, total: 49, skipped: 9, finished: true }))
      expect(store.lastPassSkipped).toBe(9)

      handler(progressEvent({ done: 1, total: 58, skipped: 0 }))

      expect(store.lastPassSkipped).toBe(0)
    })

    test('cleanup() resets the badge — a store teardown IS a reset', async () => {
      const { store, handler } = await initStore()
      handler(progressEvent({ done: 3, total: 49, skipped: 9 }))

      store.cleanup()

      expect(store.lastPassSkipped).toBe(0)
    })

    test('a stream reset drops the stale row but keeps the badge', async () => {
      const { store, handler } = await initStore()
      handler(progressEvent({ done: 3, total: 49, skipped: 9 }))
      expect(store.validationPassActive).toBe(true)

      // initWithRetry is the path every stream reset takes — wake and
      // network-restored both land here, and unlike init() it has no
      // already-initialised guard to short-circuit on.
      await store.initWithRetry()

      expect(store.validationPassActive).toBe(false)
      expect(store.validationProgress).toBeNull()
      expect(store.lastPassSkipped).toBe(9)
    })
  })

  // Since the gRPC-Web transport forwards VALIDATION_PROGRESS too,
  // the only thing keeping it out of the cluster list is that the branch above
  // RETURNS: falling through into ADDED would append its placeholder cluster,
  // whose context '' matches nothing, as a nameless tile. The tests above never
  // look at `clusters`, so they would stay green on exactly that bug.
  describe('the cluster list', () => {
    const listed: ClusterInfo[] = [
      { name: 'c1', server: 'https://c1:6443', context: 'c1', status: 'CLUSTER_STATUS_HEALTHY' },
      { name: 'c2', server: 'https://c2:6443', context: 'c2', status: 'CLUSTER_STATUS_UNHEALTHY' },
    ]

    /**
     * Shaped like gRPC-Web's EMPTY_CLUSTER rather than progressEvent's `{}`: a
     * fall-through ADDED dedups on `context`, and `undefined` is not the '' that
     * actually arrives. Go's zero-value ClusterInfo on the Wails transport differs
     * only in `status` ('' there, UNKNOWN here), which the dedup never reads.
     */
    function realProgressEvent(overrides: Partial<ValidationProgress>): ClusterEvent {
      return {
        ...progressEvent(overrides),
        cluster: { name: '', server: '', context: '', status: 'CLUSTER_STATUS_UNKNOWN' },
      }
    }

    test('no progress event of any shape adds, removes or changes a cluster', async () => {
      mockClient.listClusters.mockResolvedValue(listed.map((c) => ({ ...c })))
      const { store, handler } = await initStore()
      expect(store.clusters).toEqual(listed)

      handler(realProgressEvent({ done: 3, total: 49 })) // in-flight INITIAL
      handler(realProgressEvent({ done: 49, total: 49, finished: true })) // terminal
      handler(realProgressEvent({ done: 3, total: 49, skipped: 4, kind: 'VALIDATION_PASS_KIND_PERIODIC' }))
      handler(realProgressEvent({ done: 3, total: 49, kind: 'VALIDATION_PASS_KIND_UNSPECIFIED' }))

      expect(store.clusters).toEqual(listed)
      expect(store.clusters.some((c) => c.context === '')).toBe(false)
    })
  })
})
