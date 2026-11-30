/**
 * contextStore.subscriptionGate.test.ts — namespace subscription gating.
 *
 * Verifies the chokepoint guard inside subscribeToNamespaces + the canSubscribe transition
 * watch: no eager subscribe while UNVERIFIED, subscribe on the flip to HEALTHY, tear down on
 * the flip out, and the allow-by-default inversion (absent cluster still subscribes).
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { nextTick } from 'vue'
import { setActivePinia, createPinia } from 'pinia'

const mockClient = {
  // clustersStore deps (real store is used to drive status)
  listClusters: vi.fn(() => Promise.resolve([])),
  watchClusters: vi.fn(() => () => {}),
  probeCluster: vi.fn(),
  forceRevalidateClusters: vi.fn(),
  onConnectionChange: vi.fn(() => () => {}),
  getConnectionState: vi.fn(() => ({ status: 'connected' })),
  // contextStore dep
  watchResources: vi.fn(() => () => {}),
}
vi.mock('@/services/scoutClient', () => ({
  isWailsMode: new Proxy({}, { get: () => true }),
  useScoutClient: () => mockClient,
  createScoutClient: () => mockClient,
}))
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({
    reportEvent: vi.fn(),
    reportSubscribe: vi.fn(),
    confirmUnsubscribe: vi.fn(),
  }),
}))
vi.mock('@/stores/clusterCache', () => ({
  useClusterCacheStore: () => ({
    getResourceSlot: vi.fn(() => ({ data: [] })),
    setSlotSubscription: vi.fn(),
    releaseSlotSubscription: vi.fn(),
    getSlotIfExists: vi.fn(() => undefined),
    cancelBulkSync: vi.fn(),
    setActiveCluster: vi.fn(),
    forceRefreshSlot: vi.fn(),
    cacheVersion: 0,
  }),
}))
vi.mock('@/config/resourceEventHandlers', () => ({ handleGenericCellsEvent: vi.fn() }))

import { useClustersStore } from '@/stores/clustersStore'
import type { ClusterStatus } from '@/services/adapters/types'
import { useContextStore } from '../contextStore'

function makeCluster(context: string, status: ClusterStatus) {
  return { name: context, server: `https://${context}:6443`, context, status }
}

const NS_REQUEST = { clusterId: expect.any(String), resourceType: 'namespaces' }

describe('contextStore — subscription gate', () => {
  let clusters: ReturnType<typeof useClustersStore>
  let ctx: ReturnType<typeof useContextStore>

  beforeEach(() => {
    setActivePinia(createPinia())
    mockClient.watchResources.mockClear()
    mockClient.watchResources.mockReturnValue(() => {})
    clusters = useClustersStore()
    ctx = useContextStore()
  })

  it('does NOT subscribe while the cluster is UNVERIFIED', async () => {
    clusters.clusters = [makeCluster('c1', 'CLUSTER_STATUS_UNVERIFIED')]
    ctx.setCluster('c1')
    await nextTick()
    expect(mockClient.watchResources).not.toHaveBeenCalled()
  })

  it('subscribes on the transition into HEALTHY', async () => {
    clusters.clusters = [makeCluster('c1', 'CLUSTER_STATUS_UNVERIFIED')]
    ctx.setCluster('c1')
    await nextTick()
    expect(mockClient.watchResources).not.toHaveBeenCalled()

    clusters.clusters = [makeCluster('c1', 'CLUSTER_STATUS_HEALTHY')]
    await nextTick()
    expect(mockClient.watchResources).toHaveBeenCalledWith(
      expect.objectContaining({ ...NS_REQUEST, clusterId: 'c1' }),
      expect.any(Function),
      expect.any(Function),
    )
  })

  it('tears down on the transition out of HEALTHY', async () => {
    const unsub = vi.fn()
    mockClient.watchResources.mockReturnValue(unsub)
    clusters.clusters = [makeCluster('c1', 'CLUSTER_STATUS_HEALTHY')]
    ctx.setCluster('c1')
    expect(mockClient.watchResources).toHaveBeenCalledTimes(1)

    clusters.clusters = [makeCluster('c1', 'CLUSTER_STATUS_UNHEALTHY')]
    await nextTick()
    expect(unsub).toHaveBeenCalled()
  })

  it('subscribes for an absent cluster (allow-by-default inversion)', async () => {
    ctx.setCluster('ghost') // not in clustersStore → canSubscribe true → eager subscribe
    await nextTick()
    expect(mockClient.watchResources).toHaveBeenCalledWith(
      expect.objectContaining({ ...NS_REQUEST, clusterId: 'ghost' }),
      expect.any(Function),
      expect.any(Function),
    )
  })
})
