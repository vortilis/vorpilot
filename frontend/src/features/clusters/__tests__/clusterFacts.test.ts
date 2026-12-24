/**
 * clusterFacts.test.ts — the unary fact reads of the cluster page and the
 * Clusters report: nodes paged with the continue token and folded; a dropped
 * read stops paging; failures read as no access / not ready / unavailable;
 * the report reads only eligible cards, at most two at a time, reloads on a
 * return to HEALTHY past the throttle, drops a cluster that left the catalog
 * and everything when it is left; the page reads only a HEALTHY cluster.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, reactive } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { ConnectError, Code } from '@connectrpc/connect'
import { factFailure, fetchNodeFacts, NODE_PAGE_LIMIT } from '../lib/factFetch'

const listResources = vi.fn()
const getResource = vi.fn()
const getApiGroups = vi.fn()
const getNamespaceScope = vi.fn()
const getPermissionsSummary = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ listResources, getResource, getApiGroups, getNamespaceScope, getPermissionsSummary }),
}))

const catalog = reactive({ clusters: [] as { context: string; status: string }[] })
vi.mock('@/stores/clustersStore', () => ({ useClustersStore: () => catalog }))

const { useClusterReportFacts, RELOAD_THROTTLE_MS } = await import('../useClusterReportFacts')
const { useClusterPageFacts } = await import('../useClusterPageFacts')

const node = (name: string) => ({ metadata: { name }, status: { conditions: [{ type: 'Ready', status: 'True' }] } })

describe('fetchNodeFacts', () => {
  beforeEach(() => listResources.mockReset())

  it('pages with the continue token and folds every page', async () => {
    listResources
      .mockResolvedValueOnce({ items: [node('a'), node('b')], continueToken: 't2' })
      .mockResolvedValueOnce({ items: [node('c')] })
    const result = await fetchNodeFacts({ listResources }, 'c1', () => true)
    expect(result).toMatchObject({ state: 'ready', value: { total: 3, ready: 3 } })
    expect(listResources.mock.calls.map(c => c[0].continueToken)).toEqual([undefined, 't2'])
    expect(listResources.mock.calls[0][0]).toMatchObject({ clusterId: 'c1', resourceType: 'nodes', namespace: '', limit: NODE_PAGE_LIMIT })
  })

  it('stops paging when the read is no longer current', async () => {
    let current = true
    listResources.mockImplementation(async () => { current = false; return { items: [node('a')], continueToken: 'more' } })
    expect(await fetchNodeFacts({ listResources }, 'c1', () => current)).toBeUndefined()
    expect(listResources).toHaveBeenCalledTimes(1)
  })

  it('keeps what was read when the continue token expires', async () => {
    listResources
      .mockResolvedValueOnce({ items: [node('a')], continueToken: 't2' })
      .mockRejectedValueOnce(new Error('rpc error: code = Internal desc = The provided continue parameter is too old'))
    expect(await fetchNodeFacts({ listResources }, 'c1', () => true)).toMatchObject({ state: 'ready', partial: true, value: { total: 1 } })
  })
})

describe('factFailure', () => {
  it.each([
    [new ConnectError('denied', Code.PermissionDenied), 'no-access'],
    [new Error('ListResources failed: rpc error: code = PermissionDenied desc = nodes is forbidden'), 'no-access'],
    [new Error('rpc error: code = FailedPrecondition desc = cluster "c" is not ready'), 'not-ready'],
    [new ConnectError('x', Code.Unavailable), 'unavailable'],
  ])('%s → %s', (err, state) => {
    expect(factFailure(err).state).toBe(state)
  })
})

/** An observer that reports every observed card on screen at once. */
class VisibleObserver {
  constructor(private callback: (entries: { target: Element; isIntersecting: boolean }[]) => void) {}
  observe(target: Element) { this.callback([{ target, isIntersecting: true }]) }
  unobserve() {}
  disconnect() {}
}

