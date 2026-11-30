/**
 * clustersStore.probe.test.ts — Unit tests for the probeCluster() action
 * (defer exec-auth cluster probes).
 *
 * Covers:
 *  - Happy path (gRPC-Web): action calls client.probeCluster, clears probing
 *    immediately on the synchronous verdict
 *  - Error path: error captured in probeErrors map, probing still cleared
 *  - Retry clears prior error for that cluster id
 *  - Wails async probe: probing is HELD past RPC-settle until a terminal
 *    MODIFIED verdict, the sign-in backstop, or an error clears it
 *  - Supersede, NOT idempotent: a re-click while a probe is in flight
 *    SUPERSEDES it — clearProbing cancels the prior backstop, a fresh probe
 *    re-arms in the same tick (≤1 backstop per ctx, no spinner flicker), and a
 *    per-cluster epoch (isCurrent) neutralises the superseded invocation's late
 *    gRPC-Web RPC-resolve / 60s-timeout tails so they cannot clobber newer state
 *
 * Mock pattern mirrors clustersStore.wakeListener.test.ts: a stable mockClient
 * object with vi.fn() methods reset per-test, plus a live `isWailsMode` getter
 * (a mutable module-scope boolean read through `get isWailsMode()`) so the
 * transport gate can be flipped between tests without re-mocking the module.
 */
import { setActivePinia, createPinia } from 'pinia'
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import type { ClusterInfo, ClusterEvent } from '@/services/adapters/types'

// Default gRPC-Web (false) for the existing suites; the Wails async-probe block flips it to true
// per-test (the live getter below reads it dynamically) to exercise the async-probe
// persist path.
let mockIsWailsMode = false
const mockClient = {
  probeCluster: vi.fn<(id: string) => Promise<void>>(),
  listClusters: vi.fn().mockResolvedValue([]),
  watchClusters: vi.fn(() => () => {}),
  onConnectionChange: vi.fn(() => () => {}),
  getConnectionState: vi.fn(() => ({ status: 'connected' })),
  forceRevalidateClusters: vi.fn().mockResolvedValue({ triggered: false, count: 0 }),
}

vi.mock('@/services/scoutClient', () => ({
  // Live getter (not a Proxy) so `if (isWailsMode)` reads the real boolean. A Proxy object
  // is always truthy under boolean coercion, which would force every test onto the Wails
  // path — breaking the transport gate in probeCluster.
  get isWailsMode() { return mockIsWailsMode },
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

describe('clustersStore.probeCluster', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockClient.probeCluster.mockReset()
  })

  it('happy path: calls RPC and leaves probing/probeErrors empty after success', async () => {
    mockClient.probeCluster.mockResolvedValueOnce(undefined)
    const store = useClustersStore()

    const inFlight = store.probeCluster('aws-staging')
    expect(store.probing.has('aws-staging')).toBe(true)
    await inFlight

    expect(mockClient.probeCluster).toHaveBeenCalledWith('aws-staging')
    expect(store.probing.has('aws-staging')).toBe(false)
    expect(store.probeErrors.has('aws-staging')).toBe(false)
  })

  it('error path: captures error message in probeErrors, clears probing', async () => {
    mockClient.probeCluster.mockRejectedValueOnce(new Error('exec plugin timed out'))
    const store = useClustersStore()

    await store.probeCluster('aws-staging')

    expect(store.probing.has('aws-staging')).toBe(false)
    expect(store.probeErrors.get('aws-staging')).toBe('exec plugin timed out')
  })

  it('retry clears prior error for the same cluster id', async () => {
    mockClient.probeCluster.mockRejectedValueOnce(new Error('fail once'))
    mockClient.probeCluster.mockResolvedValueOnce(undefined)
    const store = useClustersStore()

    await store.probeCluster('aws-staging')
    expect(store.probeErrors.get('aws-staging')).toBe('fail once')

    await store.probeCluster('aws-staging')
    expect(store.probeErrors.has('aws-staging')).toBe(false)
    expect(store.probing.has('aws-staging')).toBe(false)
  })
})

