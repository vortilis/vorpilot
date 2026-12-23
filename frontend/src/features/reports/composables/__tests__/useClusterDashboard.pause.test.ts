/**
 * useClusterDashboard.pause.test.ts — the dashboard orchestrator
 * only pauses its slot-holding parts (nodes, network) when the cluster leaves
 * the subscribable state — the dimmed dashboard keeps its data ("data may be
 * stale") — and releases them on a cluster change, a restart pauses too,
 * and unmount releases. Child composables and the gate are mocks.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { defineComponent, nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'

const nodes = { start: vi.fn(), stop: vi.fn(), hold: vi.fn() }
const network = { start: vi.fn(), stop: vi.fn(), hold: vi.fn() }
const gate = vi.hoisted(() => ({ canSubscribe: null as unknown as { value: boolean } }))

vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ subscribeGreenPulse: () => () => {} }),
}))
vi.mock('../useHealthStats', () => ({
  useHealthStats: () => ({
    cpuTotal: ref({}), ramTotal: ref({}), pvcList: ref([]), diskList: ref([]), diskSummary: ref({}),
    pollingProgress: ref({ state: 'idle' }), startPolling: vi.fn(), stopPolling: vi.fn(), kick: vi.fn(),
  }),
}))
vi.mock('../useHealthNodes', () => ({
  useHealthNodes: () => ({
    nodeSummary: ref({}), podSummary: ref({}), nodeNames: ref([]), nodeCapacityMap: ref(new Map()),
    nodeRequestsMap: ref(new Map()), connectionHealth: ref(null), start: nodes.start, stop: nodes.stop,
    hold: nodes.hold,
  }),
}))
vi.mock('../useHealthEvents', () => ({
  useHealthEvents: () => ({ eventGroups: ref([]), start: vi.fn(), stop: vi.fn() }),
}))
vi.mock('../useHealthNetwork', () => ({
  useHealthNetwork: () => ({
    networkIssues: ref([]), serviceSummary: ref({}), ingressIssues: ref([]), networkPolicies: ref([]),
    connectionHealth: ref(null), start: network.start, stop: network.stop, hold: network.hold,
  }),
}))
vi.mock('@/composables/useClusterSubscriptionGate', async () => {
  const { ref: r } = await import('vue')
  gate.canSubscribe = r(true)
  return {
    useClusterSubscriptionGate: () => ({
      canSubscribe: gate.canSubscribe, unreachable: r(false), degraded: r(false), degradedSummary: r(undefined),
    }),
  }
})

import { useClusterDashboard } from '../useClusterDashboard'

const mounted: Array<ReturnType<typeof mount>> = []

function mountOrchestrator() {
  const clusterId = ref('c1')
  let result: ReturnType<typeof useClusterDashboard> | undefined
  const wrapper = mount(defineComponent({
    setup() { result = useClusterDashboard(clusterId); return {} },
    template: '<div />',
  }))
  mounted.push(wrapper)
  return { wrapper, clusterId, result: result! }
}

describe('useClusterDashboard — pause vs release', () => {
  beforeEach(() => {
    // An orchestrator left mounted would react to the gate reset below
    for (const wrapper of mounted.splice(0)) {
      try { wrapper.unmount() } catch { /* already unmounted by the test */ }
    }
    gate.canSubscribe.value = true
    for (const fn of [nodes.start, nodes.stop, nodes.hold, network.start, network.stop, network.hold]) fn.mockClear()
  })

  it('mounted while the gate is closed: holds the cached slots, starts nothing', () => {
    gate.canSubscribe.value = false
    mountOrchestrator()
    expect(nodes.start).not.toHaveBeenCalled()
    expect(nodes.hold).toHaveBeenCalledTimes(1)
    expect(network.hold).toHaveBeenCalledTimes(1)
  })

  it('a cluster change while the gate is closed releases the old slots and holds the new ones', async () => {
    gate.canSubscribe.value = false
    const { clusterId } = mountOrchestrator()
    nodes.hold.mockClear()
    clusterId.value = 'c2'
    await nextTick()
    expect(nodes.stop).toHaveBeenLastCalledWith(true)
    expect(nodes.hold).toHaveBeenCalledTimes(1)
    expect(nodes.start).not.toHaveBeenCalled()
  })

  it('pauses (keeps the slots) when the gate closes on the same cluster', async () => {
    mountOrchestrator()
    gate.canSubscribe.value = false
    await nextTick()
    expect(nodes.stop).toHaveBeenLastCalledWith(false)
    expect(network.stop).toHaveBeenLastCalledWith(false)
  })

  it('releases on a cluster change and on unmount', async () => {
    const { wrapper, clusterId } = mountOrchestrator()
    clusterId.value = 'c2'
    await nextTick()
    expect(nodes.stop).toHaveBeenLastCalledWith(true)
    expect(network.stop).toHaveBeenLastCalledWith(true)

    wrapper.unmount()
    expect(nodes.stop).toHaveBeenLastCalledWith(true)
  })

  it('a restart pauses', () => {
    const { result } = mountOrchestrator()
    result.restartAll()
    expect(nodes.stop).toHaveBeenLastCalledWith(false)
    expect(nodes.start).toHaveBeenCalledTimes(2) // mount + restart
  })
})
