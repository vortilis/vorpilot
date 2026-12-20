/**
 * useObjectRead.test.ts — one object read and reduced at once: an entry per
 * kind and name (deployments/web and statefulsets/web are two), a read entry
 * kept, `fresh` reads again, a failure says why (denied, missing) and is read
 * again on the next load, a namespace change drops the entries and a late
 * answer; a cluster-scoped kind is read without a namespace and outlives a
 * namespace change; follow() reads what is named, again after a reset.
 */
import { describe, it, expect, afterEach, vi } from 'vitest'
import { effectScope, nextTick, ref, type EffectScope } from 'vue'
import { ConnectError, Code } from '@connectrpc/connect'

// A fresh mock per test (see usePickerList.test.ts on mockClear / mockReset).
let getResource = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ getResource: (...args: unknown[]) => getResource(...args) }),
}))

import { useObjectRead } from '../useObjectRead'

const scopes: EffectScope[] = []

function setup() {
  const namespace = ref('team-a')
  const scope = effectScope()
  scopes.push(scope)
  const read = scope.run(() => useObjectRead<string>('prod', namespace, (type, object) => `${type}:${(object.metadata as { uid: string }).uid}`, () => ''))!
  return { read, namespace }
}

const answer = (uid: string) => ({ object: { metadata: { uid } } })

afterEach(() => {
  scopes.splice(0).forEach(scope => scope.stop())
})

describe('useObjectRead', () => {
  it('keeps one reduced entry per kind and name, and reads again only when fresh', async () => {
    getResource = vi.fn()
      .mockResolvedValueOnce(answer('d1'))
      .mockResolvedValueOnce(answer('s1'))
      .mockResolvedValueOnce(answer('d2'))
    const { read } = setup()
    expect(await read.load('deployments', 'web')).toEqual({ status: 'ready', value: 'deployments:d1' })
    expect(await read.load('statefulsets', 'web')).toEqual({ status: 'ready', value: 'statefulsets:s1' })
    expect(await read.load('deployments', 'web')).toEqual({ status: 'ready', value: 'deployments:d1' })
    expect(getResource).toHaveBeenCalledTimes(2)
    expect(await read.load('deployments', 'web', { fresh: true })).toEqual({ status: 'ready', value: 'deployments:d2' })
    expect(getResource.mock.calls[0][0]).toEqual({ clusterId: 'prod', namespace: 'team-a', resourceType: 'deployments', name: 'web' })
  })

  it('says why a read failed, and reads again on the next load', async () => {
    getResource = vi.fn()
      .mockRejectedValueOnce(new ConnectError('nope', Code.PermissionDenied))
      .mockRejectedValueOnce(new ConnectError('gone', Code.NotFound))
      .mockResolvedValueOnce(answer('x'))
    const { read } = setup()
    expect((await read.load('services', 'web'))?.status).toBe('denied')
    expect((await read.load('services', 'web'))?.status).toBe('missing')
    expect((await read.load('services', 'web'))?.status).toBe('ready')
  })

  it('reads a cluster-scoped kind without a namespace and keeps it across a namespace change', async () => {
    getResource = vi.fn().mockResolvedValue(answer('sc'))
    const namespace = ref('')
    const scope = effectScope()
    scopes.push(scope)
    const read = scope.run(() => useObjectRead<string>('prod', namespace, (_, o) => (o.metadata as { uid: string }).uid, () => '', { namespaced: false }))!
    expect(await read.load('storageclasses', 'fast')).toEqual({ status: 'ready', value: 'sc' })
    expect(getResource.mock.calls[0][0]).toMatchObject({ namespace: '', resourceType: 'storageclasses' })
    namespace.value = 'team-b'
    await nextTick()
    expect(read.entry('storageclasses', 'fast')?.status).toBe('ready')
  })

  it('follows the objects named: reads them, reads a new one, and reads them again after a reset', async () => {
    getResource = vi.fn(async (request: { namespace: string; name: string }) => answer(`${request.namespace}/${request.name}`))
    const namespace = ref('team-a')
    const named = ref('web')
    const scope = effectScope()
    scopes.push(scope)
    const read = scope.run(() => {
      const r = useObjectRead<string>('prod', namespace, (_, o) => (o.metadata as { uid: string }).uid, () => '')
      r.follow(() => (named.value ? [{ resourceType: 'deployments', name: named.value }] : []))
      return r
    })!
    await vi.waitFor(() => expect(read.entry('deployments', 'web')?.value).toBe('team-a/web'))
    named.value = 'api'
    await vi.waitFor(() => expect(read.entry('deployments', 'api')?.value).toBe('team-a/api'))
    namespace.value = 'team-b'
    await vi.waitFor(() => expect(read.entry('deployments', 'api')?.value).toBe('team-b/api'))
    expect(read.entry('deployments', 'web')).toBeUndefined()
    // Another user: dropped, and read again as them.
    const calls = getResource.mock.calls.length
    window.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'identity' } }))
    await vi.waitFor(() => expect(getResource.mock.calls.length).toBe(calls + 1))
    await vi.waitFor(() => expect(read.entry('deployments', 'api')?.status).toBe('ready'))
  })

  it('drops its entries and a late answer when the namespace changes', async () => {
    let resolve: (value: unknown) => void = () => {}
    getResource = vi.fn().mockReturnValueOnce(new Promise(r => { resolve = r }))
    const { read, namespace } = setup()
    const pending = read.load('services', 'web')
    namespace.value = 'team-b'
    await nextTick()
    resolve(answer('late'))
    expect(await pending).toBeUndefined()
    expect(read.entry('services', 'web')).toBeUndefined()
  })
})
