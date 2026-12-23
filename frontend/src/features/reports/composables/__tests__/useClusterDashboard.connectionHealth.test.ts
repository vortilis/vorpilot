/**
 * useClusterDashboard.connectionHealth.test.ts — the worst-of connection state
 * of the Cluster Dashboard overview: the authoritative unreachable
 * signal outranks a remote cluster's DEGRADED, DEGRADED (amber, nothing
 * stopped) outranks the per-stream states, and the "Degraded · <reason>"
 * summary passes through for the top bar's tooltip.
 *
 * Child composables and the subscription gate are mocked with writable refs
 * so each precedence row is set directly.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { ref, defineComponent } from 'vue'
import { mount } from '@vue/test-utils'

type StreamHealth = 'live' | 'reconnecting' | 'error' | null
const nodesHealth = ref<StreamHealth>(null)
const networkHealth = ref<StreamHealth>(null)
const gate = {
  canSubscribe: ref(true),
  unreachable: ref(false),
  degraded: ref(false),
  degradedSummary: ref<string | undefined>(undefined),
}

vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ subscribeGreenPulse: () => () => {} }),
}))
vi.mock('../useHealthStats', () => ({
  useHealthStats: () => ({
    cpuTotal: ref({}), ramTotal: ref({}), pvcList: ref([]), diskList: ref([]),
    pollingProgress: ref({ state: 'idle' }),
    startPolling: vi.fn(), stopPolling: vi.fn(), kick: vi.fn(),
  }),
}))
vi.mock('../useHealthNodes', () => ({
  useHealthNodes: () => ({
    nodeSummary: ref({}), podSummary: ref({}),
    nodeNames: ref([]), nodeCapacityMap: ref(new Map()), nodeRequestsMap: ref(new Map()),
    connectionHealth: nodesHealth,
    start: vi.fn(), stop: vi.fn(),
  }),
}))
vi.mock('../useHealthEvents', () => ({
  useHealthEvents: () => ({ eventGroups: ref([]), start: vi.fn(), stop: vi.fn() }),
}))
vi.mock('../useHealthNetwork', () => ({
  useHealthNetwork: () => ({
    networkIssues: ref([]), ingressIssues: ref([]), networkPolicies: ref([]),
    connectionHealth: networkHealth,
    start: vi.fn(), stop: vi.fn(),
  }),
}))
vi.mock('@/composables/useClusterSubscriptionGate', () => ({
  useClusterSubscriptionGate: () => gate,
}))

import { useClusterDashboard } from '../useClusterDashboard'

function mountOrchestrator() {
  let api!: ReturnType<typeof useClusterDashboard>
  mount(defineComponent({
    setup() { api = useClusterDashboard(ref('remote-a')); return () => null },
  }))
  return api
}

describe('useClusterDashboard — connectionHealth precedence', () => {
  beforeEach(() => {
    nodesHealth.value = 'live'
    networkHealth.value = 'live'
    gate.unreachable.value = false
    gate.degraded.value = false
    gate.degradedSummary.value = undefined
  })

  it.each([
    { name: 'all streams live', unreachable: false, degraded: false, nodes: 'live', want: 'live' },
    { name: 'a stream reconnecting', unreachable: false, degraded: false, nodes: 'reconnecting', want: 'reconnecting' },
    { name: 'DEGRADED over a stream error', unreachable: false, degraded: true, nodes: 'error', want: 'degraded' },
    { name: 'DEGRADED over live streams', unreachable: false, degraded: true, nodes: 'live', want: 'degraded' },
    { name: 'unreachable over DEGRADED', unreachable: true, degraded: true, nodes: 'live', want: 'unreachable' },
  ] as { name: string; unreachable: boolean; degraded: boolean; nodes: StreamHealth; want: string }[])(
    '$name → $want',
    ({ unreachable, degraded, nodes, want }) => {
      gate.unreachable.value = unreachable
      gate.degraded.value = degraded
      nodesHealth.value = nodes
      expect(mountOrchestrator().connectionHealth.value).toBe(want)
    },
  )

  it('passes the degraded summary through for the tooltip', () => {
    gate.degraded.value = true
    gate.degradedSummary.value = 'Degraded · tunnel unavailable'
    expect(mountOrchestrator().degradedSummary.value).toBe('Degraded · tunnel unavailable')
  })
})