describe('clustersStore.probeAndSwitch', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockClient.probeCluster.mockReset()
  })

  it('happy path: probe succeeds → returns true', async () => {
    mockClient.probeCluster.mockResolvedValueOnce(undefined)
    const store = useClustersStore()

    const result = await store.probeAndSwitch('aws-staging')

    expect(result).toBe(true)
    expect(mockClient.probeCluster).toHaveBeenCalledWith('aws-staging')
    expect(store.probeErrors.has('aws-staging')).toBe(false)
  })

  it('probe fail: rejected → returns false, error captured', async () => {
    mockClient.probeCluster.mockRejectedValueOnce(new Error('exec plugin timed out'))
    const store = useClustersStore()

    const result = await store.probeAndSwitch('aws-staging')

    expect(result).toBe(false)
    expect(store.probeErrors.get('aws-staging')).toBe('exec plugin timed out')
  })

  it('supersession: clicking UV C while A pending → A returns false, C returns true', async () => {
    let resolveA: (() => void) | undefined
    let resolveC: (() => void) | undefined
    mockClient.probeCluster
      .mockImplementationOnce(() => new Promise<void>(r => { resolveA = () => r() }))
      .mockImplementationOnce(() => new Promise<void>(r => { resolveC = () => r() }))
    const store = useClustersStore()

    const promiseA = store.probeAndSwitch('cluster-A')
    const promiseC = store.probeAndSwitch('cluster-C')

    // Resolve A first — but C's intent has already overwritten the supersession ref,
    // so A should return false even though its own probe succeeded.
    resolveA?.()
    resolveC?.()
    const [resultA, resultC] = await Promise.all([promiseA, promiseC])

    expect(resultA).toBe(false)
    expect(resultC).toBe(true)
    expect(mockClient.probeCluster).toHaveBeenCalledTimes(2)
    expect(mockClient.probeCluster).toHaveBeenNthCalledWith(1, 'cluster-A')
    expect(mockClient.probeCluster).toHaveBeenNthCalledWith(2, 'cluster-C')
  })

  it('double-click same UV: both calls await the shared in-flight promise and both return true on success', async () => {
    // Replaces the earlier sync-true shortcut. Two probeAndSwitch calls for the same ctx during one
    // in-flight RPC now share the same Promise<boolean>; the second does NOT
    // resolve synchronously — it awaits the underlying RPC.
    let resolveOnce: (() => void) | undefined
    mockClient.probeCluster.mockImplementationOnce(
      () => new Promise<void>(r => { resolveOnce = () => r() })
    )
    const store = useClustersStore()

    const first = store.probeAndSwitch('aws-staging')
    const second = store.probeAndSwitch('aws-staging')

    // Underlying RPC fires exactly once — shared in-flight.
    expect(mockClient.probeCluster).toHaveBeenCalledTimes(1)

    // Critical: the SECOND call MUST NOT resolve before the first RPC settles.
    // Race the `second` promise against a microtask flush to verify it's
    // genuinely pending (not synchronously resolved). The old sync-true
    // shortcut would fail this assertion.
    let secondSettled = false
    void second.then(() => { secondSettled = true })
    await Promise.resolve()  // flush microtasks
    await Promise.resolve()
    expect(secondSettled).toBe(false)

    // Settle the underlying RPC — both calls should now resolve to true.
    resolveOnce?.()
    const [r1, r2] = await Promise.all([first, second])
    expect(r1).toBe(true)
    expect(r2).toBe(true)
  })

  it('race: probe resolves after supersession → A returns false even when C resolves first', async () => {
    let resolveA: (() => void) | undefined
    let resolveC: (() => void) | undefined
    mockClient.probeCluster
      .mockImplementationOnce(() => new Promise<void>(r => { resolveA = () => r() }))
      .mockImplementationOnce(() => new Promise<void>(r => { resolveC = () => r() }))
    const store = useClustersStore()

    const promiseA = store.probeAndSwitch('cluster-A')
    const promiseC = store.probeAndSwitch('cluster-C')

    // Reverse ordering vs the supersession test: C settles BEFORE A.
    resolveC?.()
    resolveA?.()
    const [resultA, resultC] = await Promise.all([promiseA, promiseC])

    // A still loses despite its own probe succeeding — intent moved on to C.
    expect(resultA).toBe(false)
    expect(resultC).toBe(true)
  })

  it('probe fails after supersession → A returns false (both guards agree)', async () => {
    let rejectA: ((e: Error) => void) | undefined
    let resolveC: (() => void) | undefined
    mockClient.probeCluster
      .mockImplementationOnce(() => new Promise<void>((_, rj) => { rejectA = (e: Error) => rj(e) }))
      .mockImplementationOnce(() => new Promise<void>(r => { resolveC = () => r() }))
    const store = useClustersStore()

    const promiseA = store.probeAndSwitch('cluster-A')
    const promiseC = store.probeAndSwitch('cluster-C')

    rejectA?.(new Error('exec plugin denied'))
    resolveC?.()
    const [resultA, resultC] = await Promise.all([promiseA, promiseC])

    expect(resultA).toBe(false)
    expect(store.probeErrors.get('cluster-A')).toBe('exec plugin denied')
    expect(resultC).toBe(true)
    expect(store.probeErrors.has('cluster-C')).toBe(false)
  })

  describe('probe timeout', () => {
    beforeEach(() => {
      setActivePinia(createPinia())
      mockClient.probeCluster.mockReset()
      vi.useFakeTimers()
    })
    afterEach(() => {
      vi.useRealTimers()
    })

    it('rejects with ProbeTimeoutError after PROBE_TIMEOUT_MS', async () => {
      // probeCluster RPC never settles — force the timeout path.
      mockClient.probeCluster.mockImplementationOnce(() => new Promise<void>(() => {
        // intentionally never resolves
      }))
      const store = useClustersStore()

      const probePromise = store.probeCluster('aws-staging')

      // Advance to just past the timeout.
      await vi.advanceTimersByTimeAsync(60_001)

      await probePromise

      const errMsg = store.probeErrors.get('aws-staging')
      expect(errMsg).toBeDefined()
      expect(errMsg).toMatch(/^Probe timed out\./)
      expect(errMsg).toContain('The auth flow may still be open')
      // Probing flag cleared in finally — invariant preserved.
      expect(store.probing.has('aws-staging')).toBe(false)
    })

    it('no orphan timer after RPC success', async () => {
      mockClient.probeCluster.mockResolvedValueOnce(undefined)
      const store = useClustersStore()

      await store.probeCluster('aws-staging')

      // Vitest fake timers: assert no timer is still scheduled. The
      // happy-path branch must clear the timeout (no orphaned timer).
      expect(vi.getTimerCount()).toBe(0)
    })

    it('late-arriving inner RPC rejection after timeout fires does not raise unhandled rejection', async () => {
      // Capture unhandled-rejection events. Failure mode: `rpcPromise.catch(() => {})`
      // missing means Scout's late rejection surfaces here.
      const unhandled: unknown[] = []
      const handler = (event: PromiseRejectionEvent | { reason: unknown }) => {
        unhandled.push('reason' in event ? event.reason : event)
      }
      if (typeof process !== 'undefined' && process.on) {
        process.on('unhandledRejection', handler as (reason: unknown) => void)
      } else {
        window.addEventListener('unhandledrejection', handler as EventListener)
      }

      let rejectLate: ((err: Error) => void) | undefined
      mockClient.probeCluster.mockImplementationOnce(
        () => new Promise<void>((_, reject) => { rejectLate = reject })
      )
      const store = useClustersStore()

      const probePromise = store.probeCluster('aws-staging')
      await vi.advanceTimersByTimeAsync(60_001)
      await probePromise

      // Now the RPC's late rejection fires — must be absorbed by .catch(() => {}).
      rejectLate?.(new Error('scout: ctx cancelled (late)'))
      await vi.advanceTimersByTimeAsync(0)
      await Promise.resolve()
      await Promise.resolve()

      expect(unhandled).toHaveLength(0)

      // Cleanup
      if (typeof process !== 'undefined' && process.off) {
        process.off('unhandledRejection', handler as (reason: unknown) => void)
      } else {
        window.removeEventListener('unhandledrejection', handler as EventListener)
      }
    })
  })

  describe('shared in-flight + re-enter semantics', () => {
    beforeEach(() => {
      setActivePinia(createPinia())
      mockClient.probeCluster.mockReset()
    })

    it('re-enter after fail: second call fires a fresh RPC', async () => {
      // First call: probeCluster rejects (non-timeout error).
      // Second call (after first settled): probeCluster succeeds.
      mockClient.probeCluster
        .mockRejectedValueOnce(new Error('initial probe failed'))
        .mockResolvedValueOnce(undefined)
      const store = useClustersStore()

      const r1 = await store.probeAndSwitch('aws-staging')
      expect(r1).toBe(false)
      expect(mockClient.probeCluster).toHaveBeenCalledTimes(1)

      // Clear the probe error so the SECOND call's success path produces true.
      // (Without clearing, probeAndSwitch returns false on probeErrors.has.)
      // NB the store's probeCluster auto-clears the error on entry — this
      // tests the public re-enter behaviour end-to-end.
      const r2 = await store.probeAndSwitch('aws-staging')
      expect(r2).toBe(true)
      expect(mockClient.probeCluster).toHaveBeenCalledTimes(2)
    })

    it('in-flight map empty after settlement: third call fires a fresh RPC', async () => {
      mockClient.probeCluster
        .mockResolvedValueOnce(undefined)   // first batch (calls 1 + 2 share this)
        .mockResolvedValueOnce(undefined)   // third call (separate RPC)
      const store = useClustersStore()

      // Two same-ctx calls share one RPC.
      const [r1, r2] = await Promise.all([
        store.probeAndSwitch('aws-staging'),
        store.probeAndSwitch('aws-staging'),
      ])
      expect(r1).toBe(true)
      expect(r2).toBe(true)
      expect(mockClient.probeCluster).toHaveBeenCalledTimes(1)

      // Map MUST have been deleted in finally — a third call fires a fresh RPC.
      const r3 = await store.probeAndSwitch('aws-staging')
      expect(r3).toBe(true)
      expect(mockClient.probeCluster).toHaveBeenCalledTimes(2)
    })

    // NB the third contract — "shared in-flight: both same-ctx calls
    // await one RPC" — is covered by the "double-click same UV: both calls
    // await the shared in-flight promise" test above. Do NOT add a third
    // copy here.
  })
})

