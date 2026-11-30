/**
 * useClusterSubscriptionGate.test.ts — truth table + reactivity for the gate.
 *
 * Pins the deliberate BLOCK-LIST semantics: block only UNVERIFIED/UNHEALTHY; allow
 * HEALTHY, UNKNOWN, and absent/undefined (so non-Desktop deployments and deep-links,
 * where the cluster loads async and the bug doesn't exist, never regress).
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { ref, nextTick } from 'vue'
import { setActivePinia, createPinia } from 'pinia'

// clustersStore instantiates a scout client + debug store at setup — stub both.
const mockClient = {
  listClusters: vi.fn(() => Promise.resolve([])),
  watchClusters: vi.fn(() => () => {}),
  probeCluster: vi.fn(),
  forceRevalidateClusters: vi.fn(),
  onConnectionChange: vi.fn(() => () => {}),
  getConnectionState: vi.fn(() => ({ status: 'connected' })),
}
vi.mock('@/services/scoutClient', () => ({
  isWailsMode: new Proxy({}, { get: () => true }),
  useScoutClient: () => mockClient,
}))
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({
    reportEvent: vi.fn(),
    reportSubscribe: vi.fn(),
    confirmUnsubscribe: vi.fn(),
  }),
}))

import { useClustersStore } from '@/stores/clustersStore'
import type { ClusterStatus } from '@/services/adapters/types'
import type { ClusterStatusReason } from '@/services/adapters/types-core'
import { useClusterSubscriptionGate } from '../useClusterSubscriptionGate'

function makeCluster(context: string, status: ClusterStatus, reason?: ClusterStatusReason) {
  return { name: context, server: `https://${context}:6443`, context, status, reason }
}

describe('useClusterSubscriptionGate', () => {
  let clustersStore: ReturnType<typeof useClustersStore>

  beforeEach(() => {
    setActivePinia(createPinia())
    clustersStore = useClustersStore()
  })

  it('blocks UNVERIFIED and UNHEALTHY', () => {
    clustersStore.clusters = [
      makeCluster('uv', 'CLUSTER_STATUS_UNVERIFIED'),
      makeCluster('uh', 'CLUSTER_STATUS_UNHEALTHY'),
    ]
    expect(useClusterSubscriptionGate('uv').canSubscribe.value).toBe(false)
    expect(useClusterSubscriptionGate('uh').canSubscribe.value).toBe(false)
  })

  it('allows HEALTHY, UNKNOWN, absent, and null/undefined id', () => {
    clustersStore.clusters = [
      makeCluster('ok', 'CLUSTER_STATUS_HEALTHY'),
      makeCluster('unk', 'CLUSTER_STATUS_UNKNOWN'),
    ]
    expect(useClusterSubscriptionGate('ok').canSubscribe.value).toBe(true)
    expect(useClusterSubscriptionGate('unk').canSubscribe.value).toBe(true)
    expect(useClusterSubscriptionGate('missing').canSubscribe.value).toBe(true)
    expect(useClusterSubscriptionGate(undefined).canSubscribe.value).toBe(true)
    expect(useClusterSubscriptionGate(null).canSubscribe.value).toBe(true)
  })

  it('reacts to a status flip UNVERIFIED → HEALTHY', async () => {
    clustersStore.clusters = [makeCluster('c1', 'CLUSTER_STATUS_UNVERIFIED')]
    const { canSubscribe } = useClusterSubscriptionGate('c1')
    expect(canSubscribe.value).toBe(false)

    clustersStore.clusters = [makeCluster('c1', 'CLUSTER_STATUS_HEALTHY')]
    await nextTick()
    expect(canSubscribe.value).toBe(true)
  })

  it('reacts when the cluster appears later (absent → UNVERIFIED)', async () => {
    const { canSubscribe } = useClusterSubscriptionGate('c1')
    expect(canSubscribe.value).toBe(true) // absent → allowed

    clustersStore.clusters = [makeCluster('c1', 'CLUSTER_STATUS_UNVERIFIED')]
    await nextTick()
    expect(canSubscribe.value).toBe(false)
  })

  it('tracks a reactive/getter clusterId', async () => {
    clustersStore.clusters = [
      makeCluster('a', 'CLUSTER_STATUS_UNVERIFIED'),
      makeCluster('b', 'CLUSTER_STATUS_HEALTHY'),
    ]
    const id = ref('a')
    const { canSubscribe } = useClusterSubscriptionGate(() => id.value)
    expect(canSubscribe.value).toBe(false)

    id.value = 'b'
    await nextTick()
    expect(canSubscribe.value).toBe(true)
  })

  // Derived needsAuth signal (strict equality + auto-clear).
  describe('needsAuth', () => {
    it('needsAuth true when reason === CLUSTER_STATUS_REASON_NEEDS_AUTH', () => {
      clustersStore.clusters = [
        makeCluster('c1', 'CLUSTER_STATUS_UNHEALTHY', 'CLUSTER_STATUS_REASON_NEEDS_AUTH'),
      ]
      const { needsAuth } = useClusterSubscriptionGate(() => 'c1')
      expect(needsAuth.value).toBe(true)
    })

    it('needsAuth false when reason UNSPECIFIED / undefined / no cluster', () => {
      clustersStore.clusters = [
        makeCluster('c1', 'CLUSTER_STATUS_HEALTHY', 'CLUSTER_STATUS_REASON_UNSPECIFIED'),
        makeCluster('c2', 'CLUSTER_STATUS_HEALTHY'), // no reason field
      ]
      expect(useClusterSubscriptionGate(() => 'c1').needsAuth.value).toBe(false)
      expect(useClusterSubscriptionGate(() => 'c2').needsAuth.value).toBe(false)
      expect(useClusterSubscriptionGate(() => 'missing').needsAuth.value).toBe(false)
    })

    it('needsAuth clears on NEEDS_AUTH → UNSPECIFIED transition (re-heal)', async () => {
      clustersStore.clusters = [
        makeCluster('c1', 'CLUSTER_STATUS_UNHEALTHY', 'CLUSTER_STATUS_REASON_NEEDS_AUTH'),
      ]
      const { needsAuth } = useClusterSubscriptionGate(() => 'c1')
      expect(needsAuth.value).toBe(true)

      // Scout re-heal replaces the whole cluster object with reason=UNSPECIFIED.
      clustersStore.clusters = [
        makeCluster('c1', 'CLUSTER_STATUS_HEALTHY', 'CLUSTER_STATUS_REASON_UNSPECIFIED'),
      ]
      await nextTick()
      expect(needsAuth.value).toBe(false)
    })
  })

  // Derived unreachable signal (connectivity-red UNHEALTHY).
  describe('unreachable', () => {
    it('true only for UNHEALTHY, false for HEALTHY/UNVERIFIED/absent', () => {
      clustersStore.clusters = [
        makeCluster('uh', 'CLUSTER_STATUS_UNHEALTHY'),
        makeCluster('ok', 'CLUSTER_STATUS_HEALTHY'),
        makeCluster('uv', 'CLUSTER_STATUS_UNVERIFIED'),
      ]
      expect(useClusterSubscriptionGate(() => 'uh').unreachable.value).toBe(true)
      expect(useClusterSubscriptionGate(() => 'ok').unreachable.value).toBe(false)
      expect(useClusterSubscriptionGate(() => 'uv').unreachable.value).toBe(false)
      expect(useClusterSubscriptionGate(() => 'missing').unreachable.value).toBe(false)
    })

    it('clears on UNHEALTHY → HEALTHY re-heal', async () => {
      clustersStore.clusters = [makeCluster('c1', 'CLUSTER_STATUS_UNHEALTHY')]
      const { unreachable } = useClusterSubscriptionGate(() => 'c1')
      expect(unreachable.value).toBe(true)

      clustersStore.clusters = [makeCluster('c1', 'CLUSTER_STATUS_HEALTHY')]
      await nextTick()
      expect(unreachable.value).toBe(false)
    })
  })

  // Remote DEGRADED: amber everywhere, gates nothing.
  describe('degraded', () => {
    function remote(context: string, status: ClusterStatus, reason?: ClusterStatusReason) {
      return {
        ...makeCluster(context, status, reason),
        provider: 'CLUSTER_PROVIDER_REMOTE' as const, phase: 'CLUSTER_PHASE_ACTIVE' as const,
      }
    }

    it('is true only for a remote cluster in DEGRADED, and gates nothing', () => {
      clustersStore.clusters = [
        remote('remote-d', 'CLUSTER_STATUS_DEGRADED', 'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE'),
        remote('remote-h', 'CLUSTER_STATUS_HEALTHY'),
        remote('remote-u', 'CLUSTER_STATUS_UNHEALTHY', 'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE'),
        makeCluster('direct', 'CLUSTER_STATUS_DEGRADED'),
      ]
      const gate = useClusterSubscriptionGate(() => 'remote-d')
      expect(gate.degraded.value).toBe(true)
      expect(gate.degradedSummary.value).toBe('Degraded · connection unavailable')
      expect(gate.canSubscribe.value).toBe(true)
      expect(gate.unreachable.value).toBe(false)
      expect(useClusterSubscriptionGate(() => 'remote-h').degraded.value).toBe(false)
      expect(useClusterSubscriptionGate(() => 'remote-u').degraded.value).toBe(false)
      expect(useClusterSubscriptionGate(() => 'direct').degraded.value).toBe(false)
      expect(useClusterSubscriptionGate(() => 'missing').degradedSummary.value).toBeUndefined()
    })

    it('follows DEGRADED → UNHEALTHY → HEALTHY', async () => {
      clustersStore.clusters = [remote('remote-1', 'CLUSTER_STATUS_DEGRADED')]
      const { degraded, unreachable } = useClusterSubscriptionGate(() => 'remote-1')
      expect(degraded.value).toBe(true)

      clustersStore.clusters = [remote('remote-1', 'CLUSTER_STATUS_UNHEALTHY')]
      await nextTick()
      expect(degraded.value).toBe(false)
      expect(unreachable.value).toBe(true)

      clustersStore.clusters = [remote('remote-1', 'CLUSTER_STATUS_HEALTHY')]
      await nextTick()
      expect(degraded.value).toBe(false)
      expect(unreachable.value).toBe(false)
    })
  })

  // Absent from a LIVE catalog means hidden or gone: blocked. Before
  // the first live list (deep link, refresh) absent stays allowed.
  describe('absent from the live catalog', () => {
    it('blocks an absent cluster only once the catalog is live', async () => {
      clustersStore.clusters = [makeCluster('h', 'CLUSTER_STATUS_HEALTHY')]
      const gate = useClusterSubscriptionGate(() => 'hidden')
      expect(gate.canSubscribe.value).toBe(true) // idle
      clustersStore.status = 'loading'
      await nextTick()
      expect(gate.canSubscribe.value).toBe(true)
      clustersStore.status = 'live'
      await nextTick()
      expect(gate.canSubscribe.value).toBe(false)
      expect(useClusterSubscriptionGate(() => 'h').canSubscribe.value).toBe(true)
      expect(useClusterSubscriptionGate(() => null).canSubscribe.value).toBe(true)
    })

    it('reopens when the cluster comes back (ADDED)', async () => {
      clustersStore.status = 'live'
      clustersStore.clusters = []
      const gate = useClusterSubscriptionGate(() => 'back')
      expect(gate.canSubscribe.value).toBe(false)
      clustersStore.clusters = [makeCluster('back', 'CLUSTER_STATUS_HEALTHY')]
      await nextTick()
      expect(gate.canSubscribe.value).toBe(true)
    })
  })
})
