/**
 * useOpenCluster.test.ts — the one rule every surface opens a cluster by: a
 * healthy or remote cluster opens at once; any other only after a successful
 * probe that is still the latest intent, with the route still on the cluster
 * it was on and the cluster still in the catalog.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { useOpenCluster } from '../useOpenCluster'
import type { ClusterInfo } from '@/services/adapters/types'

const route = reactive({ params: {} as Record<string, string> })
vi.mock('vue-router', () => ({
  useRoute: () => route,
}))

const probeAndSwitch = vi.fn()
const catalog = reactive({
  clusters: [] as Partial<ClusterInfo>[],
  probeAndSwitch: (ctx: string) => probeAndSwitch(ctx),
})
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => catalog,
}))

function cluster(context: string, status: string, provider?: string): ClusterInfo {
  return { context, name: context, server: '', status, provider } as ClusterInfo
}

describe('useOpenCluster', () => {
  const navigate = vi.fn()

  beforeEach(() => {
    navigate.mockReset()
    probeAndSwitch.mockReset()
    route.params = {}
    catalog.clusters = [{ context: 'a' }, { context: 'b' }]
  })

  it('opens a healthy cluster without a probe', async () => {
    await useOpenCluster().openCluster(cluster('a', 'CLUSTER_STATUS_HEALTHY'), navigate)
    expect(probeAndSwitch).not.toHaveBeenCalled()
    expect(navigate).toHaveBeenCalledWith('a')
  })

  it('opens a remote cluster without a probe', async () => {
    await useOpenCluster().openCluster(cluster('a', 'CLUSTER_STATUS_UNKNOWN', 'CLUSTER_PROVIDER_REMOTE'), navigate)
    expect(probeAndSwitch).not.toHaveBeenCalled()
    expect(navigate).toHaveBeenCalledWith('a')
  })

  it('probes any other cluster and opens it when the probe succeeds', async () => {
    probeAndSwitch.mockResolvedValue(true)
    await useOpenCluster().openCluster(cluster('b', 'CLUSTER_STATUS_UNVERIFIED'), navigate)
    expect(probeAndSwitch).toHaveBeenCalledWith('b')
    expect(navigate).toHaveBeenCalledWith('b')
  })

  it('does not open after a failed or superseded probe', async () => {
    probeAndSwitch.mockResolvedValue(false)
    await useOpenCluster().openCluster(cluster('b', 'CLUSTER_STATUS_UNHEALTHY'), navigate)
    expect(navigate).not.toHaveBeenCalled()
  })

  it('does not open when the route moved to another cluster mid-probe', async () => {
    probeAndSwitch.mockImplementation(async () => {
      route.params = { cluster: 'a' }
      return true
    })
    await useOpenCluster().openCluster(cluster('b', 'CLUSTER_STATUS_UNVERIFIED'), navigate)
    expect(navigate).not.toHaveBeenCalled()
  })

  it('does not open a cluster that left the catalog mid-probe', async () => {
    probeAndSwitch.mockImplementation(async () => {
      catalog.clusters = [{ context: 'a' }]
      return true
    })
    await useOpenCluster().openCluster(cluster('b', 'CLUSTER_STATUS_UNVERIFIED'), navigate)
    expect(navigate).not.toHaveBeenCalled()
  })
})
