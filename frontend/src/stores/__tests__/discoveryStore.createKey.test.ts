/**
 * discoveryStore.createKey.test.ts — the kind a create page's address names:
 * a full key is that kind, a bare plural is the one group serving it, or every
 * candidate when several do (resolveResourceKey would take the first); read
 * from the current snapshot, so another cluster's names are gone.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'

type Snapshot = (snapshot: Record<string, unknown>) => void
const snaps: Snapshot[] = []
const mockClient = {
  watchKubernetesApiDiscovery: vi.fn((_req: unknown, cb: Snapshot) => {
    snaps.push(cb)
    return () => {}
  }),
}
vi.mock('@/services/scoutClient', () => ({ isWailsMode: false, useScoutClient: () => mockClient }))
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({ reportSubscribe: vi.fn(), reportEvent: vi.fn(), confirmUnsubscribe: vi.fn() }),
}))

import { useDiscoveryStore } from '../discoveryStore'

const PODS = { group: '', version: 'v1', name: 'pods', kind: 'Pod', namespaced: true }
const POD_METRICS = { group: 'metrics.k8s.io', version: 'v1beta1', name: 'pods', kind: 'PodMetrics', namespaced: true }
const WIDGETS_A = { group: 'a.example.com', version: 'v1', name: 'widgets', kind: 'Widget', namespaced: true }
const WIDGETS_B = { group: 'b.example.com', version: 'v1', name: 'widgets', kind: 'Widget', namespaced: true }
const DEPLOYMENTS = { group: 'apps', version: 'v1', name: 'deployments', kind: 'Deployment', namespaced: true }

const snapshot = (resources: object[]) => ({ clusterId: 'c1', resources, resourceCount: resources.length })

beforeEach(() => {
  setActivePinia(createPinia())
  snaps.length = 0
})

describe('discoveryStore resolveCreateKey', () => {
  it('a key is its kind; a bare plural is its one group, or every candidate', async () => {
    const discovery = useDiscoveryStore()
    await discovery.subscribeToCluster('c1')
    snaps[0](snapshot([PODS, POD_METRICS, WIDGETS_A, WIDGETS_B, DEPLOYMENTS]))

    expect(discovery.resolveCreateKey('a.example.com.widgets')).toMatchObject({ group: 'a.example.com' })
    expect(discovery.resolveCreateKey('deployments')).toMatchObject({ group: 'apps', kind: 'Deployment' })
    // pods is core's key, though metrics.k8s.io serves pods too.
    expect(discovery.resolveCreateKey('pods')).toMatchObject({ group: '', kind: 'Pod' })
    const widgets = discovery.resolveCreateKey('widgets')
    expect(widgets && 'ambiguous' in widgets ? widgets.ambiguous.map(r => r.group) : widgets)
      .toEqual(['a.example.com', 'b.example.com'])
    expect(discovery.resolveCreateKey('gadgets')).toBeNull()
  })

  it('goes by the current snapshot', async () => {
    const discovery = useDiscoveryStore()
    await discovery.subscribeToCluster('c1')
    snaps[0](snapshot([WIDGETS_A, WIDGETS_B]))
    snaps[0](snapshot([WIDGETS_A]))
    expect(discovery.resolveCreateKey('widgets')).toMatchObject({ group: 'a.example.com' })
  })
})
