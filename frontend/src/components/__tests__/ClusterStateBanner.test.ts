/**
 * ClusterStateBanner.test.ts — render-gate + Reconnect probe-in-place.
 *
 * Locks the gate (route.params.cluster present AND a state): sign-in expired
 * everywhere, unreachable on Desktop only, nothing while the view shows the
 * cluster page's body; Reconnect / Retry call clustersStore.probeCluster
 * (probe-in-place), NOT probeAndSwitch; Details opens the cluster page
 * (Desktop). UNVERIFIED / no-cluster never render the banner (no cached data ⇒
 * nothing to mark "frozen").
 *
 * useRoute, useClusterSubscriptionGate, and useClustersStore are mocked with
 * controllable state so the test drives the gate without standing up the store.
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'

const state = vi.hoisted(() => ({
  cluster: undefined as string | undefined,
  needsAuth: false,
  unreachable: false,
  desktop: false,
  probeCluster: vi.fn() as (id: string) => void,
  push: vi.fn(),
}))

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { cluster: state.cluster } }),
  useRouter: () => ({ push: state.push }),
}))

vi.mock('@/composables/useClusterSubscriptionGate', async () => {
  const { ref } = await import('vue')
  return { useClusterSubscriptionGate: () => ({ needsAuth: ref(state.needsAuth), unreachable: ref(state.unreachable) }) }
})

vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ probeCluster: state.probeCluster }),
}))

vi.mock('@/composables/usePlatform', () => ({ isDesktopMode: () => state.desktop }))

const presence = await vi.hoisted(async () => {
  const { ref } = await import('vue')
  return ref(false)
})
vi.mock('@/features/clusters/unavailableBodyPresence', () => ({ unavailableBodyShown: presence }))

import ClusterStateBanner from '@/components/ClusterStateBanner.vue'

function mountBanner(opts: { cluster?: string; needsAuth?: boolean; unreachable?: boolean; desktop?: boolean; probeCluster?: (id: string) => void }) {
  state.cluster = opts.cluster
  state.needsAuth = opts.needsAuth ?? false
  state.unreachable = opts.unreachable ?? false
  state.desktop = opts.desktop ?? false
  state.probeCluster = opts.probeCluster ?? vi.fn()
  return mount(ClusterStateBanner)
}

describe('ClusterStateBanner', () => {
  beforeEach(() => {
    presence.value = false
    state.push.mockClear()
  })

  it('renders only when route.params.cluster present AND needsAuth', () => {
    const w = mountBanner({ cluster: 'c1', needsAuth: true })
    expect(w.find('.cluster-auth-overlay').exists()).toBe(true)
    expect(w.text()).toContain('Cluster needs sign-in')
  })

  it('hidden when needsAuth false (HEALTHY re-sync)', () => {
    const w = mountBanner({ cluster: 'c1', needsAuth: false })
    expect(w.find('.cluster-auth-overlay').exists()).toBe(false)
  })

  it('hidden when no route cluster (not on UNVERIFIED/no cluster)', () => {
    const w = mountBanner({ cluster: undefined, needsAuth: true })
    expect(w.find('.cluster-auth-overlay').exists()).toBe(false)
  })

  it('Reconnect calls clustersStore.probeCluster with route cluster (probe-in-place)', async () => {
    const probeCluster = vi.fn()
    const w = mountBanner({ cluster: 'c1', needsAuth: true, probeCluster })
    await w.find('.cluster-auth-overlay__action').trigger('click')
    expect(probeCluster).toHaveBeenCalledWith('c1')
  })

  it('says unreachable on Desktop only, with Retry and Details', async () => {
    expect(mountBanner({ cluster: 'c1', unreachable: true }).find('.cluster-auth-overlay').exists()).toBe(false)
    const w = mountBanner({ cluster: 'c1', unreachable: true, desktop: true })
    expect(w.text()).toContain('Cluster unreachable — data is frozen')
    expect(w.find('.cluster-auth-overlay__action').text()).toBe('Retry')
    await w.find('[data-testid="cluster-banner-details"]').trigger('click')
    expect(state.push).toHaveBeenCalledWith({ name: 'cluster-page', params: { context: 'c1' } })
  })

  it('stays hidden while the view shows the cluster page body', () => {
    presence.value = true
    expect(mountBanner({ cluster: 'c1', needsAuth: true, desktop: true }).find('.cluster-auth-overlay').exists()).toBe(false)
  })
})
