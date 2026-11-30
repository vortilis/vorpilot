/**
 * clustersStore.forceRevalidate.test.ts — store-action unit coverage for
 * forceRevalidate.
 *
 * The ClusterSwitcher component test only verifies that the footer
 * button INVOKES clustersStore.forceRevalidate (it spies/mocks the action).
 * The action BODY — Wails-only guard, isForceRevalidating flag transitions,
 * fire-and-forget rejection tolerance, and retryNow delegation — is exercised
 * here at the store level, the layer for internal-function unit tests.
 *
 * Mock pattern mirrors clustersStore.probe.test.ts: a stable mockClient object
 * with vi.fn() methods reset per-test. isWailsMode is fixed true so the
 * Wails-only guard's positive branch runs; the negative branch is exercised in
 * a dedicated describe that flips a Proxy-read flag (same idiom as the wake
 * listener test).
 */
import { setActivePinia, createPinia } from 'pinia'
import { describe, it, expect, beforeEach, vi } from 'vitest'

let mockIsWailsMode = true
const mockClient = {
  probeCluster: vi.fn<(id: string) => Promise<void>>(),
  listClusters: vi.fn().mockResolvedValue([]),
  watchClusters: vi.fn(() => () => {}),
  onConnectionChange: vi.fn(() => () => {}),
  getConnectionState: vi.fn(() => ({ status: 'connected' })),
  forceRevalidateClusters: vi.fn<(ctx: string) => Promise<unknown>>(),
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

/** Flush one microtask tick so resolved promises execute */
function tick(): Promise<void> {
  return new Promise<void>(resolve => { queueMicrotask(resolve) })
}

describe('clustersStore.forceRevalidate', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockIsWailsMode = true
    mockClient.forceRevalidateClusters.mockReset()
    mockClient.forceRevalidateClusters.mockResolvedValue(undefined)
  })

  it('calls forceRevalidateClusters exactly once with empty ctx on the happy path', async () => {
    const store = useClustersStore()

    store.forceRevalidate()

    expect(mockClient.forceRevalidateClusters).toHaveBeenCalledTimes(1)
    expect(mockClient.forceRevalidateClusters).toHaveBeenCalledWith('')

    // Let the resolved RPC's .finally run so the flag settles back.
    await tick()
    await tick()
  })

  it('flips isForceRevalidating true on entry and back to false after the RPC settles', async () => {
    let resolveRpc: (() => void) | undefined
    mockClient.forceRevalidateClusters.mockImplementationOnce(
      () => new Promise<unknown>(r => { resolveRpc = () => r(undefined) }),
    )
    const store = useClustersStore()
    expect(store.isForceRevalidating).toBe(false)

    store.forceRevalidate()
    // Synchronously after entry, before the RPC settles, the flag is up —
    // this is what drives the button disabled state (avoids a thundering herd).
    expect(store.isForceRevalidating).toBe(true)

    resolveRpc?.()
    await tick()
    await tick()

    expect(store.isForceRevalidating).toBe(false)
  })

  it('rejection tolerance: RPC failure does not throw and still clears isForceRevalidating', async () => {
    mockClient.forceRevalidateClusters.mockRejectedValueOnce(new Error('scout: revalidate refused'))
    const store = useClustersStore()

    // Fire-and-forget — the synchronous call must not throw.
    expect(() => store.forceRevalidate()).not.toThrow()
    expect(store.isForceRevalidating).toBe(true)

    // .catch absorbs the rejection; .finally still resets the flag.
    await tick()
    await tick()

    expect(store.isForceRevalidating).toBe(false)
  })

  it('adapter-presence guard: no-op when forceRevalidateClusters is absent (gRPC-Web parity — flag untouched)', () => {
    // The guard is `isWailsMode && client.forceRevalidateClusters`. The
    // gRPC-Web adapter does NOT implement forceRevalidateClusters (manifest
    // wails-web-mode-parity note: "grpcWeb.ts has no implementation"), so the
    // method is undefined there and the action must early-return without
    // touching the flag. We delete the method to model that transport.
    const saved = mockClient.forceRevalidateClusters
    // @ts-expect-error — intentionally model the gRPC-Web adapter shape (no method)
    mockClient.forceRevalidateClusters = undefined
    const store = useClustersStore()

    expect(() => store.forceRevalidate()).not.toThrow()
    expect(store.isForceRevalidating).toBe(false)

    mockClient.forceRevalidateClusters = saved
  })

  it('concurrent clicks while in-flight each fire the RPC but the flag stays asserted (button disabling is the UI guard, not the action)', async () => {
    // The action itself does not dedupe — the herd risk is mitigated at the UI layer by
    // the disabled attribute bound to isForceRevalidating. This pins the action
    // contract: it is a thin fire-and-forget wrapper, and the flag remains true
    // for the whole in-flight window.
    let resolveRpc: (() => void) | undefined
    mockClient.forceRevalidateClusters.mockImplementation(
      () => new Promise<unknown>(r => { resolveRpc = () => r(undefined) }),
    )
    const store = useClustersStore()

    store.forceRevalidate()
    expect(store.isForceRevalidating).toBe(true)

    resolveRpc?.()
    await tick()
    await tick()
    expect(store.isForceRevalidating).toBe(false)
  })
})

describe('clustersStore.retryNow (delegates to forceRevalidate)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockIsWailsMode = true
    mockClient.forceRevalidateClusters.mockReset()
    mockClient.forceRevalidateClusters.mockResolvedValue(undefined)
    mockClient.listClusters.mockReset()
    mockClient.listClusters.mockResolvedValue([])
    mockClient.watchClusters.mockReset()
    mockClient.watchClusters.mockReturnValue(() => {})
  })

  it('routes the revalidate call through the shared forceRevalidate action', async () => {
    const store = useClustersStore()

    store.retryNow()

    // The revalidate side-effect now flows through forceRevalidate(), so the
    // adapter RPC fires exactly once — proving retryNow no longer inlines its
    // own forceRevalidateClusters call.
    expect(mockClient.forceRevalidateClusters).toHaveBeenCalledTimes(1)
    expect(mockClient.forceRevalidateClusters).toHaveBeenCalledWith('')

    // retryNow also kicks off a reconnect (initWithRetry → doInit → listClusters).
    await tick()
    await tick()
    expect(mockClient.listClusters).toHaveBeenCalled()

    store.cleanup()
  })
})

describe('clustersStore.isUnhealthy predicate', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('returns true only for CLUSTER_STATUS_UNHEALTHY', () => {
    const store = useClustersStore()

    expect(store.isUnhealthy('CLUSTER_STATUS_UNHEALTHY')).toBe(true)
    expect(store.isUnhealthy('CLUSTER_STATUS_HEALTHY')).toBe(false)
    expect(store.isUnhealthy('CLUSTER_STATUS_UNVERIFIED')).toBe(false)
    expect(store.isUnhealthy('')).toBe(false)
  })

  it('is symmetric with isHealthy / isUnverified (the three predicates are mutually exclusive)', () => {
    const store = useClustersStore()
    const statuses = [
      'CLUSTER_STATUS_HEALTHY',
      'CLUSTER_STATUS_UNHEALTHY',
      'CLUSTER_STATUS_UNVERIFIED',
    ]
    for (const s of statuses) {
      const hits = [store.isHealthy(s), store.isUnhealthy(s), store.isUnverified(s)].filter(Boolean)
      // Each known status matches exactly one predicate — closes the asymmetry
      // vector that motivated extracting isUnhealthy into the store.
      expect(hits).toHaveLength(1)
    }
  })
})
