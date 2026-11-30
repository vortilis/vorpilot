/**
 * useHelmReleases.test.ts — the table composable: loads for the cluster,
 * filters, turns a refusal into the "denied" state, and drops the answer of a
 * cluster the view has already left. Two steps: the labels-only list first,
 * then the records in chunks (the filtered rows first, two calls at a time),
 * merged into their rows; a chunk that fails leaves its rows on labels, Scout
 * without the second call gets one full list, and Scout that answered in full
 * is not asked again. Refresh, a cluster change or the view going away stop a
 * fill, and the chart update check is asked once, after it.
 */
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { effectScope, nextTick, ref, type Ref } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { ConnectError, Code } from '@connectrpc/connect'
import type { HelmReleaseList, HelmRevisionRef, HelmReleaseSummaries, HelmReleaseSummary } from '@/services/adapters/types-helm'

const listHelmReleases = vi.fn()
const getHelmReleaseSummaries = vi.fn()
const listHelmSources = vi.fn()
const getHelmChartUpdates = vi.fn()
const client: Record<string, unknown> = {}

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => client,
}))

import { SUMMARY_CHUNK, SUMMARY_CONCURRENCY, useHelmReleases } from '../useHelmReleases'
import { useHelmUpdates } from '../useHelmUpdates'

function row(name: string, full = false, namespace = 'apps'): HelmReleaseSummary {
  return {
    name, namespace, status: 'deployed', revision: 1, updated: '2026-11-25T10:00:00.000Z',
    chart: full ? name : '', chartVersion: full ? '1' : '', appVersion: full ? '1' : '', description: full ? 'Install complete' : '',
  }
}

function list(rows: HelmReleaseSummary[], labelsOnly = false): HelmReleaseList {
  return { releases: rows, partial: false, unreadable: 0, labelsOnly }
}

/** A labels-only list, as a Scout that knows the two steps answers. */
function labels(...names: string[]): HelmReleaseList {
  return list(names.map(name => row(name)), true)
}

/** The records Scout reads for refs: the chart named after the release. */
function read(refs: HelmRevisionRef[]): HelmReleaseSummaries {
  return {
    releases: refs.map(ref => ({ ...row(ref.name, true, ref.namespace), status: '', updated: '' })),
    unreadable: 0,
  }
}

function deferred<T>() {
  let resolve: (v: T) => void = () => {}
  const promise = new Promise<T>(r => { resolve = r })
  return { promise, resolve }
}

async function settle() {
  await Promise.resolve()
  await nextTick()
  await Promise.resolve()
}

const scopes: Array<{ stop: () => void }> = []

function mount(cluster: Ref<string>) {
  const scope = effectScope()
  scopes.push(scope)
  const h = scope.run(() => useHelmReleases(cluster))!
  return Object.assign(h, { stop: () => scope.stop() })
}

