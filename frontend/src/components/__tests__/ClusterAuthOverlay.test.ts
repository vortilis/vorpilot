/**
 * ClusterAuthOverlay.test.ts — render-gate + Reconnect probe-in-place.
 *
 * Locks the double-gate (route.params.cluster present AND gate.needsAuth) and the
 * contract: Reconnect calls clustersStore.probeCluster (probe-in-place), NOT
 * probeAndSwitch. UNVERIFIED / no-cluster never render the overlay (no cached
 * data ⇒ nothing to mark "frozen").
 *
 * useRoute, useClusterSubscriptionGate, and useClustersStore are mocked with
 * controllable state so the test drives the gate without standing up the store.
 */
import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'

const state = vi.hoisted(() => ({
  cluster: undefined as string | undefined,
  needsAuth: false,
  probeCluster: vi.fn() as (id: string) => void,
}))

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { cluster: state.cluster } }),
}))

vi.mock('@/composables/useClusterSubscriptionGate', async () => {
  const { ref } = await import('vue')
  return { useClusterSubscriptionGate: () => ({ needsAuth: ref(state.needsAuth) }) }
})

vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ probeCluster: state.probeCluster }),
}))

import ClusterAuthOverlay from '@/components/ClusterAuthOverlay.vue'

function mountOverlay(opts: { cluster?: string; needsAuth: boolean; probeCluster?: (id: string) => void }) {
  state.cluster = opts.cluster
  state.needsAuth = opts.needsAuth
  state.probeCluster = opts.probeCluster ?? vi.fn()
  return mount(ClusterAuthOverlay)
}

describe('ClusterAuthOverlay', () => {
  it('renders only when route.params.cluster present AND needsAuth', () => {
    const w = mountOverlay({ cluster: 'c1', needsAuth: true })
    expect(w.find('.cluster-auth-overlay').exists()).toBe(true)
    expect(w.text()).toContain('Cluster needs sign-in')
  })

  it('hidden when needsAuth false (HEALTHY re-sync)', () => {
    const w = mountOverlay({ cluster: 'c1', needsAuth: false })
    expect(w.find('.cluster-auth-overlay').exists()).toBe(false)
  })

  it('hidden when no route cluster (not on UNVERIFIED/no cluster)', () => {
    const w = mountOverlay({ cluster: undefined, needsAuth: true })
    expect(w.find('.cluster-auth-overlay').exists()).toBe(false)
  })

  it('Reconnect calls clustersStore.probeCluster with route cluster (probe-in-place)', async () => {
    const probeCluster = vi.fn()
    const w = mountOverlay({ cluster: 'c1', needsAuth: true, probeCluster })
    await w.find('.cluster-auth-overlay__action').trigger('click')
    expect(probeCluster).toHaveBeenCalledWith('c1')
  })
})
