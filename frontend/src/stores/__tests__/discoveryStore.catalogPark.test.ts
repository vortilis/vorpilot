/**
 * discoveryStore.catalogPark.test.ts — discovery does not reconnect
 * every second to a cluster the live catalog lacks (hidden or gone), including
 * a retry or reconnect scheduled just before REMOVED arrived; resumes at once
 * when the cluster is back, and behaves as before without the check.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { nextTick, ref } from 'vue'
import { setActivePinia, createPinia } from 'pinia'

type StreamEnd = (reason: 'error' | 'closed') => void
type Snapshot = (snapshot: Record<string, unknown>) => void
const ends: StreamEnd[] = []
const snaps: Snapshot[] = []
const mockClient = {
  watchKubernetesApiDiscovery: vi.fn((_req: unknown, cb: Snapshot, onEnd: StreamEnd) => {
    snaps.push(cb)
    ends.push(onEnd)
    return () => {}
  }),
}
/** What Scout sends when it ends the stream of a removed context (embedded: EOF). */
const errorSnapshot = { clusterId: 'x', resources: [], resourceCount: 0, errorInfo: { message: 'EOF' } }
vi.mock('@/services/scoutClient', () => ({ isWailsMode: false, useScoutClient: () => mockClient }))
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({ reportSubscribe: vi.fn(), reportEvent: vi.fn(), confirmUnsubscribe: vi.fn() }),
}))

import { useDiscoveryStore } from '../discoveryStore'

beforeEach(() => {
  vi.useFakeTimers()
  setActivePinia(createPinia())
  mockClient.watchKubernetesApiDiscovery.mockClear()
  ends.length = 0
  snaps.length = 0
})
afterEach(() => vi.useRealTimers())

describe('discoveryStore catalog parking', () => {
  it('parks a cluster the catalog lacks and resumes when it is back', async () => {
    const lacks = ref(false)
    const discovery = useDiscoveryStore()
    discovery.setCatalogCheck({ isLive: () => true, holds: () => !lacks.value })
    await discovery.subscribeToCluster('x')
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)

    lacks.value = true
    ends.at(-1)!('error') // NotFound after the cluster was hidden
    vi.advanceTimersByTime(5000)
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)

    lacks.value = false
    await nextTick()
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(2)
  })

  it('reconnects as before without a catalog check', async () => {
    const discovery = useDiscoveryStore()
    await discovery.subscribeToCluster('x')
    ends.at(-1)!('closed')
    vi.advanceTimersByTime(1000)
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(2)
  })

  it('stays parked while the catalog reconnects, resumes only once it holds the cluster', async () => {
    const live = ref(true)
    const holds = ref(false)
    const discovery = useDiscoveryStore()
    discovery.setCatalogCheck({ isLive: () => live.value, holds: () => holds.value })
    await discovery.subscribeToCluster('x')
    ends.at(-1)!('error')
    vi.advanceTimersByTime(2000)
    live.value = false // catalog reconnecting: says nothing new about x
    await nextTick()
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)
    live.value = true
    holds.value = true
    await nextTick()
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(2)
  })

  it('closes the stream it parks on the heartbeat path', async () => {
    const discovery = useDiscoveryStore()
    discovery.setCatalogCheck({ isLive: () => true, holds: () => false })
    const stop = vi.fn()
    mockClient.watchKubernetesApiDiscovery.mockImplementationOnce((_r: unknown, _c: unknown, onEnd: StreamEnd) => {
      ends.push(onEnd)
      return stop
    })
    await discovery.subscribeToCluster('x')
    vi.advanceTimersByTime(91_000) // heartbeat timeout: no events
    expect(stop).toHaveBeenCalled()
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)
  })

  // Desktop acceptance: Scout ends the stream a moment before it sends REMOVED,
  // so the catalog still holds the cluster when the retry is scheduled.
  it('parks a retry whose cluster left the catalog while it waited', async () => {
    const lacks = ref(false)
    const discovery = useDiscoveryStore()
    discovery.setCatalogCheck({ isLive: () => true, holds: () => !lacks.value })
    await discovery.subscribeToCluster('x')
    snaps.at(-1)!(errorSnapshot)
    lacks.value = true // REMOVED arrives after the error
    vi.advanceTimersByTime(10_000)
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)

    lacks.value = false // back within the grace (kubeconfig rewrite)
    await nextTick()
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(2)
  })

  it('parks a reconnect whose cluster left the catalog while it waited', async () => {
    const lacks = ref(false)
    const discovery = useDiscoveryStore()
    discovery.setCatalogCheck({ isLive: () => true, holds: () => !lacks.value })
    await discovery.subscribeToCluster('x')
    ends.at(-1)!('closed')
    lacks.value = true
    vi.advanceTimersByTime(5000)
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)
  })

  it('parks an error at once when the catalog already lacks the cluster', async () => {
    const discovery = useDiscoveryStore()
    discovery.setCatalogCheck({ isLive: () => true, holds: () => false })
    await discovery.subscribeToCluster('x')
    snaps.at(-1)!(errorSnapshot)
    expect(discovery.retryCountdown).toBe(0)
    vi.advanceTimersByTime(60_000)
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)
  })

  it('retries an error as before while the catalog holds the cluster', async () => {
    const discovery = useDiscoveryStore()
    discovery.setCatalogCheck({ isLive: () => true, holds: () => true })
    await discovery.subscribeToCluster('x')
    snaps.at(-1)!(errorSnapshot)
    vi.advanceTimersByTime(1000)
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(2)
  })

  it('forgets a parked cluster on unsubscribe', async () => {
    const lacks = ref(true)
    const discovery = useDiscoveryStore()
    discovery.setCatalogCheck({ isLive: () => true, holds: () => !lacks.value })
    await discovery.subscribeToCluster('x')
    ends.at(-1)!('error')
    discovery.unsubscribeFromCluster()
    lacks.value = false
    await nextTick()
    expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)
  })
})
