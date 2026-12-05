/**
 * useClusterNamespaces.test.ts — a cluster's namespaces for the namespace
 * pick: read once through the first healthy context, sorted; not asked of a
 * cluster that is not connected; null when the read fails; an older answer
 * dropped.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { useClusterNamespaces } from '../useClusterNamespaces'

const listResources = vi.fn()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ listResources: (r: unknown) => listResources(r) }) }))

const catalog = reactive({ clusters: [] as { context: string; status: string }[] })
vi.mock('@/stores/clustersStore', () => ({ useClustersStore: () => catalog }))

const items = (...names: string[]) => ({ items: names.map(name => ({ metadata: { name } })) })

describe('useClusterNamespaces', () => {
  beforeEach(() => {
    listResources.mockReset()
    catalog.clusters = [
      { context: 'down', status: 'CLUSTER_STATUS_UNHEALTHY' },
      { context: 'up', status: 'CLUSTER_STATUS_HEALTHY' },
    ]
  })

  it('reads through the first healthy context, sorted', async () => {
    listResources.mockResolvedValue(items('b', 'a'))
    const namespaces = useClusterNamespaces()
    await namespaces.load(['down', 'up'])
    expect(listResources).toHaveBeenCalledWith({ clusterId: 'up', namespace: '', resourceType: 'namespaces' })
    expect(namespaces.names.value).toEqual(['a', 'b'])
    expect(namespaces.loading.value).toBe(false)
  })

  it('does not ask a cluster that is not connected', async () => {
    const namespaces = useClusterNamespaces()
    await namespaces.load(['down', 'absent'])
    expect(listResources).not.toHaveBeenCalled()
    expect(namespaces.names.value).toBeNull()
  })

  it('stays null when the read fails', async () => {
    listResources.mockRejectedValue(new Error('forbidden'))
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const namespaces = useClusterNamespaces()
    await namespaces.load(['up'])
    expect(namespaces.names.value).toBeNull()
    warn.mockRestore()
  })

  it('drops an answer to an older request', async () => {
    let resolveOld: (v: unknown) => void = () => {}
    listResources.mockReturnValueOnce(new Promise(resolve => { resolveOld = resolve })).mockResolvedValueOnce(items('new'))
    const namespaces = useClusterNamespaces()
    const old = namespaces.load(['up'])
    await namespaces.load(['up'])
    resolveOld(items('old'))
    await old
    expect(namespaces.names.value).toEqual(['new'])
  })
})
