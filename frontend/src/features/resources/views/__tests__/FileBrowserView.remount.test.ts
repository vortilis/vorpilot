/**
 * FileBrowserView.remount.test.ts — end to end in the frontend: the
 * real FileBrowserView, FileBrowser and fileBrowserStore under a router-view
 * keyed by routeViewKey with AppLayout's KeepAlive shape. Navigating from the
 * file browser of a pod to the same pod name on another cluster remounts the
 * view; the old instance resets the store before the new one opens its target
 * (opening in setup or onBeforeMount would leave the new view
 * empty), so the listing and every action follow the cluster in the URL.
 * Leaf UI components are stubbed; the scout client and keyboard are mocks.
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { computed, defineComponent, h, KeepAlive } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'
import { createRouter, createMemoryHistory, RouterView, useRoute } from 'vue-router'
import { createPinia, setActivePinia } from 'pinia'

const mockClient = vi.hoisted(() => ({
  listFiles: vi.fn(),
  getManifest: vi.fn(),
  deleteFiles: vi.fn(),
}))
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => mockClient,
  ScoutClientKey: Symbol('ScoutClientKey'),
  isWailsMode: false,
}))
vi.mock('@/composables/keyboard', () => ({
  useKeyboardManager: () => ({ registerLayer: () => {}, unregisterLayer: () => {} }),
}))

import FileBrowserView from '../FileBrowserView.vue'
import { useFileBrowserStore } from '@/stores/fileBrowserStore'
import { routeViewKey } from '@/lib/routeViewKey'
import { dataViewEpoch } from '@/composables/useIdentityChange'

const slot = { template: '<div><slot /></div>' }
const stubs = {
  DropdownMenu: slot, DropdownMenuTrigger: slot, DropdownMenuContent: slot, DropdownMenuItem: slot,
  PathBreadcrumb: true, FileList: true, FileProgressModal: true, ConfirmDialog: true,
}

const query = '?ns=upload-test&container=upload-target'
const hubPath = `/c/hub-cluster/pods/upload-target/files${query}`
const remotePath = `/c/remote-92eebd93/pods/upload-target/files${query}`

function harness() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/c/:cluster/:resourceType/:name/files', name: 'files', component: FileBrowserView, meta: { isDetail: true } },
      { path: '/c/:cluster/:resourceType/:name', name: 'resource-detail', component: { render: () => null }, meta: { isDetail: true } },
    ],
  })
  const Layout = defineComponent({
    setup() {
      const route = useRoute()
      const key = computed(() => routeViewKey(route, dataViewEpoch.value))
      return () => h(RouterView, null, {
        default: ({ Component }: { Component: unknown }) =>
          h(KeepAlive, { include: ['ResourceView'], max: 1 }, [Component ? h(Component as never, { key: key.value }) : null]),
      })
    },
  })
  mount(Layout, { global: { plugins: [router], stubs } })
  return router
}

describe('FileBrowserView — same pod name on another cluster', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockClient.listFiles.mockReset().mockImplementation(async (ctx: { clusterId: string }) =>
      ctx.clusterId === 'hub-cluster' ? [{ name: 'only-on-hub.bin', type: 'file', size: 100 }] : [])
    mockClient.getManifest.mockReset().mockResolvedValue({
      manifest: JSON.stringify({ spec: { containers: [{ name: 'upload-target' }] } }),
    })
    mockClient.deleteFiles.mockReset().mockResolvedValue(undefined)
  })

  it('lists and deletes on the cluster in the URL after the switch', async () => {
    const router = harness()
    const store = useFileBrowserStore()
    await router.push(hubPath)
    await flushPromises()
    expect(store.files.map(f => f.name)).toEqual(['only-on-hub.bin'])
    store.toggleSelection('only-on-hub.bin')

    await router.push(remotePath)
    await flushPromises()

    expect(store.context?.clusterId).toBe('remote-92eebd93')
    expect(mockClient.listFiles).toHaveBeenLastCalledWith(
      { clusterId: 'remote-92eebd93', namespace: 'upload-test', podName: 'upload-target', container: 'upload-target' },
      '/tmp',
    )
    expect(store.files).toEqual([])
    expect(store.selectedCount).toBe(0)
    // The new view fetched its own container list.
    expect(mockClient.getManifest).toHaveBeenCalledTimes(2)
    expect(mockClient.getManifest).toHaveBeenLastCalledWith(expect.objectContaining({ clusterId: 'remote-92eebd93' }))

    await store.deleteSelected()
    expect(mockClient.deleteFiles).not.toHaveBeenCalled()
  })
})
