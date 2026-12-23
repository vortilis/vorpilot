/**
 * useClusterDashboard.test.ts — Unit tests for the orchestrator's filtered
 * green-pulse → stats.kick() wiring.
 *
 * Strategy: mock the four child composables (useHealthNodes / useHealthStats /
 * useHealthEvents / useHealthNetwork) and the subscription gate so the
 * orchestrator is isolated. useClustersStore is mocked to expose a real
 * subscribeGreenPulse backed by a local Set, plus a spy `kick` on the
 * useHealthStats mock. Mount in a setup context so onMounted/onUnmounted run.
 *
 * Four contracts:
 *  - green pulse for OWN clusterId + state 'retrying'        → kick()
 *  - state !== 'retrying' (polling/done/idle/error)          → no kick
 *  - pulse for a DIFFERENT clusterId                         → no kick
 *  - pulse after unmount (subscription torn down)            → no kick
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { ref, defineComponent } from 'vue'
import { mount } from '@vue/test-utils'

const kickMock = vi.fn()
const pollingProgress = ref<{ state: string }>({ state: 'retrying' })
let greenListeners: Set<(ctx: string) => void>

vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({
    subscribeGreenPulse: (fn: (ctx: string) => void) => {
      greenListeners.add(fn)
      return () => greenListeners.delete(fn)
    },
  }),
}))

vi.mock('../useHealthStats', () => ({
  useHealthStats: () => ({
    cpuTotal: ref({}), ramTotal: ref({}), pvcList: ref([]), diskList: ref([]),
    pollingProgress,
    startPolling: vi.fn(), stopPolling: vi.fn(), kick: kickMock,
  }),
}))

vi.mock('../useHealthNodes', () => ({
  useHealthNodes: () => ({
    nodeSummary: ref({}), podSummary: ref({}),
    nodeNames: ref([]), nodeCapacityMap: ref(new Map()), nodeRequestsMap: ref(new Map()),
    connectionHealth: ref(null),
    start: vi.fn(), stop: vi.fn(),
  }),
}))

vi.mock('../useHealthEvents', () => ({
  useHealthEvents: () => ({
    eventGroups: ref([]),
    start: vi.fn(), stop: vi.fn(),
  }),
}))

vi.mock('../useHealthNetwork', () => ({
  useHealthNetwork: () => ({
    networkIssues: ref([]), ingressIssues: ref([]), networkPolicies: ref([]),
    connectionHealth: ref(null),
    start: vi.fn(), stop: vi.fn(),
  }),
}))

vi.mock('@/composables/useClusterSubscriptionGate', () => ({
  useClusterSubscriptionGate: () => ({ canSubscribe: ref(true) }),
}))

import { useClusterDashboard } from '../useClusterDashboard'

function mountOrchestrator(clusterId = 'aws') {
  let api!: ReturnType<typeof useClusterDashboard>
  const wrapper = mount(defineComponent({
    setup() { api = useClusterDashboard(ref(clusterId)); return () => null },
  }))
  return { api, wrapper }
}

describe('useClusterDashboard — filtered green-pulse kick', () => {
  beforeEach(() => {
    kickMock.mockReset()
    greenListeners = new Set()
    pollingProgress.value = { state: 'retrying' }
  })

  it('calls kick() on a green pulse for own clusterId when state === retrying', () => {
    mountOrchestrator('aws')
    greenListeners.forEach((fn) => fn('aws'))
    expect(kickMock).toHaveBeenCalledTimes(1)
  })

  it('does NOT call kick() when state !== retrying (polling/done/idle)', () => {
    pollingProgress.value = { state: 'polling' }
    mountOrchestrator('aws')
    greenListeners.forEach((fn) => fn('aws'))
    expect(kickMock).not.toHaveBeenCalled()
  })

  it('does NOT call kick() for a different clusterId', () => {
    mountOrchestrator('aws')
    greenListeners.forEach((fn) => fn('gcp'))
    expect(kickMock).not.toHaveBeenCalled()
  })

  it('does NOT call kick() after unmount (subscription torn down)', () => {
    const { wrapper } = mountOrchestrator('aws')
    wrapper.unmount()
    greenListeners.forEach((fn) => fn('aws'))   // listener set is now empty
    expect(kickMock).not.toHaveBeenCalled()
  })

  // --- Filter-boundary hardening ---

  it('does NOT call kick() when state === "error" (non-retrying, distinct from polling/done)', () => {
    // The baseline no-op case uses 'polling'. 'error' is a different non-'retrying'
    // value the filter must also exclude — pins the predicate as a strict
    // === 'retrying' equality, not a "truthy / not-idle" check.
    pollingProgress.value = { state: 'error' }
    mountOrchestrator('aws')
    greenListeners.forEach((fn) => fn('aws'))
    expect(kickMock).not.toHaveBeenCalled()
  })

  it('fires kick() on EACH HEALTHY→HEALTHY re-broadcast while retrying (no value-diff suppression)', () => {
    // The store emits one pulse per HEALTHY MODIFIED, including a HEALTHY→HEALTHY
    // re-broadcast. The orchestrator must act on every pulse while 'retrying' —
    // it must NOT collapse repeated pulses (no debounce/value-diff was added,
    // by design). Two pulses → two kicks.
    mountOrchestrator('aws')
    greenListeners.forEach((fn) => fn('aws'))
    greenListeners.forEach((fn) => fn('aws'))
    expect(kickMock).toHaveBeenCalledTimes(2)
  })
})
