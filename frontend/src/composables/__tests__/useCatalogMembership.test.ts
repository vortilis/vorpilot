/**
 * useCatalogMembership.test.ts — the live-catalog rule:
 * deferred departures (2 s for REMOVED and direct clusters of a reopened list,
 * 30 s for remote clusters of a reopened list), ADDED cancelling them, nothing
 * while the catalog is not live, the cleanup order (route left before table
 * state is dropped), the cluster page left for the Clusters report, a page
 * without a cluster in its URL left alone, the cluster's queued notices dropped
 * whatever the route, the deep link, one notification per
 * burst and per cluster, and port-forward state untouched. The upgrade reports
 * kept per cluster go with their cluster, and all of them on a new identity.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { defineComponent, h, nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import type { ClusterInfo } from '@/services/adapters/types'

vi.mock('@/services/scoutClient', () => ({
  isWailsMode: false,
  useScoutClient: () => ({
    // Never settles: clustersStore's own 'identity' reopen must not overwrite
    // the lists the tests set by hand.
    listClusters: vi.fn(() => new Promise(() => {})),
    watchClusters: vi.fn(() => () => {}),
    watchResources: vi.fn(() => () => {}),
    onConnectionChange: vi.fn(() => () => {}),
    getConnectionState: vi.fn(() => ({ status: 'connected' })),
  }),
  createScoutClient: () => ({ watchResources: vi.fn(() => () => {}) }),
}))
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({ reportEvent: vi.fn(), reportSubscribe: vi.fn(), confirmUnsubscribe: vi.fn() }),
}))
const notify = vi.hoisted(() => ({ warning: vi.fn() }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => notify }))
// The shared key a Desktop profile uses, so the namespace hints
// are read and written here; per-user keying has its own tests.
vi.mock('@/composables/useUserScopedKey', async () => {
  const { computed } = await import('vue')
  return { useUserScopedKey: (base: string) => computed(() => base) }
})

// A real ref: the rule watches the route's cluster param (Back into history).
// The Upgrade tab's kept reports: dropped with their cluster and on a new identity.
const upgradeReports = vi.hoisted(() => ({ forget: vi.fn(), forgetAll: vi.fn() }))
vi.mock('@/features/reports/upgrade/useUpgradeReadiness', () => ({
  forgetUpgradeReadiness: upgradeReports.forget,
  forgetAllUpgradeReadiness: upgradeReports.forgetAll,
}))

const route = await vi.hoisted(async () => {
  const { shallowRef } = await import('vue')
  return shallowRef<{ params: Record<string, string>; name?: string }>({ params: {} })
})
const order = vi.hoisted(() => [] as string[])
const replace = vi.hoisted(() => vi.fn())
vi.mock('vue-router', () => ({ useRouter: () => ({ currentRoute: route, replace }) }))

import { useClustersStore } from '@/stores/clustersStore'
import { useContextStore } from '@/stores/contextStore'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import { useRecentViewsStore } from '@/stores/recentViewsStore'
import { useTableStateStore } from '@/stores/tableStateStore'
import { useClusterCacheStore } from '@/stores/clusterCache'
import { usePortForwardStore } from '@/stores/portForwardStore'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import {
  CATALOG_REMOVED_GRACE_MS,
  CATALOG_SNAPSHOT_GRACE_MS,
  departureGraceMs,
  useCatalogMembership,
} from '../useCatalogMembership'
import { dataViewEpoch } from '../useIdentityChange'
import { NAMESPACES_SLOT_KEY } from '@/stores/contextStore'
import { useExtension } from '@/test/extension'

const direct = (context: string): ClusterInfo => ({
  name: context, server: '', context, provider: 'CLUSTER_PROVIDER_DIRECT', status: 'CLUSTER_STATUS_HEALTHY',
})
const remote = (context: string, name = context): ClusterInfo => ({
  name, server: '', context, provider: 'CLUSTER_PROVIDER_REMOTE', status: 'CLUSTER_STATUS_HEALTHY',
})

let clusters: ReturnType<typeof useClustersStore>
const mounted: { unmount: () => void }[] = []

function mountRule() {
  const wrapper = mount(defineComponent({ setup() { useCatalogMembership(); return () => h('div') } }))
  mounted.push(wrapper)
  return wrapper
}

async function setList(list: ClusterInfo[], status: 'idle' | 'loading' | 'live' | 'error' = 'live') {
  clusters.clusters = list
  clusters.status = status
  await nextTick()
}

async function advance(ms: number) {
  await vi.advanceTimersByTimeAsync(ms)
}

beforeEach(() => {
  vi.useFakeTimers()
  setActivePinia(createPinia())
  vi.clearAllMocks()
  order.length = 0
  route.value = { params: {} }
  replace.mockImplementation(async () => {
    order.push('route')
    route.value = { params: {} }
  })
  clusters = useClustersStore()
})
afterEach(() => {
  // A rule left mounted would keep its timers and route watch across tests.
  for (const wrapper of mounted.splice(0)) wrapper.unmount()
  vi.useRealTimers()
})

describe('departureGraceMs', () => {
  it('waits long only for a remote cluster missing from a reopened list', () => {
    expect(departureGraceMs('removed', 'remote-1', remote('remote-1'))).toBe(CATALOG_REMOVED_GRACE_MS)
    expect(departureGraceMs('snapshot', 'remote-1', remote('remote-1'))).toBe(CATALOG_SNAPSHOT_GRACE_MS)
    expect(departureGraceMs('snapshot', 'k3d', direct('k3d'))).toBe(CATALOG_REMOVED_GRACE_MS)
    // No record and no extension: every id waits the short grace.
    expect(departureGraceMs('snapshot', 'remote-x')).toBe(CATALOG_REMOVED_GRACE_MS)
    expect(departureGraceMs('snapshot', 'prod')).toBe(CATALOG_REMOVED_GRACE_MS)
  })

  describe('with an extension that serves remote clusters', () => {
    useExtension({ remoteClusters: { mayJoinLate: id => id.startsWith('remote-') } })

    it('lets the extension decide for an id without a record', () => {
      expect(departureGraceMs('snapshot', 'remote-x')).toBe(CATALOG_SNAPSHOT_GRACE_MS)
      expect(departureGraceMs('snapshot', 'prod')).toBe(CATALOG_REMOVED_GRACE_MS)
      // A record still decides by its provider, not by the extension.
      expect(departureGraceMs('snapshot', 'remote-k', direct('remote-k'))).toBe(CATALOG_REMOVED_GRACE_MS)
    })
  })
})

describe('useCatalogMembership', () => {
  it('cleans up a REMOVED cluster after the short grace, leaving the route first', async () => {
    await setList([direct('a'), direct('b')])
    mountRule()
    route.value = { params: { cluster: 'b' } }
    const context = useContextStore()
    context.cluster = 'b'
    const panel = useBottomPanelStore()
    // Set directly: how a tab is opened is not what this test is about.
    panel.tabs = [
      { id: 't-b', type: 'yaml', label: 'b yaml', icon: 'x', createdAt: 1, resourceRef: { clusterId: 'b', namespace: 'n', name: 'p', kind: 'Pod' } },
      { id: 't-a', type: 'yaml', label: 'a yaml', icon: 'x', createdAt: 2, resourceRef: { clusterId: 'a', namespace: 'n', name: 'p', kind: 'Pod' } },
    ]
    const recent = useRecentViewsStore()
    recent.addView({ path: '/c/b/pods', cluster: 'b', namespace: 'All', label: 'Pods', icon: 'Box' })
    const table = useTableStateStore()
    table.save('b/pods/all', { focusedKey: null, selectedKeys: [], scrollTop: 0, sortColumnKey: null, sortDirection: 'asc' })
    const clearCluster = table.clearCluster
    vi.spyOn(table, 'clearCluster').mockImplementation((id) => { order.push('table'); clearCluster(id) })
    const cache = useClusterCacheStore()
    const removeCluster = vi.spyOn(cache, 'removeCluster')
    // Namespace hints name clusters too
    localStorage.setItem('vorp:namespace-scope', JSON.stringify({ a: ['team-a'], b: ['team-b'] }))

    await setList([direct('a')])
    await advance(CATALOG_REMOVED_GRACE_MS - 1)
    expect(replace).not.toHaveBeenCalled()
    await advance(1)

    expect(order).toEqual(['route', 'table'])
    expect(replace).toHaveBeenCalledWith('/')
    expect(context.cluster).toBeNull()
    expect(panel.tabs.map(t => t.label)).toEqual(['a yaml'])
    expect(recent.views).toEqual([])
    expect(table.has('b/pods/all')).toBe(false)
    expect(JSON.parse(localStorage.getItem('vorp:namespace-scope')!)).toEqual({ a: ['team-a'] })
    expect(removeCluster).toHaveBeenCalledWith('b')
    expect(upgradeReports.forget).toHaveBeenCalledWith('b')
    expect(upgradeReports.forget).not.toHaveBeenCalledWith('a')
    await advance(300)
    expect(notify.warning).toHaveBeenCalledTimes(1)
    expect(notify.warning.mock.calls[0][0]).toBe('Cluster b is no longer available')
  })

  it('leaves the page of a removed cluster for the Clusters report', async () => {
    await setList([direct('a'), direct('b')])
    mountRule()
    route.value = { name: 'cluster-page', params: { context: 'b' } }
    await setList([direct('a')])
    await advance(CATALOG_REMOVED_GRACE_MS)
    expect(replace).toHaveBeenCalledWith('/clusters')
  })

  it('names the cluster of a page URL whose cluster the live catalog lacks', async () => {
    await setList([direct('a')])
    mountRule()
    route.value = { name: 'cluster-page', params: { context: 'gone' } }
    await nextTick()
    await advance(CATALOG_REMOVED_GRACE_MS)
    expect(replace).toHaveBeenCalledWith('/clusters')
  })

  it('keeps everything when the cluster comes back within the grace', async () => {
    await setList([direct('a'), direct('b')])
    mountRule()
    const removeCluster = vi.spyOn(useClusterCacheStore(), 'removeCluster')
    await setList([direct('a')])
    await advance(1000)
    await setList([direct('a'), direct('b')])
    await advance(CATALOG_SNAPSHOT_GRACE_MS)
    expect(removeCluster).not.toHaveBeenCalled()
    expect(notify.warning).not.toHaveBeenCalled()
  })

  it('waits 30 s for a remote cluster missing from a reopened list and cancels on ADDED', async () => {
    await setList([direct('a'), remote('remote-1', 'spoke')])
    mountRule()
    const removeCluster = vi.spyOn(useClusterCacheStore(), 'removeCluster')

    await setList([direct('a'), remote('remote-1', 'spoke')], 'loading')
    await setList([direct('a')]) // partial snapshot: the direct part only
    await advance(CATALOG_REMOVED_GRACE_MS)
    expect(removeCluster).not.toHaveBeenCalled()
    await setList([direct('a'), remote('remote-1', 'spoke')]) // late ADDED
    await advance(CATALOG_SNAPSHOT_GRACE_MS)
    expect(removeCluster).not.toHaveBeenCalled()

    await setList([direct('a'), remote('remote-1', 'spoke')], 'loading')
    await setList([direct('a')])
    await advance(CATALOG_SNAPSHOT_GRACE_MS)
    expect(removeCluster).toHaveBeenCalledWith('remote-1')
    await advance(300)
    expect(notify.warning.mock.calls[0][0]).toBe('Cluster spoke is no longer available')
  })

  it('treats a direct cluster missing from a reopened list like REMOVED', async () => {
    await setList([direct('a'), direct('b')])
    mountRule()
    const removeCluster = vi.spyOn(useClusterCacheStore(), 'removeCluster')
    await setList([direct('a'), direct('b')], 'loading')
    await setList([direct('a')])
    await advance(CATALOG_REMOVED_GRACE_MS)
    expect(removeCluster).toHaveBeenCalledWith('b')
  })

  it('does nothing while the catalog is not live', async () => {
    await setList([direct('a'), direct('b')])
    mountRule()
    const removeCluster = vi.spyOn(useClusterCacheStore(), 'removeCluster')
    await setList([direct('a')], 'error')
    await advance(CATALOG_SNAPSHOT_GRACE_MS)
    expect(removeCluster).not.toHaveBeenCalled()
  })

  it('re-arms a confirmation that lands while the catalog reconnects', async () => {
    await setList([direct('a'), direct('b')])
    mountRule()
    const removeCluster = vi.spyOn(useClusterCacheStore(), 'removeCluster')
    await setList([direct('a')])
    clusters.status = 'loading'
    await nextTick()
    await advance(CATALOG_REMOVED_GRACE_MS)
    expect(removeCluster).not.toHaveBeenCalled()
    await setList([direct('a')]) // back live, still without b
    await advance(CATALOG_SNAPSHOT_GRACE_MS)
    expect(removeCluster).toHaveBeenCalledWith('b')
  })

  it('leaves a page without a cluster in its URL alone when the context cluster goes away', async () => {
    await setList([remote('remote-1')])
    mountRule()
    route.value = { params: {} } // e.g. on /settings
    const context = useContextStore()
    context.cluster = 'remote-1'
    await setList([])
    await advance(CATALOG_REMOVED_GRACE_MS)
    expect(replace).not.toHaveBeenCalled()
    expect(context.cluster).toBeNull()
  })

  it('drops the departed cluster\'s queued notices whatever the route, and only its', async () => {
    await setList([direct('a'), direct('b')])
    mountRule()
    route.value = { params: {} } // e.g. on /settings
    const dialogs = useActionDialogsStore()
    dialogs.notice({ clusterId: 'b', title: 'b warned', message: 'On b' })
    dialogs.notice({ clusterId: 'a', title: 'a warned', message: 'On a' })
    await setList([direct('a')])
    await advance(CATALOG_REMOVED_GRACE_MS)
    expect(dialogs.notices.map(n => n.title)).toEqual(['a warned'])
  })

  it('sends a deep link to a missing cluster home once, and Back does not announce it again', async () => {
    await setList([direct('a')])
    route.value = { params: { cluster: 'hidden' } }
    mountRule()
    await advance(CATALOG_REMOVED_GRACE_MS)
    expect(replace).toHaveBeenCalledTimes(1)
    await advance(300)
    expect(notify.warning).toHaveBeenCalledTimes(1)
    expect(notify.warning.mock.calls[0][0]).toBe('Cluster hidden is not available')

    route.value = { params: { cluster: 'hidden' } } // Back
    await nextTick()
    await advance(CATALOG_REMOVED_GRACE_MS + 300)
    expect(replace).toHaveBeenCalledTimes(2)
    expect(notify.warning).toHaveBeenCalledTimes(1)
  })

  it('stops the teardown when the cluster comes back during the navigation', async () => {
    await setList([direct('a'), direct('b')])
    mountRule()
    route.value = { params: { cluster: 'b' } }
    const removeCluster = vi.spyOn(useClusterCacheStore(), 'removeCluster')
    replace.mockImplementation(async () => {
      route.value = { params: {} }
      clusters.clusters = [direct('a'), direct('b')] // ADDED while navigating
    })
    await setList([direct('a')])
    await advance(CATALOG_REMOVED_GRACE_MS)
    expect(replace).toHaveBeenCalledWith('/')
    expect(removeCluster).not.toHaveBeenCalled()
  })

  it('a returning cluster finds no cache or table state of its previous life', async () => {
    await setList([direct('a'), direct('b')])
    mountRule()
    const cache = useClusterCacheStore()
    cache.getResourceSlot('b', 'core/v1/pods/ns:*').data = [{ name: 'old' } as never]
    const table = useTableStateStore()
    table.save('b/pods/all', { focusedKey: null, selectedKeys: [], scrollTop: 10, sortColumnKey: null, sortDirection: 'asc' })

    await setList([direct('a')])
    await advance(CATALOG_REMOVED_GRACE_MS)
    await setList([direct('a'), direct('b')]) // ADDED

    expect(cache.hasCluster('b')).toBe(false)
    expect(table.has('b/pods/all')).toBe(false)
  })

  it('announces a burst of departures once', async () => {
    await setList([direct('a'), direct('b'), direct('c')])
    mountRule()
    await setList([direct('a')])
    await advance(CATALOG_REMOVED_GRACE_MS + 300)
    expect(notify.warning).toHaveBeenCalledTimes(1)
    expect(notify.warning.mock.calls[0][0]).toBe('2 clusters are no longer available')
  })

  describe('changed identity', () => {
    const identity = () => window.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'identity' } }))

    it('resets the cache at once and remounts the data view once the catalog is live again', async () => {
      await setList([direct('a'), direct('b')])
      route.value = { params: { cluster: 'a' } }
      mountRule()
      useContextStore().cluster = 'a'
      const reset = vi.spyOn(useClusterCacheStore(), 'resetForIdentity')
      const epoch = dataViewEpoch.value

      identity()
      expect(reset).toHaveBeenCalledWith('a', [NAMESPACES_SLOT_KEY])
      expect(upgradeReports.forgetAll).toHaveBeenCalledTimes(1)
      await setList([direct('a'), direct('b')], 'loading')
      expect(dataViewEpoch.value).toBe(epoch)
      await setList([direct('a')]) // b hidden by the new groups, a still visible
      expect(dataViewEpoch.value).toBe(epoch + 1)
    })

    it('does not remount a view whose cluster the new groups hide', async () => {
      await setList([direct('a'), direct('b')])
      route.value = { params: { cluster: 'b' } }
      mountRule()
      const epoch = dataViewEpoch.value
      identity()
      await setList([direct('a'), direct('b')], 'loading')
      await setList([direct('a')])
      expect(dataViewEpoch.value).toBe(epoch)
      await advance(CATALOG_REMOVED_GRACE_MS)
      expect(replace).toHaveBeenCalledWith('/')
    })
  })

  describe('the compare page (its two clusters are in the query)', () => {
    const compareRoute = () => ({
      name: 'compare', params: {},
      query: { lc: 'a', lt: 'apps.deployments', lns: 'web', ln: 'api', rc: 'b', rt: 'apps.deployments', rns: 'web', rn: 'api' },
    })

    it('is left when either side\'s cluster leaves the catalog', async () => {
      await setList([direct('a'), direct('b'), direct('c')])
      mountRule()
      route.value = compareRoute() as never
      await setList([direct('a'), direct('c')])
      await advance(CATALOG_REMOVED_GRACE_MS)
      expect(replace).toHaveBeenCalledWith('/')
    })

    it('is re-read on a changed identity only while both clusters remain', async () => {
      await setList([direct('a'), direct('b')])
      route.value = compareRoute() as never
      mountRule()
      const identity = () => window.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'identity' } }))
      const epoch = dataViewEpoch.value
      identity()
      await setList([direct('a'), direct('b')], 'loading')
      await setList([direct('a'), direct('b')])
      expect(dataViewEpoch.value).toBe(epoch + 1)
      identity()
      await setList([direct('a'), direct('b')], 'loading')
      await setList([direct('a')])
      expect(dataViewEpoch.value).toBe(epoch + 1)
    })

    it('sends a link naming a missing cluster home', async () => {
      await setList([direct('a')])
      mountRule()
      route.value = compareRoute() as never
      await nextTick()
      await advance(CATALOG_REMOVED_GRACE_MS)
      expect(replace).toHaveBeenCalledWith('/')
    })
  })

  it('keeps port-forward sessions of a departed cluster', async () => {
    await setList([direct('a'), direct('b')])
    mountRule()
    const pf = usePortForwardStore()
    pf.sessions.set('pf-1', {
      sessionId: 'pf-1', clusterId: 'b', namespace: 'n', targetType: 'pod', targetName: 'p',
      targetPort: 80, localPort: 8080, createdAt: new Date(), status: 'active', mode: 'remote',
    })
    const close = vi.spyOn(pf, 'closeSession')
    await setList([direct('a')])
    await advance(CATALOG_REMOVED_GRACE_MS)
    expect(close).not.toHaveBeenCalled()
    expect(pf.sessions.has('pf-1')).toBe(true)
  })
})
