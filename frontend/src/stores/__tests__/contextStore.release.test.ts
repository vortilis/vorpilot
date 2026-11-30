/**
 * contextStore.release.test.ts — slot release for the namespace selector.
 *
 * 1. The selector's slot is its own key, never the Namespaces list's
 * ('core/v1/namespaces/cluster') — the list releasing the shared slot under the
 * selector's live stream used to drop it and empty the selector.
 * 2. A gate close (sign-in needed, unreachable) only pauses — the stream
 * closes, the slot and the namespace list stay; a cluster change hands the
 * previous cluster's slot back. Harness as contextStore.subscriptionGate.test.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { nextTick } from 'vue'
import { setActivePinia, createPinia } from 'pinia'

const mockClient = {
  listClusters: vi.fn(() => Promise.resolve([])),
  watchClusters: vi.fn(() => () => {}),
  probeCluster: vi.fn(),
  forceRevalidateClusters: vi.fn(),
  onConnectionChange: vi.fn(() => () => {}),
  getConnectionState: vi.fn(() => ({ status: 'connected' })),
  watchResources: vi.fn(() => () => {}),
}
vi.mock('@/services/scoutClient', () => ({
  isWailsMode: new Proxy({}, { get: () => true }),
  useScoutClient: () => mockClient,
  createScoutClient: () => mockClient,
}))
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({ reportEvent: vi.fn(), reportSubscribe: vi.fn(), confirmUnsubscribe: vi.fn() }),
}))
const cache = vi.hoisted(() => ({
  setSlotSubscription: null as unknown as ReturnType<typeof vi.fn>,
  releaseSlotSubscription: null as unknown as ReturnType<typeof vi.fn>,
  /** What getSlotIfExists returns (undefined: nothing cached) */
  slot: undefined as unknown,
}))
vi.mock('@/stores/clusterCache', async () => {
  const { vi: v } = await import('vitest')
  cache.setSlotSubscription = v.fn()
  cache.releaseSlotSubscription = v.fn()
  return {
    useClusterCacheStore: () => ({
      getResourceSlot: v.fn(() => ({ data: [] })),
      setSlotSubscription: cache.setSlotSubscription,
      releaseSlotSubscription: cache.releaseSlotSubscription,
      getSlotIfExists: v.fn(() => cache.slot),
      cancelBulkSync: v.fn(),
      setActiveCluster: v.fn(),
      forceRefreshSlot: v.fn(),
      cacheVersion: 0,
    }),
  }
})
vi.mock('@/config/resourceEventHandlers', () => ({ handleGenericCellsEvent: vi.fn() }))

import { useClustersStore } from '@/stores/clustersStore'
import type { ClusterStatus } from '@/services/adapters/types'
import { useContextStore, NAMESPACES_SLOT_KEY } from '../contextStore'
import { buildSlotKeyFromGVR } from '@/lib/resourceKey'

function makeCluster(context: string, status: ClusterStatus) {
  return { name: context, server: `https://${context}:6443`, context, status }
}

describe('contextStore — namespace slot', () => {
  let clusters: ReturnType<typeof useClustersStore>
  let ctx: ReturnType<typeof useContextStore>

  beforeEach(() => {
    setActivePinia(createPinia())
    mockClient.watchResources.mockReset()
    cache.setSlotSubscription.mockClear()
    cache.releaseSlotSubscription.mockClear()
    cache.slot = undefined
    clusters = useClustersStore()
    ctx = useContextStore()
  })

  it('uses a slot of its own, not the Namespaces list slot', () => {
    const listKey = buildSlotKeyFromGVR({ group: '', version: 'v1', resource: 'namespaces' } as never, null, false)
    expect(listKey).toBe('core/v1/namespaces/cluster')
    expect(NAMESPACES_SLOT_KEY).not.toBe(listKey)
  })

  it('a gate close pauses: the stream closes, the slot stays held', async () => {
    const unsub = vi.fn()
    mockClient.watchResources.mockReturnValue(unsub)
    clusters.clusters = [makeCluster('c1', 'CLUSTER_STATUS_HEALTHY')]
    ctx.setCluster('c1')

    clusters.clusters = [makeCluster('c1', 'CLUSTER_STATUS_UNHEALTHY')]
    await nextTick()

    expect(unsub).toHaveBeenCalled()
    expect(cache.releaseSlotSubscription).not.toHaveBeenCalled()
  })

  it('a cluster change hands the previous cluster slot back with its handle', () => {
    const first = vi.fn()
    const second = vi.fn()
    mockClient.watchResources.mockReturnValueOnce(first).mockReturnValueOnce(second)
    ctx.setCluster('c1')
    ctx.setCluster('c2')

    expect(cache.releaseSlotSubscription).toHaveBeenCalledTimes(1)
    expect(cache.releaseSlotSubscription).toHaveBeenCalledWith('c1', NAMESPACES_SLOT_KEY, first)
    expect(cache.setSlotSubscription).toHaveBeenLastCalledWith('c2', NAMESPACES_SLOT_KEY, second)
  })

  it('switching to a gated cluster holds its cached namespace slot until the store leaves it', () => {
    clusters.clusters = [makeCluster('c2', 'CLUSTER_STATUS_UNHEALTHY')]
    cache.slot = { data: [{ uid: 'ns-a' }] } // cached from an earlier visit, possibly released
    ctx.setCluster('c2')

    expect(mockClient.watchResources).not.toHaveBeenCalled()
    const call = cache.setSlotSubscription.mock.calls.at(-1)!
    expect(call.slice(0, 2)).toEqual(['c2', NAMESPACES_SLOT_KEY])
    const placeholder = call[2]

    ctx.setCluster('c3')
    expect(cache.releaseSlotSubscription).toHaveBeenCalledWith('c2', NAMESPACES_SLOT_KEY, placeholder)
  })

  it('a cluster change after a pause still hands the paused slot back', async () => {
    const first = vi.fn()
    mockClient.watchResources.mockReturnValueOnce(first).mockReturnValue(vi.fn())
    clusters.clusters = [makeCluster('c1', 'CLUSTER_STATUS_HEALTHY')]
    ctx.setCluster('c1')
    clusters.clusters = [makeCluster('c1', 'CLUSTER_STATUS_UNHEALTHY')]
    await nextTick()

    ctx.setCluster('c2')

    expect(cache.releaseSlotSubscription).toHaveBeenCalledWith('c1', NAMESPACES_SLOT_KEY, first)
  })
})