describe('useHelmReleases', () => {
  beforeEach(() => {
    for (const fn of [listHelmReleases, getHelmReleaseSummaries, listHelmSources, getHelmChartUpdates]) fn.mockReset()
    for (const key of Object.keys(client)) delete client[key]
    client.listHelmReleases = listHelmReleases
  })
  afterEach(() => scopes.splice(0).forEach(scope => scope.stop()))

  it('loads the cluster and filters', async () => {
    listHelmReleases.mockResolvedValue(list([row('web', true), row('db', true)]))
    const h = mount(ref('c1'))
    await settle()
    expect(listHelmReleases).toHaveBeenCalledWith('c1', '', false)
    expect(h.rows.value.map(r => r.name)).toEqual(['web', 'db'])
    h.filter.value.search = 'db'
    expect(h.rows.value.map(r => r.name)).toEqual(['db'])
  })

  it('lists only the chosen namespace, and lists again for another, keeping the search and status', async () => {
    listHelmReleases.mockResolvedValueOnce(list([row('web', true)])).mockResolvedValueOnce(list([row('db', true, 'data')]))
    const namespace = ref('apps')
    const cluster = ref('c1')
    const scope = effectScope()
    scopes.push(scope)
    const h = scope.run(() => useHelmReleases(cluster, namespace))!
    await flushPromises()
    expect(listHelmReleases).toHaveBeenCalledWith('c1', 'apps', false)
    h.filter.value = { search: 'd', status: 'deployed' }
    namespace.value = 'data'
    await flushPromises()
    expect(listHelmReleases).toHaveBeenLastCalledWith('c1', 'data', false)
    expect(h.releases.value.map(r => r.name)).toEqual(['db'])
    expect(h.filter.value).toEqual({ search: 'd', status: 'deployed' })
    listHelmReleases.mockResolvedValueOnce(list([]))
    cluster.value = 'c2' // another cluster starts clean
    await flushPromises()
    expect(h.filter.value).toEqual({ search: '', status: '' })
  })

  it('drops the answer for a namespace it has left', async () => {
    const first = deferred<HelmReleaseList>()
    listHelmReleases.mockImplementationOnce(() => first.promise).mockResolvedValueOnce(list([row('db', true, 'data')]))
    const namespace = ref('apps')
    const scope = effectScope()
    scopes.push(scope)
    const h = scope.run(() => useHelmReleases(ref('c1'), namespace))!
    namespace.value = 'data'
    await flushPromises()
    first.resolve(list([row('web', true)]))
    await flushPromises()
    expect(h.releases.value.map(r => r.name)).toEqual(['db'])
  })

  it('turns a refusal into denied', async () => {
    listHelmReleases.mockRejectedValueOnce(new Error('rpc error: code = PermissionDenied desc = secrets is forbidden'))
    const h = mount(ref('c1'))
    await flushPromises()
    expect(h.error.value).toEqual({ kind: 'denied', message: 'secrets is forbidden' })
    expect(h.data.value).toBeNull()
  })

  it('drops the answer of a cluster it has left', async () => {
    const first = deferred<HelmReleaseList>()
    listHelmReleases.mockImplementationOnce(() => first.promise).mockResolvedValueOnce(list([row('second', true)]))
    const cluster = ref('c1')
    const h = mount(cluster)
    cluster.value = 'c2'
    await settle()
    first.resolve(list([row('first', true)]))
    await settle()
    expect(h.releases.value.map(r => r.name)).toEqual(['second'])
  })

  describe('in two steps', () => {
    beforeEach(() => { client.getHelmReleaseSummaries = getHelmReleaseSummaries })

    it('shows the labels at once, then fills the rows in', async () => {
      const answer = deferred<HelmReleaseSummaries>()
      listHelmReleases.mockResolvedValue(labels('web', 'db'))
      getHelmReleaseSummaries.mockImplementation(() => answer.promise)
      const h = mount(ref('c1'))
      await settle()
      expect(listHelmReleases).toHaveBeenCalledWith('c1', '', true)
      expect(h.rows.value.map(r => r.name)).toEqual(['web', 'db'])
      expect(h.filling.value).toBe(true)
      expect(h.isPending(h.rows.value[0])).toBe(true)

      answer.resolve(read([{ namespace: 'apps', name: 'web', revision: 1 }, { namespace: 'apps', name: 'db', revision: 1 }]))
      await flushPromises()
      expect(h.filling.value).toBe(false)
      expect(h.isPending(h.rows.value[0])).toBe(false)
      // The record's fields, the labels' status and time where the record has none.
      expect(h.rows.value[0]).toMatchObject({ chart: 'web', chartVersion: '1', status: 'deployed', updated: '2026-11-25T10:00:00.000Z' })
    })

    it('reads in chunks, two at a time, the filtered rows first', async () => {
      const names = Array.from({ length: 2 * SUMMARY_CHUNK + 5 }, (_, i) => `r${String(i).padStart(2, '0')}`)
      const pendingList = deferred<HelmReleaseList>()
      listHelmReleases.mockImplementation(() => pendingList.promise)
      let inFlight = 0
      let most = 0
      getHelmReleaseSummaries.mockImplementation(async (_cluster: string, refs: HelmRevisionRef[]) => {
        most = Math.max(most, ++inFlight)
        await Promise.resolve()
        inFlight--
        return read(refs)
      })
      const h = mount(ref('c1'))
      h.filter.value.search = 'r44'
      pendingList.resolve(labels(...names))
      await flushPromises()

      const calls = getHelmReleaseSummaries.mock.calls.map(([, refs]) => (refs as HelmRevisionRef[]).map(r => r.name))
      expect(calls.map(c => c.length)).toEqual([SUMMARY_CHUNK, SUMMARY_CHUNK, 5])
      expect(calls[0][0]).toBe('r44')
      expect(most).toBeLessThanOrEqual(SUMMARY_CONCURRENCY)
      expect(h.releases.value.every(r => r.chart === r.name)).toBe(true)
      expect(h.filling.value).toBe(false)
    })

    it('leaves the rows of a failed chunk on their labels', async () => {
      listHelmReleases.mockResolvedValue(labels('web', 'db'))
      getHelmReleaseSummaries.mockRejectedValue(new Error('rpc error: code = Unavailable desc = timeout'))
      const h = mount(ref('c1'))
      await flushPromises()
      expect(h.data.value?.unreadable).toBe(2)
      expect(h.rows.value.map(r => r.chart)).toEqual(['', ''])
      expect(h.filling.value).toBe(false)
      expect(h.isPending(h.rows.value[0])).toBe(false)
    })

    it('counts a row the answer left out as unreadable', async () => {
      listHelmReleases.mockResolvedValue(labels('web', 'db'))
      getHelmReleaseSummaries.mockResolvedValue(read([{ namespace: 'apps', name: 'web', revision: 1 }]))
      const h = mount(ref('c1'))
      await flushPromises()
      expect(h.data.value?.unreadable).toBe(1)
      expect(h.rows.value.map(r => r.chart)).toEqual(['web', ''])
    })

    it('takes one full list from Scout without the second call', async () => {
      listHelmReleases.mockResolvedValueOnce(labels('web')).mockResolvedValueOnce(list([row('web', true)]))
      getHelmReleaseSummaries.mockRejectedValue(new ConnectError('unknown method', Code.Unimplemented))
      const h = mount(ref('c1'))
      await flushPromises()
      expect(listHelmReleases).toHaveBeenLastCalledWith('c1', '', false)
      expect(h.rows.value[0].chart).toBe('web')
      expect(h.filling.value).toBe(false)
    })

    it('keeps the labels when that full list fails too', async () => {
      listHelmReleases.mockResolvedValueOnce(labels('web', 'db')).mockRejectedValueOnce(new Error('rpc error: code = Unavailable desc = gone'))
      getHelmReleaseSummaries.mockRejectedValue(new Error('rpc error: code = Unimplemented desc = unknown method'))
      const h = mount(ref('c1'))
      await flushPromises()
      expect(h.rows.value.map(r => r.name)).toEqual(['web', 'db'])
      expect(h.data.value?.unreadable).toBe(2)
      expect(h.filling.value).toBe(false)
    })

    it('asks nothing more of Scout that answered in full, an unreadable row included', async () => {
      listHelmReleases.mockResolvedValue({ ...list([row('web', true), row('damaged')]), unreadable: 1 })
      const h = mount(ref('c1'))
      await flushPromises()
      expect(getHelmReleaseSummaries).not.toHaveBeenCalled()
      expect(listHelmReleases).toHaveBeenCalledTimes(1)
      expect(h.isPending(h.rows.value[1])).toBe(false)
      expect(h.filling.value).toBe(false)
    })

    it('drops the chunks of a load Refresh replaced', async () => {
      const answer = deferred<HelmReleaseSummaries>()
      listHelmReleases.mockResolvedValue(labels('web'))
      getHelmReleaseSummaries
        .mockImplementationOnce(() => answer.promise)
        .mockResolvedValueOnce({ releases: [{ ...row('web', true), chart: 'fresh' }], unreadable: 0 })
      const h = mount(ref('c1'))
      await flushPromises()
      void h.load()
      await flushPromises()
      answer.resolve({ releases: [{ ...row('web', true), chart: 'stale' }], unreadable: 0 })
      await flushPromises()
      expect(h.rows.value[0].chart).toBe('fresh')
    })

    it('stops filling a cluster it has left', async () => {
      const answer = deferred<HelmReleaseSummaries>()
      listHelmReleases.mockResolvedValueOnce(labels('old')).mockResolvedValueOnce(list([row('new', true)]))
      getHelmReleaseSummaries.mockImplementationOnce(() => answer.promise)
      const cluster = ref('c1')
      const h = mount(cluster)
      await flushPromises()
      cluster.value = 'c2'
      await flushPromises()
      answer.resolve(read([{ namespace: 'apps', name: 'old', revision: 1 }]))
      await flushPromises()
      expect(h.releases.value.map(r => r.name)).toEqual(['new'])
      expect(h.filling.value).toBe(false)
    })

    it('asks no more chunks once the view is gone, even over a transport that ignores the signal', async () => {
      const names = Array.from({ length: 5 * SUMMARY_CHUNK }, (_, i) => `r${i}`)
      listHelmReleases.mockResolvedValue(labels(...names))
      const answers: Array<() => void> = []
      // As the Wails adapter: the signal is not looked at.
      getHelmReleaseSummaries.mockImplementation((_cluster: string, refs: HelmRevisionRef[]) =>
        new Promise<HelmReleaseSummaries>(resolve => answers.push(() => resolve(read(refs)))))
      const h = mount(ref('c1'))
      await flushPromises()
      expect(getHelmReleaseSummaries).toHaveBeenCalledTimes(SUMMARY_CONCURRENCY)
      h.stop()
      answers.splice(0).forEach(answer => answer())
      await flushPromises()
      expect(getHelmReleaseSummaries).toHaveBeenCalledTimes(SUMMARY_CONCURRENCY)
    })

    it('asks the chart update check once, after the fill, even when Refresh comes mid-fill', async () => {
      client.listHelmSources = listHelmSources
      client.getHelmChartUpdates = getHelmChartUpdates
      listHelmSources.mockResolvedValue({ sources: [{ name: 's', kind: 'http', url: 'https://x', origin: 'server' }], outboundEnabled: true })
      getHelmChartUpdates.mockResolvedValue({ updates: [], errors: [] })
      const names = Array.from({ length: SUMMARY_CHUNK + 1 }, (_, i) => `r${i}`)
      const lastChunk = deferred<HelmReleaseSummaries>()
      const refreshedList = deferred<HelmReleaseList>()
      listHelmReleases.mockResolvedValueOnce(labels(...names)).mockImplementationOnce(() => refreshedList.promise)
      getHelmReleaseSummaries
        .mockImplementationOnce(async (_cluster: string, refs: HelmRevisionRef[]) => read(refs)) // the first chunk is in
        .mockImplementationOnce(() => lastChunk.promise) // the last one waits
        .mockImplementation(async (_cluster: string, refs: HelmRevisionRef[]) => read(refs))
      const scope = effectScope()
      scopes.push(scope)
      const h = scope.run(() => {
        const releases = useHelmReleases(ref('c1'))
        useHelmUpdates(releases.releases, releases.filling)
        return releases
      })!
      await flushPromises()
      expect(h.releases.value.filter(r => r.chart).length).toBe(SUMMARY_CHUNK)
      void h.load() // Refresh while the fill waits for its last chunk
      await flushPromises()
      expect(getHelmChartUpdates).not.toHaveBeenCalled() // not for the half-filled rows
      refreshedList.resolve(labels(...names))
      await flushPromises()
      lastChunk.resolve(read([{ namespace: 'apps', name: names[SUMMARY_CHUNK], revision: 1 }]))
      await flushPromises()
      expect(h.filling.value).toBe(false)
      expect(getHelmChartUpdates).toHaveBeenCalledTimes(1)
      expect(getHelmChartUpdates.mock.calls[0][0]).toHaveLength(names.length)
    })
  })
})
