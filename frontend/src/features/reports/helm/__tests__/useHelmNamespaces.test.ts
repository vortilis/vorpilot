/**
 * useHelmNamespaces.test.ts — the report's namespace picker: "All namespaces",
 * the namespaces holding releases with their counts, and the chosen one;
 * counts from the table of every namespace, else from one labels-only list of
 * the cluster asked after the namespace's own list (once per cluster, never
 * of a Scout that answers full lists), its answer dropped for a cluster left
 * or under the fresher counts of a table of every namespace.
 */
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { effectScope, nextTick, ref, shallowRef } from 'vue'
import { flushPromises } from '@vue/test-utils'
import type { HelmReleaseList, HelmReleaseSummary } from '@/services/adapters/types-helm'

const listHelmReleases = vi.fn()

vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ listHelmReleases }) }))

import { useHelmNamespaces } from '../useHelmNamespaces'

function row(name: string, namespace: string): HelmReleaseSummary {
  return { name, namespace, revision: 1, status: 'deployed', chart: '', chartVersion: '', appVersion: '', updated: '', description: '' }
}

function list(rows: HelmReleaseSummary[], labelsOnly = true): HelmReleaseList {
  return { releases: rows, partial: false, unreadable: 0, labelsOnly }
}

function deferred<T>() {
  let resolve: (v: T) => void = () => {}
  const promise = new Promise<T>(r => { resolve = r })
  return { promise, resolve }
}

const scopes: Array<{ stop: () => void }> = []

/** The picker over a table as useHelmReleases drives it: data, then listedAt. */
function mount(cluster: string, namespace: string) {
  const scope = effectScope()
  scopes.push(scope)
  const clusterId = ref(cluster)
  const ns = ref(namespace)
  const data = shallowRef<HelmReleaseList | null>(null)
  const listedAt = ref(0)
  const picker = scope.run(() => useHelmNamespaces(clusterId, ns, data, listedAt))!
  async function lands(table: HelmReleaseList) {
    data.value = table
    listedAt.value++
    await nextTick()
  }
  return { ...picker, clusterId, ns, data, lands }
}

const names = (options: Array<{ value: string; hint?: string }>) => options.map(o => `${o.value}:${o.hint ?? ''}`)

describe('useHelmNamespaces', () => {
  beforeEach(() => {
    listHelmReleases.mockClear()
    listHelmReleases.mockImplementation(async () => list([]))
  })
  afterEach(() => scopes.splice(0).forEach(scope => scope.stop()))

  it('counts the table of every namespace, listing only the namespaces that hold releases', async () => {
    const { options, lands } = mount('c1', '')
    await lands(list([row('web', 'apps'), row('api', 'apps'), row('db', 'data')]))
    expect(listHelmReleases).not.toHaveBeenCalled()
    expect(names(options.value)).toEqual([':', 'apps:2', 'data:1'])
  })

  it('with one namespace chosen, counts the cluster once, after the namespace\'s own list', async () => {
    listHelmReleases.mockResolvedValue(list([row('web', 'apps'), row('db', 'data'), row('x', 'other')]))
    const { options, ns, data, lands } = mount('c1', 'apps')
    await flushPromises()
    expect(listHelmReleases).not.toHaveBeenCalled() // not alongside the table's own list
    expect(names(options.value)).toEqual([':', 'apps:'])
    await lands(list([row('web', 'apps'), row('new', 'apps')]))
    await flushPromises()
    expect(listHelmReleases).toHaveBeenCalledWith('c1', '', true)
    // The chosen namespace's own table counts it afresh.
    expect(names(options.value)).toEqual([':', 'apps:2', 'data:1', 'other:1'])
    data.value = null
    ns.value = 'data'
    await lands(list([row('db', 'data')]))
    await flushPromises()
    expect(listHelmReleases).toHaveBeenCalledTimes(1)
  })

  it('asks no count of a Scout that answers full lists, and asks once even after a failure', async () => {
    const { lands, ns } = mount('c1', 'apps')
    await lands(list([row('web', 'apps')], false))
    await flushPromises()
    expect(listHelmReleases).not.toHaveBeenCalled()

    listHelmReleases.mockImplementation(async () => { throw new Error('rpc error: code = Unavailable desc = gone') })
    const second = mount('c2', 'apps')
    await second.lands(list([row('web', 'apps')]))
    await flushPromises()
    second.ns.value = 'data'
    await second.lands(list([row('db', 'data')]))
    await flushPromises()
    expect(listHelmReleases).toHaveBeenCalledTimes(1)
    expect(ns.value).toBe('apps')
  })

  it('drops a count that lands for a cluster the view has left', async () => {
    const count = deferred<HelmReleaseList>()
    listHelmReleases.mockImplementationOnce(() => count.promise)
    const { options, clusterId, ns, data, lands } = mount('a', 'x')
    await lands(list([row('r', 'x')]))
    data.value = null
    clusterId.value = 'b'
    ns.value = ''
    await lands(list([row('b1', 'b1')]))
    count.resolve(list([row('a1', 'a1'), row('a2', 'a2')]))
    await flushPromises()
    expect(names(options.value)).toEqual([':', 'b1:1'])
  })

  it('keeps the fresher counts of a table of every namespace over a count landing later', async () => {
    const count = deferred<HelmReleaseList>()
    listHelmReleases.mockImplementationOnce(() => count.promise)
    const { options, ns, data, lands } = mount('c1', 'apps')
    await lands(list([row('web', 'apps')]))
    data.value = null
    ns.value = ''
    await lands(list([row('web', 'apps'), row('db', 'data'), row('new', 'data')]))
    count.resolve(list([row('web', 'apps')])) // older: before "data" got its releases
    await flushPromises()
    expect(names(options.value)).toEqual([':', 'apps:1', 'data:2'])
  })
})
