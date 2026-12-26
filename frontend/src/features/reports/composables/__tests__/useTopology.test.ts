/**
 * Tests for useTopology: the options stored by older versions, and which of
 * several answers is shown.
 */
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import { effectScope, type EffectScope } from 'vue'
import { flushPromises } from '@vue/test-utils'
import type { GetTopologyRequest, GetTopologyResponse } from '@/services/adapters/types'

const getTopology = vi.fn<(request: GetTopologyRequest, signal: AbortSignal) => Promise<GetTopologyResponse>>()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ getTopology }) }))

const OLD = 'vorp-topology-options'
const web = { resourceType: 'apps.deployments', name: 'web', namespace: 'ns' }
const graphOf = (rootId: string): GetTopologyResponse => ({ graph: { rootId, nodes: [], edges: [] }, errors: [] })

let scope: EffectScope

/** The module as a page that has just been opened has it. */
async function open() {
  vi.resetModules()
  const { useTopology } = await import('../useTopology')
  return scope.run(() => useTopology())!
}

/** An answer that comes when it is told to. */
function later() {
  let answer!: (response: GetTopologyResponse) => void
  getTopology.mockImplementationOnce(() => new Promise((resolve) => { answer = resolve }))
  return (response: GetTopologyResponse) => { answer(response); return flushPromises() }
}

beforeEach(() => {
  vi.useFakeTimers()
  localStorage.clear()
  getTopology.mockReset().mockResolvedValue(graphOf('any'))
  scope = effectScope()
})
afterEach(() => {
  scope.stop()
  vi.useRealTimers()
})

describe('stored options', () => {
  test('the check of the policies is on by default', async () => {
    expect((await open()).options.value).toMatchObject({ checkNetworkPolicies: true, maxDepth: 2, includePods: false })
  })

  test('of an older version: the check is on, the rest is kept', async () => {
    localStorage.setItem(OLD, JSON.stringify({ maxDepth: 4, includeRbac: false, checkNetworkPolicies: false }))
    expect((await open()).options.value).toMatchObject({ checkNetworkPolicies: true, maxDepth: 4, includeRbac: false, includeConfig: true })
    expect(localStorage.getItem(OLD)).toBeNull()
  })

  test('switched off here it stays off', async () => {
    (await open()).updateOptions({ checkNetworkPolicies: false })
    await flushPromises()
    expect((await open()).options.value.checkNetworkPolicies).toBe(false)
  })

  test('nonsense is not kept', async () => {
    localStorage.setItem(OLD, JSON.stringify({ maxDepth: 900 }))
    expect((await open()).options.value.maxDepth).toBe(2)
    localStorage.clear()
    localStorage.setItem(OLD, '{')
    expect((await open()).options.value.maxDepth).toBe(2)
  })
})

describe('changes of the options', () => {
  test('several in a row are one request, and the old graph stays till its answer', async () => {
    const topology = await open()
    await topology.fetchTopology('c', web)
    const old = topology.graph.value
    getTopology.mockClear()
    const answer = later()

    topology.updateOptions({ maxDepth: 3 })
    topology.updateOptions({ includePods: true })
    expect(topology.isLoading.value).toBe(true)
    await vi.advanceTimersByTimeAsync(1000)
    expect(getTopology).toHaveBeenCalledTimes(1)
    expect(getTopology.mock.calls[0][0]).toMatchObject({ resourceType: 'deployments', options: { maxDepth: 3, includePods: true } })
    expect(topology.graph.value).toBe(old)

    await answer(graphOf('new'))
    expect(topology.graph.value?.rootId).toBe('new')
    expect(topology.isLoading.value).toBe(false)
  })

  test('a late answer to the options of before is not shown', async () => {
    const topology = await open()
    const first = later()
    void topology.fetchTopology('c', web)
    topology.updateOptions({ maxDepth: 1 })
    await first(graphOf('late'))
    expect(topology.graph.value).toBeNull()
    expect(topology.isLoading.value).toBe(true)
    await vi.advanceTimersByTimeAsync(1000)
    expect(topology.graph.value?.rootId).toBe('any')
  })

  test('another resource: its graph, not the one asked for before', async () => {
    const topology = await open()
    const first = later()
    void topology.fetchTopology('c', web)
    await topology.fetchTopology('c', { ...web, name: 'other' })
    await first(graphOf('late'))
    expect(topology.graph.value?.rootId).toBe('any')
  })

  test('a request nobody waits for is stopped', async () => {
    const topology = await open()
    const stopped = () => getTopology.mock.calls.map(([, signal]) => signal.aborted)
    later()
    void topology.fetchTopology('c', web)
    later()
    void topology.fetchTopology('c', { ...web, name: 'other' })
    expect(stopped()).toEqual([true, false])
    later()
    topology.updateOptions({ maxDepth: 1 })
    expect(stopped()).toEqual([true, true])
    await vi.advanceTimersByTimeAsync(1000)
    expect(stopped()).toEqual([true, true, false])
    scope.stop()
    expect(stopped()).toEqual([true, true, true])
  })

  test('a page that was left asks for nothing', async () => {
    const topology = await open()
    await topology.fetchTopology('c', web)
    getTopology.mockClear()
    topology.updateOptions({ maxDepth: 5 })
    scope.stop()
    await vi.advanceTimersByTimeAsync(1000)
    expect(getTopology).not.toHaveBeenCalled()
  })

  test('a failure is said, and the options can be changed back', async () => {
    const topology = await open()
    getTopology.mockRejectedValueOnce(new Error('too deep'))
    await topology.fetchTopology('c', web)
    expect(topology.graph.value).toBeNull()
    expect(topology.errors.value[0].message).toBe('too deep')
    topology.updateOptions({ maxDepth: 2 })
    await vi.advanceTimersByTimeAsync(1000)
    expect(topology.graph.value?.rootId).toBe('any')
    expect(topology.errors.value).toEqual([])
  })
})
