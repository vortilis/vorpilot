/**
 * catalogCleanupMethods.test.ts — the per-store cleanup methods the
 * catalog rule calls: bottom-panel tabs of one cluster (pod and shell tabs),
 * recent views of one cluster, table state by exact cluster (a context name
 * may contain '/'), and cancelling open action dialogs without touching
 * progress dialogs.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'

vi.mock('@/services/scoutClient', () => ({
  isWailsMode: false,
  useScoutClient: () => ({}),
}))

import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import { useRecentViewsStore } from '@/stores/recentViewsStore'
import { useTableStateStore } from '@/stores/tableStateStore'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useClusterCacheStore } from '@/stores/clusterCache'

const state = { focusedKey: null, selectedKeys: [], scrollTop: 0, sortColumnKey: null, sortDirection: 'asc' as const }

beforeEach(() => setActivePinia(createPinia()))

describe('bottomPanelStore.removeTabsForCluster', () => {
  it('closes pod and cluster-shell tabs of the cluster only', () => {
    const panel = useBottomPanelStore()
    const ref = (clusterId: string) => ({ clusterId, namespace: 'n', name: 'p', kind: 'Pod' })
    // Set directly: how a tab is opened is not what this test is about.
    panel.tabs = [
      { id: 't1', type: 'yaml', label: 'gone yaml', icon: 'x', createdAt: 1, resourceRef: ref('gone') },
      { id: 't2', type: 'deploy', label: 'gone deploy', icon: 'x', createdAt: 2, shellClusterId: 'gone' },
      { id: 't3', type: 'yaml', label: 'kept yaml', icon: 'x', createdAt: 3, resourceRef: ref('kept') },
    ]
    panel.activeTabId = 't1'
    panel.removeTabsForCluster('gone')
    expect(panel.tabs.map(t => t.label)).toEqual(['kept yaml'])
    expect(panel.activeTabId).toBe(panel.tabs[0].id)
  })
})

describe('recentViewsStore.removeViewsForCluster', () => {
  it('drops the views of the cluster', () => {
    const recent = useRecentViewsStore()
    recent.addView({ path: '/c/gone/pods', cluster: 'gone', namespace: 'All', label: 'Pods', icon: 'Box' })
    recent.addView({ path: '/c/kept/pods', cluster: 'kept', namespace: 'All', label: 'Pods', icon: 'Box' })
    recent.removeViewsForCluster('gone')
    expect(recent.views.map(v => v.cluster)).toEqual(['kept'])
  })
})

describe('tableStateStore.clearCluster', () => {
  it('matches the cluster part exactly, also with slashes in the name', () => {
    const table = useTableStateStore()
    const arn = 'arn:aws:eks:eu-west-1:1:cluster/prod'
    table.save(`${arn}/pods/all`, state)
    table.save(`${arn}/deployments/default`, state)
    table.save('arn:aws:eks:eu-west-1:1:cluster/prod-2/pods/all', state)
    table.save('arn:aws:eks:eu-west-1:1:cluster/pods/all', state)
    table.clearCluster(arn)
    expect(table.has(`${arn}/pods/all`)).toBe(false)
    expect(table.has(`${arn}/deployments/default`)).toBe(false)
    expect(table.has('arn:aws:eks:eu-west-1:1:cluster/prod-2/pods/all')).toBe(true)
    expect(table.has('arn:aws:eks:eu-west-1:1:cluster/pods/all')).toBe(true)
  })
})

describe('clusterCache.resetForIdentity', () => {
  it('drops other clusters and empties the kept one except the named slots', () => {
    const cache = useClusterCacheStore()
    const stopPods = vi.fn()
    const stopNamespaces = vi.fn()
    const pods = cache.getResourceSlot('a', 'core/v1/pods/ns:*')
    pods.data = [{ name: 'p' } as never]
    cache.setSlotSubscription('a', 'core/v1/pods/ns:*', stopPods)
    const namespaces = cache.getResourceSlot('a', 'core/v1/namespaces/cluster')
    namespaces.data = [{ name: 'default' } as never]
    cache.setSlotSubscription('a', 'core/v1/namespaces/cluster', stopNamespaces)
    cache.getResourceSlot('b', 'core/v1/pods/ns:*')

    cache.resetForIdentity('a', ['core/v1/namespaces/cluster'])

    expect(cache.hasCluster('b')).toBe(false)
    expect(stopPods).toHaveBeenCalledTimes(1)
    expect(cache.getSlotIfExists('a', 'core/v1/pods/ns:*')?.data).toEqual([])
    expect(stopNamespaces).not.toHaveBeenCalled()
    expect(cache.getSlotIfExists('a', 'core/v1/namespaces/cluster')?.data).toHaveLength(1)
  })

  it('drops everything when no cluster is kept', () => {
    const cache = useClusterCacheStore()
    cache.getResourceSlot('a', 'core/v1/pods/ns:*')
    cache.resetForIdentity(null, [])
    expect(cache.hasCluster('a')).toBe(false)
  })
})

describe('actionDialogsStore.dismissActionDialogs', () => {
  it('cancels the confirmation and custom dialogs, keeps progress', async () => {
    const dialogs = useActionDialogsStore()
    const confirmed = dialogs.confirm({ title: 'Delete?', message: 'x' } as never)
    const drained = dialogs.showCustomDialog('action.drain', { node: {} })
    dialogs.showProgress('drain-1', { title: 'Draining', current: 0, total: 1 })

    dialogs.dismissActionDialogs()

    await expect(confirmed).resolves.toBe('cancel')
    await expect(drained).resolves.toBeNull()
    expect(dialogs.isConfirmOpen).toBe(false)
    expect(dialogs.getCustomDialog('action.drain')).toBeUndefined()
    expect(dialogs.getProgress('drain-1')).toBeDefined()
  })
})
