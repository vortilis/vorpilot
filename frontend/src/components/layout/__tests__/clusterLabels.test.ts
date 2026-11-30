/**
 * clusterLabels.test.ts — pinned and recent views label the cluster through
 * the catalog.
 *
 * Both stores keep the context (the provider's key for a remote cluster). The tab and
 * the dropdown item must show the cluster's display name while it is in
 * the catalog, the context otherwise, and a direct cluster's context as before.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import type { ClusterInfo } from '@/services/adapters/types'
import type { PinnedView } from '@/stores/pinnedViewsStore'
import type { RecentView } from '@/stores/recentViewsStore'

vi.mock('@/services/scoutClient', () => ({
  isWailsMode: false,
  useScoutClient: () => ({}),
}))

const pinned = vi.hoisted(() => ({ views: [] as PinnedView[] }))
vi.mock('@/stores/pinnedViewsStore', async () => {
  const { ref } = await import('vue')
  return {
    // effectivePins is what the bar renders; unfiltered here.
    usePinnedViewsStore: () => ({
      pinnedViews: ref(pinned.views), effectivePins: ref(pinned.views), activePinId: ref(null),
      setActivePinId: vi.fn(), updateActivePin: vi.fn(), unpin: vi.fn(),
    }),
  }
})
vi.mock('@/stores/filterStore', () => ({
  useFilterStore: () => ({ text: '', disableCarry: vi.fn() }),
}))

const { makeSlotStub } = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const vue = require('vue')
  return {
    makeSlotStub: () => vue.defineComponent({
      setup(_: unknown, { slots }: { slots: Record<string, () => unknown> }) {
        return () => vue.h('div', slots.default ? slots.default() : [])
      },
    }),
  }
})
vi.mock('@/components/ui/tooltip', () => ({
  Tooltip: makeSlotStub(),
  TooltipTrigger: makeSlotStub(),
  TooltipContent: makeSlotStub(),
}))

import PinnedViewsBar from '@/components/layout/PinnedViewsBar.vue'
import RecentViewItem from '@/components/layout/RecentViewItem.vue'
import { useClustersStore } from '@/stores/clustersStore'

const REMOTE_CTX = 'remote-0b6c1f5e-8a3d-4a52-9d2e-6f1e2c3b4a5d'
const REMOTE: ClusterInfo = {
  name: 'spoke', server: '', context: REMOTE_CTX, id: REMOTE_CTX,
  provider: 'CLUSTER_PROVIDER_REMOTE', status: 'CLUSTER_STATUS_UNKNOWN',
}
const DIRECT: ClusterInfo = {
  name: 'kind-cluster', server: 'https://prod:6443', context: 'prod', id: 'prod',
  provider: 'CLUSTER_PROVIDER_DIRECT', status: 'CLUSTER_STATUS_HEALTHY',
}

function pin(cluster: string): PinnedView {
  return {
    id: `pin-${cluster}`, type: 'list', path: `/c/${cluster}/pods`, cluster,
    namespace: 'default', label: 'Pods', icon: 'Box', pinnedAt: 0,
  }
}

function recent(cluster: string): RecentView {
  return { path: `/c/${cluster}/pods`, cluster, namespace: 'default', label: 'Pods', icon: 'Box', timestamp: 0 }
}

function withCatalog(catalog: ClusterInfo[]): void {
  setActivePinia(createPinia())
  useClustersStore().clusters = [...catalog]
}

describe('PinnedViewsBar — cluster label', () => {
  beforeEach(() => {
    pinned.views = []
  })

  async function mountBar() {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/:p(.*)*', component: { template: '<div />' } }],
    })
    await router.push('/')
    await router.isReady()
    return mount(PinnedViewsBar, { global: { plugins: [router] } })
  }

  it('shows the display name for a pin stored by context', async () => {
    withCatalog([DIRECT, REMOTE])
    pinned.views = [pin(REMOTE_CTX), pin('prod')]
    const wrapper = await mountBar()
    expect(wrapper.text()).toContain('spoke/default')
    expect(wrapper.text()).not.toContain(REMOTE_CTX)
    // direct: the context, not the kubeconfig cluster name
    expect(wrapper.text()).toContain('prod/default')
    expect(wrapper.text()).not.toContain('kind-cluster')
  })

  it('falls back to the stored context when the cluster is not in the catalog', async () => {
    withCatalog([])
    pinned.views = [pin(REMOTE_CTX)]
    const wrapper = await mountBar()
    expect(wrapper.text()).toContain(`${REMOTE_CTX}/default`)
  })
})

describe('RecentViewItem — cluster label', () => {
  it('shows the display name for a view stored by context', () => {
    withCatalog([REMOTE])
    const wrapper = mount(RecentViewItem, { props: { view: recent(REMOTE_CTX) } })
    expect(wrapper.text()).toContain('spoke')
    expect(wrapper.text()).not.toContain(REMOTE_CTX)
  })

  it('shows the context for a direct cluster and for one missing from the catalog', () => {
    withCatalog([DIRECT])
    expect(mount(RecentViewItem, { props: { view: recent('prod') } }).text()).toContain('prod')
    expect(mount(RecentViewItem, { props: { view: recent(REMOTE_CTX) } }).text()).toContain(REMOTE_CTX)
  })
})
