/**
 * discoveryStore.gvrReactivity.test.ts — a computed over getGVR follows the
 * snapshots even when its last read was a memo hit: the type leaving
 * discovery turns it null (a list page re-entered through KeepAlive, then its
 * CRD removed).
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { computed, ref } from 'vue'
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
const WIDGETS = { group: 'example.com', version: 'v1', name: 'widgets', kind: 'Widget', namespaced: true }

function snapshot(resources: object[]) {
  return { clusterId: 'c1', resources, resourceCount: resources.length }
}

beforeEach(() => {
  setActivePinia(createPinia())
  snaps.length = 0
})

describe('discoveryStore getGVR reactivity', () => {
  it('a memo hit still follows the next snapshot', async () => {
    const discovery = useDiscoveryStore()
    await discovery.subscribeToCluster('c1')
    snaps[0](snapshot([PODS, WIDGETS]))

    const routed = ref('example.com.widgets')
    const gvr = computed(() => discovery.getGVR(routed.value))
    expect(gvr.value?.resource).toBe('widgets') // first read fills the memo
    routed.value = 'pods'
    expect(gvr.value?.resource).toBe('pods')
    routed.value = 'example.com.widgets'
    expect(gvr.value?.resource).toBe('widgets') // memo hit

    snaps[0](snapshot([PODS])) // the CRD is gone
    expect(gvr.value).toBeNull()
  })
})
