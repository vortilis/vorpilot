/**
 * useObjectKeys.test.ts — the keys of a picked ConfigMap or Secret: read once
 * per name with GetResource, only the key names kept (never a value), a
 * refusal leaving typed input, a namespace change dropping the keys and a late
 * answer.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { effectScope, nextTick, ref, type EffectScope } from 'vue'
import { ConnectError, Code } from '@connectrpc/connect'

// A fresh mock per test (see usePickerList.test.ts on mockClear / mockReset).
let getResource = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ getResource: (...args: unknown[]) => getResource(...args) }),
}))

import { keysOf, keysProblem, useObjectKeys } from '../useObjectKeys'

const scopes: EffectScope[] = []

function setup(ns = 'team-a') {
  const namespace = ref(ns)
  const scope = effectScope()
  scopes.push(scope)
  const keys = scope.run(() => useObjectKeys('prod', namespace))!
  return { keys, namespace }
}

const settle = () => new Promise(resolve => setTimeout(resolve, 20))

describe('keysOf', () => {
  it('takes the key names, binaryData apart, never a value', () => {
    expect(keysOf('configmaps', { data: { b: 'x', a: 'y' }, binaryData: { c: 'z' } })).toEqual({ keys: ['a', 'b'], binaryKeys: ['c'] })
    const keys = keysOf('secrets', { data: { password: 'aHVudGVyMg==' }, binaryData: { ignored: 'x' } })
    expect(keys).toEqual({ keys: ['password'], binaryKeys: [] })
    expect(JSON.stringify(keys)).not.toContain('aHVudGVyMg')
  })

  it('says what went wrong in words that fit a single object', () => {
    expect(keysProblem('secrets', 'denied')).toBe("You don't have permission to read this Secret; type the key.")
    expect(keysProblem('configmaps', 'missing')).toBe('This ConfigMap is not here; it may not exist yet. Type the key.')
    expect(keysProblem('configmaps', 'ready')).toBe('')
  })
})

describe('useObjectKeys', () => {
  beforeEach(() => { getResource = vi.fn() })
  afterEach(() => scopes.splice(0).forEach(scope => scope.stop()))

  it('reads an object once and keeps its keys', async () => {
    getResource.mockResolvedValue({ object: { data: { user: 'u', password: 'p' } } })
    const { keys } = setup()
    await keys.load('secrets', 'db')
    await keys.load('secrets', 'db')
    expect(getResource).toHaveBeenCalledTimes(1)
    expect(getResource.mock.calls[0][0]).toEqual({ clusterId: 'prod', namespace: 'team-a', resourceType: 'secrets', name: 'db' })
    expect(keys.entry('secrets', 'db')).toEqual({ status: 'ready', keys: ['password', 'user'], binaryKeys: [] })
  })

  it('turns a refusal into typed input, a missing object into "not here", and tries again next time', async () => {
    getResource.mockImplementation(async () => { throw new ConnectError('forbidden', Code.PermissionDenied) })
    const { keys } = setup()
    void keys.load('configmaps', 'app')
    await settle()
    expect(keys.entry('configmaps', 'app')?.status).toBe('denied')
    getResource.mockImplementation(async () => { throw new ConnectError('configmaps "app" not found', Code.NotFound) })
    void keys.load('configmaps', 'app')
    await settle()
    expect(keys.entry('configmaps', 'app')?.status).toBe('missing')
    expect(getResource).toHaveBeenCalledTimes(2)
  })

  it('drops the keys and a late answer on a namespace change', async () => {
    let answer: (value: unknown) => void = () => {}
    getResource.mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    const { keys, namespace } = setup()
    const loading = keys.load('configmaps', 'app')
    namespace.value = 'team-b'
    await nextTick()
    answer({ object: { data: { old: 'x' } } })
    await loading
    expect(keys.entry('configmaps', 'app')).toBeUndefined()
    expect((getResource.mock.calls[0][1] as AbortSignal).aborted).toBe(true)
  })
})
