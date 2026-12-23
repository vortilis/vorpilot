/**
 * useHealthNetwork.release.test.ts — the network part of Cluster Dashboard
 * hands its three slots (services, ingresses, network policies — the list
 * slots too) back to the cache with the handles it registered when it is
 * released (unmount, cluster change), and keeps them through a pause (gate
 * closed, restart on the same cluster) so the dimmed dashboard keeps its data.
 * The scout client and the cache are mocks.
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { mount } from '@vue/test-utils'

const watchResourcesMock = vi.fn()
const releaseMock = vi.fn()

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ watchResources: (...args: unknown[]) => watchResourcesMock(...args) }),
}))
vi.mock('@/stores/clusterCache', () => ({
  useClusterCacheStore: () => ({
    cacheVersion: ref(0),
    getResourceSlot: vi.fn(),
    getSlotIfExists: vi.fn(),
    setSlotSubscription: vi.fn(),
    releaseSlotSubscription: (...args: unknown[]) => releaseMock(...args),
    cancelBulkSync: vi.fn(),
  }),
}))
vi.mock('@/config/resourceEventHandlers', () => ({ handleGenericCellsEvent: vi.fn() }))

import { useHealthNetwork } from '../useHealthNetwork'

function mountComposable(clusterId = 'cluster-a') {
  let result: ReturnType<typeof useHealthNetwork> | undefined
  const wrapper = mount(defineComponent({
    setup() {
      result = useHealthNetwork(ref(clusterId))
      return {}
    },
    template: '<div />',
  }))
  return { result: result!, wrapper }
}

const KEYS = ['core/v1/services/ns:*', 'networking.k8s.io/v1/ingresses/ns:*', 'networking.k8s.io/v1/networkpolicies/ns:*']

describe('useHealthNetwork — slot release', () => {
  beforeEach(() => {
    watchResourcesMock.mockReset()
    releaseMock.mockClear()
  })

  test('unmount hands the three slots back with their handles', () => {
    const handles = [vi.fn(), vi.fn(), vi.fn()]
    for (const h of handles) watchResourcesMock.mockReturnValueOnce(h)
    const { result, wrapper } = mountComposable()
    result.start()

    wrapper.unmount()

    for (const h of handles) expect(h).toHaveBeenCalled()
    KEYS.forEach((key, i) => expect(releaseMock).toHaveBeenCalledWith('cluster-a', key, handles[i]))
    expect(releaseMock).toHaveBeenCalledTimes(3)
  })

  test('a pause keeps the slots until the release', () => {
    watchResourcesMock.mockReturnValue(vi.fn())
    const { result } = mountComposable()
    result.start()

    result.stop(false)
    expect(releaseMock).not.toHaveBeenCalled()

    result.stop()
    expect(releaseMock).toHaveBeenCalledTimes(3)
  })
})
