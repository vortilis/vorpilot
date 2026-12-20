/**
 * useOneTimeList.test.ts — the base of the one-time lists (usePickerList's
 * own tests cover the picker contract over it): items reduced as read, an
 * eager list read at once and again after a drop (identity, namespace), a
 * late answer of a dropped read thrown away, the cap marked, the call
 * aborted when the form goes, a cluster-scoped list kept on a namespace
 * change, a lazy list waiting for open(), a refusal's status.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { effectScope, nextTick, ref, type EffectScope } from 'vue'
import { ConnectError, Code } from '@connectrpc/connect'

let listResources = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ listResources: (...args: unknown[]) => listResources(...args) }),
}))

let identityListeners: (() => void)[] = []
vi.mock('@/composables/useIdentityChange', () => ({
  onIdentityChange: (listener: () => void) => { identityListeners.push(listener) },
}))

import { useOneTimeList, type OneTimeListSpec } from '../useOneTimeList'

const scopes: EffectScope[] = []
const SPEC: OneTimeListSpec = { resourceType: 'rbac.authorization.k8s.io.clusterroles', namespaced: false, pageSize: 100, max: 200, eager: true }
const item = (name: string) => ({ metadata: { name } })

function setup(spec: OneTimeListSpec = SPEC, ns = 'team-a') {
  const namespace = ref(ns)
  const scope = effectScope()
  scopes.push(scope)
  const list = scope.run(() => useOneTimeList('prod', namespace, spec, raw => (raw.metadata as { name?: string }).name ?? null))!
  return { list, namespace, scope }
}

function deferred<T>() {
  let resolve: (value: T) => void = () => {}
  const promise = new Promise<T>(res => { resolve = res })
  return { promise, resolve }
}

describe('useOneTimeList', () => {
  beforeEach(() => {
    listResources = vi.fn()
    identityListeners = []
  })
  afterEach(() => scopes.splice(0).forEach(scope => scope.stop()))

  it('reads an eager list at once, cluster-wide, and reduces each item', async () => {
    listResources.mockResolvedValue({ items: [item('a'), { metadata: {} }] })
    const { list } = setup()
    await vi.waitFor(() => expect(list.status.value).toBe('ready'))
    expect(list.items.value).toEqual(['a'])
    expect(listResources.mock.calls[0][0]).toMatchObject({ namespace: '', resourceType: SPEC.resourceType, limit: 100 })
  })

  it('keeps a cluster-scoped list on a namespace change, and reads again after an identity change', async () => {
    listResources.mockResolvedValue({ items: [item('a')] })
    const { list, namespace } = setup()
    await vi.waitFor(() => expect(list.status.value).toBe('ready'))
    namespace.value = 'team-b'
    await nextTick()
    expect(list.status.value).toBe('ready')
    identityListeners.forEach(listener => listener())
    await vi.waitFor(() => expect(listResources).toHaveBeenCalledTimes(2))
  })

  it('throws away a late answer of a read dropped by an identity change', async () => {
    const first = deferred<{ items: unknown[] }>()
    listResources.mockReturnValueOnce(first.promise).mockResolvedValueOnce({ items: [item('new')] })
    const { list } = setup()
    identityListeners.forEach(listener => listener())
    await vi.waitFor(() => expect(list.items.value).toEqual(['new']))
    first.resolve({ items: [item('old')] })
    await new Promise(resolve => setTimeout(resolve, 10))
    expect(list.items.value).toEqual(['new'])
  })

  it('reads an eager namespaced list again in the new namespace', async () => {
    listResources.mockResolvedValue({ items: [] })
    const { namespace } = setup({ ...SPEC, resourceType: 'rbac.authorization.k8s.io.rolebindings', namespaced: true })
    await vi.waitFor(() => expect(listResources).toHaveBeenCalledTimes(1))
    namespace.value = 'team-b'
    await vi.waitFor(() => expect(listResources).toHaveBeenCalledTimes(2))
    expect(listResources.mock.calls[1][0]).toMatchObject({ namespace: 'team-b' })
  })

  it('stops at the cap and says the list is cut', async () => {
    listResources.mockResolvedValue({ items: [item('a'), item('b'), item('c')], continueToken: 'more' })
    const { list } = setup({ ...SPEC, max: 2 })
    await vi.waitFor(() => expect(list.status.value).toBe('ready'))
    expect(list.items.value).toEqual(['a', 'b'])
    expect(list.truncated.value).toBe(true)
  })

  it('aborts the call when the form goes', async () => {
    listResources.mockReturnValue(new Promise(() => {}))
    const { scope } = setup()
    await vi.waitFor(() => expect(listResources).toHaveBeenCalledTimes(1))
    const signal = listResources.mock.calls[0][1] as AbortSignal
    scope.stop()
    expect(signal.aborted).toBe(true)
  })

  it('a lazy list waits for open()', async () => {
    listResources.mockResolvedValue({ items: [] })
    const { list } = setup({ ...SPEC, eager: false })
    await nextTick()
    expect(listResources).not.toHaveBeenCalled()
    list.open()
    await vi.waitFor(() => expect(list.status.value).toBe('ready'))
  })

  it('says a refusal', async () => {
    listResources.mockRejectedValue(new ConnectError('forbidden', Code.PermissionDenied))
    const { list } = setup()
    await vi.waitFor(() => expect(list.status.value).toBe('denied'))
    expect(list.items.value).toEqual([])
  })
})