/**
 * Regression: an UNVERIFIED cluster retains its status across an idle
 * observation window (5min — ~10 heartbeat ticks, ~5 reconnect-threshold
 * windows). Scout's periodic refresh does
 * NOT auto-re-probe unverified clusters; this Vorp-side test pins the
 * invariant so we catch any future code path (e.g. someone adding a
 * "kick stale unverified to HEALTHY" timer) that would silently regress.
 */
describe('clustersStore — unverified cluster stability', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockClient.probeCluster.mockReset()
    mockClient.listClusters.mockReset()
    mockClient.watchClusters.mockReset()
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('does not flip CLUSTER_STATUS_UNVERIFIED to HEALTHY without an explicit event', async () => {
    const unverified: ClusterInfo = {
      name: 'aws-staging',
      server: 'https://aws-staging:6443',
      context: 'aws-staging',
      status: 'CLUSTER_STATUS_UNVERIFIED',
    }
    mockClient.listClusters.mockResolvedValue([unverified])
    // watchClusters returns a no-op unsubscribe and never invokes the
    // callback — the stream stays "silent" for the whole observation window.
    mockClient.watchClusters.mockReturnValue(() => {})

    const store = useClustersStore()
    await store.init()

    // Advance well past the 60s heartbeat reconnect threshold AND any
    // hypothetical "stale unverified" timer that might be introduced.
    await vi.advanceTimersByTimeAsync(5 * 60 * 1000)

    const cluster = store.clusters.find(c => c.context === 'aws-staging')
    expect(cluster?.status).toBe('CLUSTER_STATUS_UNVERIFIED')
    expect(store.probing.has('aws-staging')).toBe(false)
    expect(store.probeErrors.has('aws-staging')).toBe(false)
    expect(mockClient.probeCluster).not.toHaveBeenCalled()

    store.cleanup()
  })
})

/**
 * Regression: silent (HEALTHY) and unverified (UNVERIFIED) clusters coexist
 * without cross-contamination. Mirrors the negative invariant from
 * the positive side: a HEALTHY cluster from Scout (e.g. AWS EKS classified
 * as Silent in Scout's quad-state classifier) is treated as a normal
 * switchable cluster — no Lock icon, no auto-probe, no entries in
 * probing/probeErrors. Manual probe on the UNVERIFIED cluster targets
 * exactly that cluster.
 */
