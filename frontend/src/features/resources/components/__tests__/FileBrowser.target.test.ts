/**
 * FileBrowser.target.test.ts — the component opens its target on
 * mount and switches the store to a new one when any part of the target
 * (cluster, namespace, pod, container) changes in its props, and resets the
 * store on unmount. The store is a mock: only the wiring is under test.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { shallowMount, flushPromises } from '@vue/test-utils'

const store = vi.hoisted(() => ({
  open: vi.fn(async () => {}),
  reset: vi.fn(),
  currentPath: '/tmp',
  files: [],
  selectedFiles: new Set<string>(),
  selectedCount: 0,
  isLoading: false,
  error: null,
  activeOperation: null,
  downloadProgress: null,
  uploadProgress: null,
  canDownload: false,
  canDelete: false,
  hasNativeUpload: false,
}))
vi.mock('@/stores/fileBrowserStore', () => ({ useFileBrowserStore: () => store }))

import FileBrowser from '../FileBrowser.vue'

const hub = { clusterId: 'hub-cluster', namespace: 'upload-test', podName: 'upload-target', container: 'upload-target' }

describe('FileBrowser — target', () => {
  beforeEach(() => {
    store.open.mockClear()
    store.reset.mockClear()
  })

  it('opens its target on mount', async () => {
    shallowMount(FileBrowser, { props: hub })
    await flushPromises()
    expect(store.open).toHaveBeenCalledTimes(1)
    expect(store.open).toHaveBeenCalledWith(hub)
  })

  it.each([
    ['cluster', { clusterId: 'remote-92eebd93' }],
    ['namespace', { namespace: 'default' }],
    ['pod', { podName: 'other' }],
    ['container', { container: 'sidecar' }],
  ])('switches the store to the new target when the %s changes', async (_part, change) => {
    const wrapper = shallowMount(FileBrowser, { props: hub })
    await flushPromises()
    await wrapper.setProps(change)
    await flushPromises()
    expect(store.open).toHaveBeenCalledTimes(2)
    expect(store.open).toHaveBeenLastCalledWith({ ...hub, ...change })
  })

  it('resets the store on unmount', async () => {
    const wrapper = shallowMount(FileBrowser, { props: hub })
    await flushPromises()
    wrapper.unmount()
    expect(store.reset).toHaveBeenCalledTimes(1)
  })
})