describe('useClusterReportFacts', () => {
  let wrapper: VueWrapper | null = null
  let api: ReturnType<typeof useClusterReportFacts>
  const eligibleSet = reactive(new Set<string>())

  beforeEach(() => { vi.stubGlobal('IntersectionObserver', VisibleObserver) })
  afterEach(() => { vi.unstubAllGlobals() })

  function mountReport() {
    wrapper = mount(defineComponent({
      setup() {
        api = useClusterReportFacts(context => eligibleSet.has(context) && catalog.clusters.find(c => c.context === context)?.status === 'CLUSTER_STATUS_HEALTHY')
        return () => h('div')
      },
    }))
  }

  beforeEach(() => {
    listResources.mockReset()
    eligibleSet.clear()
    catalog.clusters = []
  })
  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
    vi.useRealTimers()
  })

  it('reads only eligible cards, at most two at a time', async () => {
    const pending: ((v: unknown) => void)[] = []
    listResources.mockImplementation(() => new Promise(resolve => pending.push(resolve)))
    catalog.clusters = ['a', 'b', 'c', 'd'].map(context => ({ context, status: 'CLUSTER_STATUS_HEALTHY' }))
    ;['a', 'b', 'c'].forEach(c => eligibleSet.add(c))
    mountReport()
    for (const c of ['a', 'b', 'c', 'd']) api.observe(document.createElement('div'), c)
    await flushPromises()
    expect(listResources.mock.calls.map(c => c[0].clusterId)).toEqual(['a', 'b'])
    pending[0]({ items: [node('n')] })
    await flushPromises()
    expect(listResources.mock.calls.map(c => c[0].clusterId)).toEqual(['a', 'b', 'c'])
    expect(api.facts.value.get('a')).toMatchObject({ state: 'ready', value: { total: 1 } })
    expect(api.facts.value.has('d')).toBe(false)
  })

  it('reloads a cluster back to HEALTHY only past the throttle; drops one that left', async () => {
    vi.useFakeTimers()
    listResources.mockResolvedValue({ items: [node('n')] })
    catalog.clusters = [{ context: 'a', status: 'CLUSTER_STATUS_HEALTHY' }]
    eligibleSet.add('a')
    mountReport()
    api.observe(document.createElement('div'), 'a')
    await flushPromises()
    expect(listResources).toHaveBeenCalledTimes(1)

    catalog.clusters = [{ context: 'a', status: 'CLUSTER_STATUS_UNHEALTHY' }]
    await flushPromises()
    catalog.clusters = [{ context: 'a', status: 'CLUSTER_STATUS_HEALTHY' }]
    await flushPromises()
    expect(listResources).toHaveBeenCalledTimes(1) // within the throttle: kept
    expect(api.facts.value.get('a')?.state).toBe('ready')

    vi.advanceTimersByTime(RELOAD_THROTTLE_MS + 1)
    catalog.clusters = [{ context: 'a', status: 'CLUSTER_STATUS_UNHEALTHY' }]
    await flushPromises()
    catalog.clusters = [{ context: 'a', status: 'CLUSTER_STATUS_HEALTHY' }]
    await flushPromises()
    expect(listResources).toHaveBeenCalledTimes(2)

    catalog.clusters = []
    await flushPromises()
    expect(api.facts.value.has('a')).toBe(false)
  })

  it('ignores an answer that arrives after the report is left', async () => {
    let resolve: (v: unknown) => void = () => {}
    listResources.mockImplementation(() => new Promise(r => { resolve = r }))
    catalog.clusters = [{ context: 'a', status: 'CLUSTER_STATUS_HEALTHY' }]
    eligibleSet.add('a')
    mountReport()
    api.observe(document.createElement('div'), 'a')
    await flushPromises()
    const facts = api.facts
    wrapper?.unmount()
    wrapper = null
    resolve({ items: [node('n')], continueToken: 'more' })
    await flushPromises()
    expect(facts.value.size).toBe(0)
    expect(listResources).toHaveBeenCalledTimes(1)
  })
})

describe('useClusterPageFacts', () => {
  let wrapper: VueWrapper | null = null
  const state = reactive({ context: 'c1', healthy: true })
  let api: ReturnType<typeof useClusterPageFacts>

  beforeEach(() => {
    for (const fn of [listResources, getResource, getApiGroups, getNamespaceScope, getPermissionsSummary]) fn.mockReset()
    listResources.mockResolvedValue({ items: [node('a')] })
    getResource.mockResolvedValue({ object: { metadata: { creationTimestamp: '2024-01-02T00:00:00Z', uid: 'u-1' } } })
    getApiGroups.mockResolvedValue({ groups: [{ name: 'cert-manager.io', version: 'v1', resourceCount: 6 }, { name: 'metrics.k8s.io', version: 'v1beta1', resourceCount: 2 }] })
    getNamespaceScope.mockResolvedValue({ limited: false, namespaces: [{}, {}], truncated: false, problem: '', contextNamespace: '', unlistedNoAccess: false })
    getPermissionsSummary.mockRejectedValue(new Error('rpc error: code = PermissionDenied desc = x'))
    state.context = 'c1'
    state.healthy = true
  })
  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  function mountPage() {
    wrapper = mount(defineComponent({
      setup() {
        api = useClusterPageFacts(() => state.context, () => state.healthy)
        return () => h('div')
      },
    }))
  }

  it('reads every fact of a HEALTHY cluster, each failing on its own', async () => {
    mountPage()
    await flushPromises()
    expect(api.nodes.value).toMatchObject({ state: 'ready', value: { total: 1 } })
    expect(api.kubeSystem.value).toEqual({ state: 'ready', value: { createdAt: '2024-01-02T00:00:00Z', uid: 'u-1' } })
    expect(api.apiGroups.value).toMatchObject({ state: 'ready', value: { addons: ['cert-manager'], metricsServer: true, groupCount: 2 } })
    expect(api.namespaces.value).toEqual({ state: 'ready', value: { limited: false, count: 2, truncated: false } })
    expect(api.access.value).toEqual({ state: 'no-access' })
  })

  it.each([
    ['every verb on everything', undefined, true],
    ['every verb, on objects by one name only', ['x'], false],
  ])('full access: %s', async (_name, resourceNames, full) => {
    getPermissionsSummary.mockResolvedValue({
      clusterScope: { resourceRules: [{ verbs: ['*'], apiGroups: ['*'], resources: ['*'], resourceNames }], incomplete: false },
    })
    mountPage()
    await flushPromises()
    expect(api.access.value).toEqual({ state: 'ready', value: { full } })
  })

  it('reads nothing for a cluster that is not HEALTHY', async () => {
    state.healthy = false
    mountPage()
    await flushPromises()
    expect(listResources).not.toHaveBeenCalled()
    expect(getApiGroups).not.toHaveBeenCalled()
    expect(api.nodes.value).toBeUndefined()
  })

  it('reads once the cluster turns HEALTHY', async () => {
    state.healthy = false
    mountPage()
    await flushPromises()
    state.healthy = true
    await flushPromises()
    expect(listResources).toHaveBeenCalledTimes(1)
  })
})