describe('clustersStore — silent + unverified cluster discrimination', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    // Reset because the preceding describe blocks set their own resolutions
    // (e.g. listClusters/watchClusters defaults) that would leak otherwise.
    mockClient.probeCluster.mockReset()
    mockClient.listClusters.mockReset()
    mockClient.watchClusters.mockReset()
  })

  it('silent and unverified clusters coexist without cross-contamination', async () => {
    const clusters: ClusterInfo[] = [
      {
        name: 'aws-eks-prod',
        server: 'https://aws-eks-prod:6443',
        context: 'aws-eks-prod',
        status: 'CLUSTER_STATUS_HEALTHY',
      },
      {
        name: 'corp-sso',
        server: 'https://corp-sso:6443',
        context: 'corp-sso',
        status: 'CLUSTER_STATUS_UNVERIFIED',
      },
    ]
    mockClient.listClusters.mockResolvedValueOnce(clusters)
    mockClient.watchClusters.mockReturnValue(() => {})

    const store = useClustersStore()
    await store.init()

    // Both statuses preserved as Scout emitted them
    expect(store.clusters.find(c => c.context === 'aws-eks-prod')?.status).toBe('CLUSTER_STATUS_HEALTHY')
    expect(store.clusters.find(c => c.context === 'corp-sso')?.status).toBe('CLUSTER_STATUS_UNVERIFIED')

    // No automatic probing for either cluster
    expect(store.probing.size).toBe(0)
    expect(store.probeErrors.size).toBe(0)
    expect(mockClient.probeCluster).not.toHaveBeenCalled()

    // Manual probe only targets the requested cluster
    await store.probeCluster('corp-sso')
    expect(mockClient.probeCluster).toHaveBeenCalledTimes(1)
    expect(mockClient.probeCluster).toHaveBeenCalledWith('corp-sso')

    store.cleanup()
  })
})

/**
 * A HEALTHY MODIFIED watch event must
 * drop a lingering probeError so the now-green cluster's red dot disappears
 * without re-interaction. Gated on HEALTHY only — a non-HEALTHY MODIFIED
 * leaves the probeError intact. Reach the reducer by capturing the callback
 * handed to mockClient.watchClusters (wired to
 * handleClusterEvent), then drive a synthetic MODIFIED event.
 */
describe('clustersStore — MODIFIED clears stale probeError', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockClient.probeCluster.mockReset()
    mockClient.listClusters.mockReset()
    mockClient.watchClusters.mockReset()
  })

  function mkCluster(context: string, status: ClusterInfo['status']): ClusterInfo {
    return { name: context, server: `https://${context}:6443`, context, status }
  }

  it('HEALTHY MODIFIED event clears a lingering probeError', async () => {
    let emit: ((e: ClusterEvent) => void) | undefined
    mockClient.listClusters.mockResolvedValue([mkCluster('aws', 'CLUSTER_STATUS_UNHEALTHY')])
    mockClient.watchClusters.mockImplementation(
      ((cb: (e: ClusterEvent) => void) => { emit = cb; return () => {} }) as unknown as () => () => void,
    )

    const store = useClustersStore()
    await store.init()
    store.probeErrors = new Map([['aws', 'exec plugin timed out']])

    emit?.({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_HEALTHY') })

    expect(store.probeErrors.has('aws')).toBe(false)
    store.cleanup()
  })

  it('non-HEALTHY MODIFIED event leaves probeError intact', async () => {
    let emit: ((e: ClusterEvent) => void) | undefined
    mockClient.listClusters.mockResolvedValue([mkCluster('aws', 'CLUSTER_STATUS_UNHEALTHY')])
    mockClient.watchClusters.mockImplementation(
      ((cb: (e: ClusterEvent) => void) => { emit = cb; return () => {} }) as unknown as () => () => void,
    )

    const store = useClustersStore()
    await store.init()
    store.probeErrors = new Map([['aws', 'exec plugin timed out']])

    emit?.({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_UNKNOWN') })

    expect(store.probeErrors.get('aws')).toBe('exec plugin timed out')
    store.cleanup()
  })

  // --- Augmented coverage ---

  it('HEALTHY MODIFIED with NO existing probeError is a harmless no-op', async () => {
    // Covers the `probeErrors.has(ctx)` false branch of the probeError clear
    // in the MODIFIED handler: a HEALTHY MODIFIED for a cluster that never had a
    // probeError must NOT throw and must leave the map untouched (no spurious
    // entry, no clear). Guards against a future regression that drops the
    // `.has()` guard and tries to delete an absent key on every HEALTHY event.
    let emit: ((e: ClusterEvent) => void) | undefined
    mockClient.listClusters.mockResolvedValue([mkCluster('aws', 'CLUSTER_STATUS_UNHEALTHY')])
    mockClient.watchClusters.mockImplementation(
      ((cb: (e: ClusterEvent) => void) => { emit = cb; return () => {} }) as unknown as () => () => void,
    )

    const store = useClustersStore()
    await store.init()
    // probeErrors deliberately empty (no entry for 'aws').
    expect(store.probeErrors.has('aws')).toBe(false)

    emit?.({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_HEALTHY') })

    // No throw, map stays empty, and the cluster object was still updated.
    expect(store.probeErrors.size).toBe(0)
    expect(store.clusters.find(c => c.context === 'aws')?.status).toBe('CLUSTER_STATUS_HEALTHY')
    store.cleanup()
  })
})

describe('clustersStore.probeCluster — persisted spinner (Wails async probe)', () => {
  function mkCluster(context: string, status: ClusterInfo['status']): ClusterInfo {
    return { name: context, server: `https://${context}:6443`, context, status }
  }

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
    mockIsWailsMode = true  // async-probe transport — the persist path
    mockClient.probeCluster.mockReset()
    mockClient.listClusters.mockReset()
    mockClient.watchClusters.mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
    mockIsWailsMode = false  // restore default for the other suites
  })

  // Init the store (capturing handleClusterEvent so terminal MODIFIED events can be driven)
  // and fire one successful probe. On Wails the probe resolves UNVERIFIED in µs.
  async function setupProbing(): Promise<{
    store: ReturnType<typeof useClustersStore>
    emit: (e: ClusterEvent) => void
  }> {
    let emit: ((e: ClusterEvent) => void) | undefined
    mockClient.listClusters.mockResolvedValue([mkCluster('aws', 'CLUSTER_STATUS_UNVERIFIED')])
    mockClient.watchClusters.mockImplementation(
      ((cb: (e: ClusterEvent) => void) => { emit = cb; return () => {} }) as unknown as () => () => void,
    )
    mockClient.probeCluster.mockResolvedValueOnce(undefined)

    const store = useClustersStore()
    await store.init()
    await store.probeCluster('aws')
    return { store, emit: emit! }
  }

  it('holds probing after a successful async probe (waits for the watch verdict)', async () => {
    const { store } = await setupProbing()
    expect(store.probing.has('aws')).toBe(true)  // persists — NOT cleared on RPC-settle
    store.cleanup()
  })

  it('clears probing on terminal MODIFIED HEALTHY', async () => {
    const { store, emit } = await setupProbing()
    expect(store.probing.has('aws')).toBe(true)
    emit({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_HEALTHY') })
    expect(store.probing.has('aws')).toBe(false)
    store.cleanup()
  })

  it('clears probing on terminal MODIFIED UNHEALTHY', async () => {
    const { store, emit } = await setupProbing()
    emit({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_UNHEALTHY') })
    expect(store.probing.has('aws')).toBe(false)
    store.cleanup()
  })

  it('leaves probing intact on a non-terminal (UNVERIFIED) MODIFIED', async () => {
    const { store, emit } = await setupProbing()
    emit({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_UNVERIFIED') })
    expect(store.probing.has('aws')).toBe(true)  // sign-in still in flight
    store.cleanup()
  })

  it('backstop clears probing + sets a timed-out probeError when no verdict arrives', async () => {
    const { store } = await setupProbing()
    expect(store.probing.has('aws')).toBe(true)
    await vi.advanceTimersByTimeAsync(180_001)  // PROBE_SIGN_IN_BACKSTOP_MS + 1
    expect(store.probing.has('aws')).toBe(false)
    expect(store.probeErrors.get('aws')).toMatch(/timed out/i)
    store.cleanup()
  })

  it('terminal MODIFIED cancels the backstop (no late timed-out error)', async () => {
    const { store, emit } = await setupProbing()
    emit({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_HEALTHY') })
    expect(store.probing.has('aws')).toBe(false)
    await vi.advanceTimersByTimeAsync(180_001)  // backstop must NOT resurrect an error
    expect(store.probeErrors.has('aws')).toBe(false)
    store.cleanup()
  })
})

/**
 * A re-click on an in-flight probe SUPERSEDES the stale sign-in
 * instead of no-op'ing. Wails-mode cases (the rewrite + a, b, d) exercise the
 * supersede + ≤1-backstop invariant; the gRPC-Web case (c) exercises the
 * per-cluster epoch guard that neutralises a superseded invocation's late tail.
 */
describe('clustersStore.probeCluster — supersede (Wails async probe)', () => {
  function mkCluster(context: string, status: ClusterInfo['status']): ClusterInfo {
    return { name: context, server: `https://${context}:6443`, context, status }
  }

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
    mockIsWailsMode = true  // async-probe transport — probing is HELD pending the watch
    mockClient.probeCluster.mockReset()
    mockClient.listClusters.mockReset()
    mockClient.watchClusters.mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
    mockIsWailsMode = false  // restore default for the other suites
  })

  // Init the store (capturing handleClusterEvent so terminal MODIFIED events can be
  // driven) and fire one successful probe. Mirrors the persisted-spinner setupProbing() pattern.
  async function setupProbing(): Promise<{
    store: ReturnType<typeof useClustersStore>
    emit: (e: ClusterEvent) => void
  }> {
    let emit: ((e: ClusterEvent) => void) | undefined
    mockClient.listClusters.mockResolvedValue([mkCluster('aws', 'CLUSTER_STATUS_UNVERIFIED')])
    mockClient.watchClusters.mockImplementation(
      ((cb: (e: ClusterEvent) => void) => { emit = cb; return () => {} }) as unknown as () => () => void,
    )
    mockClient.probeCluster.mockResolvedValueOnce(undefined)

    const store = useClustersStore()
    await store.init()
    await store.probeCluster('aws')
    return { store, emit: emit! }
  }

  // (REWRITE of the old :83 no-op test) Wails supersede: 2× dispatch on a HELD probe
  // → RPC called 2×, exactly ONE backstop alive, probing held (no flicker).
  it('in-flight re-click SUPERSEDES the held probe (Wails): 2× dispatch, one backstop, probing held', async () => {
    // Wails: probe resolves UNVERIFIED in µs but `probing` is HELD pending the watch.
    mockClient.probeCluster.mockResolvedValue(undefined)
    const store = useClustersStore()

    await store.probeCluster('aws-staging')   // invocation #1 — holds probing + arms backstop
    await store.probeCluster('aws-staging')   // re-click — SUPERSEDES (clearProbing → re-arm)

    expect(mockClient.probeCluster).toHaveBeenCalledTimes(2)   // re-probes, not no-op
    expect(store.probing.has('aws-staging')).toBe(true)        // spinner held, no flicker
    expect(vi.getTimerCount()).toBe(1)                         // exactly ONE backstop
    store.cleanup()
  })

  // (a) Wails supersede backstop hygiene — single timed-out error after the window.
  it('Wails supersede → exactly ONE timed-out probeError after the backstop window', async () => {
    mockClient.probeCluster.mockResolvedValue(undefined)
    const store = useClustersStore()

    await store.probeCluster('aws-staging')
    await store.probeCluster('aws-staging')   // supersede — old backstop cancelled, fresh one armed
    await vi.advanceTimersByTimeAsync(180_001) // PROBE_SIGN_IN_BACKSTOP_MS + 1

    expect(store.probeErrors.get('aws-staging')).toMatch(/timed out/i)
    expect(store.probing.has('aws-staging')).toBe(false)
    store.cleanup()
  })

  // (b) Terminal MODIFIED from the new attempt clears; late old backstop does NOT resurrect.
  it('Wails supersede → terminal MODIFIED clears; late old backstop does not resurrect', async () => {
    const { store, emit } = await setupProbing()        // invocation #1 — probing held on 'aws'
    await store.probeCluster('aws')                     // re-click — supersede, fresh backstop
    emit({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_HEALTHY') })

    expect(store.probing.has('aws')).toBe(false)        // cleared by the terminal verdict
    await vi.advanceTimersByTimeAsync(180_001)          // any stale old backstop must NOT fire
    expect(store.probeErrors.has('aws')).toBe(false)    // no late timed-out error
    store.cleanup()
  })

  // (d) probeAndSwitch same-ctx Wails-held supersede.
  it('probeAndSwitch same-ctx re-click during a held Wails probe supersedes (2× RPC, probing held)', async () => {
    mockClient.probeCluster.mockResolvedValue(undefined)
    const store = useClustersStore()

    await store.probeAndSwitch('aws-staging')   // #1 — resolves UNVERIFIED, deletes inFlight in finally
    await store.probeAndSwitch('aws-staging')   // re-enters (inFlight gone) → probeCluster supersedes

    expect(mockClient.probeCluster).toHaveBeenCalledTimes(2)
    expect(store.probing.has('aws-staging')).toBe(true)
    store.cleanup()
  })

  // --- Augmented (supersede coverage — changed-surface branches) ---

  it('supersede clears a prior probeError on re-click (entry probeErrors-clear path runs on supersede)', async () => {
    // Changed-surface branch: probeCluster (`if (probeErrors.has(ctx))`)
    // true-branch must run on the SUPERSEDE re-click, not only on a fresh probe.
    // Seed a lingering probeError on the held ctx, then re-click while probing is
    // held: the re-click must drop the stale error (red dot clears immediately,
    // before the new attempt settles) — the supersede is not a no-op for errors.
    const { store } = await setupProbing()             // invocation #1 — probing held on 'aws'
    store.probeErrors = new Map([['aws', 'exec plugin timed out']])  // stale error lingers
    expect(store.probeErrors.has('aws')).toBe(true)

    mockClient.probeCluster.mockResolvedValueOnce(undefined)
    await store.probeCluster('aws')                    // re-click — supersede; clears the prior error

    expect(store.probeErrors.has('aws')).toBe(false)   // stale error dropped on supersede entry
    expect(store.probing.has('aws')).toBe(true)        // still held (Wails)
    // The backstop window still resolves to exactly ONE timed-out error (supersede
    // cancelled the prior backstop and re-armed one — ≤1 backstop invariant holds).
    await vi.advanceTimersByTimeAsync(180_001)
    expect(store.probeErrors.get('aws')).toMatch(/timed out/i)
    expect(store.probing.has('aws')).toBe(false)
    store.cleanup()
  })

  it('epoch monotonicity across 3 rapid supersedes on the same ctx (3× RPC, one backstop, probing held)', async () => {
    // The epoch counter must advance monotonically across N≥3 rapid re-clicks
    // (each bumps myEpoch) without leaking backstops: every supersede
    // cancels the prior backstop via clearProbing and re-arms exactly one, so the
    // ≤1-backstop invariant holds no matter how many times it is re-clicked.
    mockClient.probeCluster.mockResolvedValue(undefined)
    const store = useClustersStore()

    await store.probeCluster('aws-staging')   // epoch 1
    await store.probeCluster('aws-staging')   // epoch 2 — supersede
    await store.probeCluster('aws-staging')   // epoch 3 — supersede

    expect(mockClient.probeCluster).toHaveBeenCalledTimes(3)
    expect(store.probing.has('aws-staging')).toBe(true)
    expect(vi.getTimerCount()).toBe(1)        // still exactly ONE live backstop after 3 supersedes
    // And the surviving backstop is the LATEST one: a single window advance yields
    // exactly one timed-out error (no double-arm from the two superseded epochs).
    await vi.advanceTimersByTimeAsync(180_001)
    expect(store.probeErrors.get('aws-staging')).toMatch(/timed out/i)
    expect(store.probing.has('aws-staging')).toBe(false)
    store.cleanup()
  })

  it('cleanup() drops probeEpoch (no per-ctx leak); a fresh probe after teardown re-arms cleanly', async () => {
    // Changed-surface: cleanup() must call probeEpoch.clear() so the per-ctx
    // epoch map does not accumulate one entry per ctx across store teardown
    // (project priority #2 — no leaks). The map is factory-internal, so assert the
    // contract behaviourally: after a probe bumps the epoch and cleanup() tears the
    // store down, a fresh probe on the SAME ctx still behaves as a clean invocation —
    // probing held, exactly one backstop, no stale error carried over. If cleanup
    // left epoch/probe state behind, this fresh probe would observe corruption.
    mockClient.probeCluster.mockResolvedValue(undefined)
    const store = useClustersStore()

    await store.probeCluster('aws')           // epoch bumped, backstop armed
    await store.probeCluster('aws')           // supersede — epoch bumped again
    store.cleanup()                            // clearAllProbing() + probeEpoch.clear()

    // After teardown: probe + backstop state fully reset.
    expect(store.probing.size).toBe(0)
    expect(store.probeErrors.size).toBe(0)
    expect(vi.getTimerCount()).toBe(0)        // no leaked backstop survives cleanup

    // A fresh probe on the same ctx works as a clean epoch-reset invocation.
    await store.probeCluster('aws')
    expect(store.probing.has('aws')).toBe(true)
    expect(vi.getTimerCount()).toBe(1)        // exactly one fresh backstop, no leak from before
    store.cleanup()
  })
})

/**
 * Case (c): gRPC-Web epoch coherence. On gRPC-Web the unary RPC stays
 * pending through the sign-in → a superseded invocation keeps a live tail. The
 * per-cluster epoch (isCurrent()) must neutralise it so it cannot touch the newer
 * probe's state, and the 60s RPC-race timer must not be orphaned. Fake timers
 * so vi.getTimerCount() can assert the timer was released.
 */
describe('clustersStore.probeCluster — epoch coherence (gRPC-Web)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
    mockIsWailsMode = false  // gRPC-Web — synchronous verdict, no backstop, live RPC tail
    mockClient.probeCluster.mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('gRPC-Web: late resolve/reject of superseded invocation #1 does not touch #2 state', async () => {
    let settleFirst: (() => void) | undefined
    mockClient.probeCluster
      .mockImplementationOnce(() => new Promise<void>(res => { settleFirst = res }))  // #1 — pending
      .mockResolvedValueOnce(undefined)                                               // #2 — resolves
    const store = useClustersStore()

    const first = store.probeCluster('aws-staging')   // invocation #1 (epoch 1) — stays pending
    await store.probeCluster('aws-staging')           // invocation #2 (epoch 2) — supersedes, clears

    settleFirst?.()                                    // #1's late RPC-resolve tail fires now
    await first
    await Promise.resolve()

    expect(store.probeErrors.has('aws-staging')).toBe(false)  // #1's tail no-op'd (isCurrent false)
    expect(store.probing.has('aws-staging')).toBe(false)      // #2 cleared synchronously on gRPC-Web
    expect(vi.getTimerCount()).toBe(0)                        // 60s RPC-race timer not orphaned
    store.cleanup()
  })

  // --- Augmented (epoch coherence — distinct superseded-tail branches) ---

  it('gRPC-Web: late REJECT of superseded invocation #1 no-ops (catch-tail isCurrent() early-out)', async () => {
    // Distinct from the resolve case above: this drives invocation #1's CATCH tail
    // (`if (!isCurrent()) return`). A superseded invocation
    // whose RPC rejects LATE must not write probeErrors for the newer probe and
    // must release its 60s RPC-race timer first (no orphaned timer, no stale
    // ProbeTimeoutError). #2 resolves clean; #1's late reject must leave it untouched.
    let rejectFirst: ((e: Error) => void) | undefined
    mockClient.probeCluster
      .mockImplementationOnce(() => new Promise<void>((_, rej) => { rejectFirst = rej }))  // #1 — pending
      .mockResolvedValueOnce(undefined)                                                    // #2 — resolves
    const store = useClustersStore()

    const first = store.probeCluster('aws-staging')   // epoch 1 — stays pending
    await store.probeCluster('aws-staging')           // epoch 2 — supersedes, clears synchronously

    rejectFirst?.(new Error('exec plugin denied (late)'))  // #1's late reject tail fires
    await first
    await Promise.resolve()

    expect(store.probeErrors.has('aws-staging')).toBe(false)  // #1's catch no-op'd (isCurrent false)
    expect(store.probing.has('aws-staging')).toBe(false)      // #2's verdict stands, untouched by #1
    expect(vi.getTimerCount()).toBe(0)                        // #1's 60s timer released before early-out
    store.cleanup()
  })

  it('gRPC-Web: late RESOLVE of superseded #1 does NOT clear a still-held newer #2 (success-tail gate)', async () => {
    // Distinct success-tail assertion: the resolve case above lets #2 clear
    // synchronously, so #2 is already not-probing when #1's tail fires. Here #2
    // is kept PENDING (held probing) when #1's late success tail runs — proving the
    // gate `!isWailsMode && isCurrent()` takes its isCurrent()
    // FALSE path: the superseded invocation #1 must NOT clearProbing the newer probe
    // that is still in flight. If the gate were absent, #1's resolve would wrongly
    // drop #2's live spinner.
    let resolveFirst: (() => void) | undefined
    mockClient.probeCluster
      .mockImplementationOnce(() => new Promise<void>(res => { resolveFirst = res }))  // #1 — pending
      .mockImplementationOnce(() => new Promise<void>(() => { /* #2 — stays pending */ }))
    const store = useClustersStore()

    const first = store.probeCluster('aws-staging')   // epoch 1 — pending
    void store.probeCluster('aws-staging')            // epoch 2 — supersedes, then stays pending (held)
    expect(store.probing.has('aws-staging')).toBe(true)  // #2's spinner is live

    resolveFirst?.()                                   // #1's late SUCCESS tail fires now
    await first
    await Promise.resolve()

    // #1 is superseded → its success tail must NOT clear #2's still-live probing.
    expect(store.probing.has('aws-staging')).toBe(true)
    expect(store.probeErrors.has('aws-staging')).toBe(false)
    store.cleanup()
  })
})

/**
 * handleClusterEvent fires a generic "cluster re-greened" pulse on
 * MODIFIED events whose status is HEALTHY (including the HEALTHY→HEALTHY
 * re-broadcast — the only carrier in the validator-race window). The pulse must
 * NOT fire on a non-HEALTHY (UNVERIFIED / UNHEALTHY) MODIFIED. Reaches the
 * reducer via the captured watchClusters callback, mirroring the MODIFIED-clears-probeError suite.
 */
describe('clustersStore — green-pulse emit', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockClient.probeCluster.mockReset()
    mockClient.listClusters.mockReset()
    mockClient.watchClusters.mockReset()
  })

  function mkCluster(context: string, status: ClusterInfo['status']): ClusterInfo {
    return { name: context, server: `https://${context}:6443`, context, status }
  }

  it('emits the green-pulse on MODIFIED with status HEALTHY (incl. HEALTHY→HEALTHY re-broadcast)', async () => {
    let emit: ((e: ClusterEvent) => void) | undefined
    mockClient.listClusters.mockResolvedValue([mkCluster('aws', 'CLUSTER_STATUS_HEALTHY')])
    mockClient.watchClusters.mockImplementation(
      ((cb: (e: ClusterEvent) => void) => { emit = cb; return () => {} }) as unknown as () => () => void,
    )
    const store = useClustersStore()
    await store.init()

    const seen: string[] = []
    const stop = store.subscribeGreenPulse((ctx) => seen.push(ctx))

    emit?.({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_HEALTHY') })
    emit?.({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_HEALTHY') }) // re-broadcast

    // Two pulses for two re-broadcasts — the load-bearing proof the
    // HEALTHY→HEALTHY re-broadcast is NOT value-diff-suppressed.
    expect(seen).toEqual(['aws', 'aws'])
    stop()
    store.cleanup()
  })

  it('does NOT emit on MODIFIED with status UNVERIFIED or UNHEALTHY', async () => {
    let emit: ((e: ClusterEvent) => void) | undefined
    mockClient.listClusters.mockResolvedValue([mkCluster('aws', 'CLUSTER_STATUS_UNHEALTHY')])
    mockClient.watchClusters.mockImplementation(
      ((cb: (e: ClusterEvent) => void) => { emit = cb; return () => {} }) as unknown as () => () => void,
    )
    const store = useClustersStore()
    await store.init()

    const seen: string[] = []
    const stop = store.subscribeGreenPulse((ctx) => seen.push(ctx))

    emit?.({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_UNVERIFIED') })
    emit?.({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_UNHEALTHY') })

    expect(seen).toEqual([])
    stop()
    store.cleanup()
  })

  // --- Augmented (registry lifecycle) ---

  it('the unsubscribe returned by subscribeGreenPulse stops further delivery', async () => {
    // subscribeGreenPulse must return a WORKING unsubscribe. The
    // baseline suites call stop() but never assert it actually severs delivery;
    // this pins it so a future regression (e.g. returning a no-op) is caught.
    let emit: ((e: ClusterEvent) => void) | undefined
    mockClient.listClusters.mockResolvedValue([mkCluster('aws', 'CLUSTER_STATUS_HEALTHY')])
    mockClient.watchClusters.mockImplementation(
      ((cb: (e: ClusterEvent) => void) => { emit = cb; return () => {} }) as unknown as () => () => void,
    )
    const store = useClustersStore()
    await store.init()

    const seen: string[] = []
    const stop = store.subscribeGreenPulse((ctx) => seen.push(ctx))

    emit?.({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_HEALTHY') })
    expect(seen).toEqual(['aws'])   // delivered while subscribed

    stop()                          // sever the subscription
    emit?.({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_HEALTHY') })
    expect(seen).toEqual(['aws'])   // no second delivery after unsubscribe

    store.cleanup()
  })

  it('cleanup() clears the green-pulse registry (no delivery to a survivor listener)', async () => {
    // Memory-cleanup constraint: cleanup() must drop ALL green-pulse
    // subscribers (greenPulseListeners.clear()). A listener that
    // never called its own unsubscribe must still receive nothing once the store
    // is torn down — otherwise a leaked closure fires across an HMR/app-dispose.
    let emit: ((e: ClusterEvent) => void) | undefined
    mockClient.listClusters.mockResolvedValue([mkCluster('aws', 'CLUSTER_STATUS_HEALTHY')])
    mockClient.watchClusters.mockImplementation(
      ((cb: (e: ClusterEvent) => void) => { emit = cb; return () => {} }) as unknown as () => () => void,
    )
    const store = useClustersStore()
    await store.init()

    const seen: string[] = []
    // Deliberately do NOT keep the unsubscribe — rely on cleanup() to drop it.
    store.subscribeGreenPulse((ctx) => seen.push(ctx))

    store.cleanup()   // greenPulseListeners.clear()

    // The captured emit closure is still live, but the registry it fans out to
    // was cleared — a post-cleanup HEALTHY MODIFIED reaches no one.
    emit?.({ action: 'MODIFIED', cluster: mkCluster('aws', 'CLUSTER_STATUS_HEALTHY') })
    expect(seen).toEqual([])
  })
})
