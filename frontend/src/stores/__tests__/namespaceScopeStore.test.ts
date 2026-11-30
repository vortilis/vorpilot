/**
 * namespaceScopeStore.test.ts — the namespace hints a Desktop user
 * works in and the scope Scout evaluates (Desktop and Server).
 *
 * Covers: hints on Desktop only while the scope is read everywhere,
 * registration (storage re-read first, no call for a cluster without hints, an
 * emptied set still sent), hint validation and the limit, another window's
 * write (`storage` event), cleanup of a departed cluster, errors kept per
 * cluster, and a cluster without a scope (FAILED_PRECONDITION) remembered until
 * it expires or the identity changes.
 */
import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { Code, ConnectError } from '@connectrpc/connect'
import type { NamespaceScope } from '@/services/adapters/types'

const platform = vi.hoisted(() => ({ desktop: true }))
vi.mock('@/composables/usePlatform', () => ({ isDesktopMode: () => platform.desktop, isMac: () => false }))
vi.mock('@/composables/useUserScopedKey', async () => {
  const { computed } = await import('vue')
  return { useUserScopedKey: (base: string) => computed(() => base) }
})

const client = vi.hoisted(() => ({
  setNamespaceScope: null as unknown as ReturnType<typeof vi.fn>,
  getNamespaceScope: null as unknown as ReturnType<typeof vi.fn>,
}))
vi.mock('@/services/scoutClient', async () => {
  const { vi: v } = await import('vitest')
  client.setNamespaceScope = v.fn()
  client.getNamespaceScope = v.fn()
  return { createScoutClient: () => client }
})

import { useNamespaceScopeStore, isValidNamespaceName, MAX_NAMESPACE_HINTS, UNAVAILABLE_RETRY_MS } from '../namespaceScopeStore'

const KEY = 'vorp:namespace-scope'

function scopeOf(names: string[]): NamespaceScope {
  return {
    limited: true, contextNamespace: 'team-a', truncated: false, unlistedNoAccess: false, problem: '',
    namespaces: names.map(name => ({ name, state: 'ACCESSIBLE', fromContext: name === 'team-a', hinted: name !== 'team-a' })),
  }
}

afterEach(() => {
  vi.useRealTimers()
})

beforeEach(() => {
  localStorage.clear()
  platform.desktop = true
  setActivePinia(createPinia())
  client.setNamespaceScope.mockReset()
  client.getNamespaceScope.mockReset()
  client.setNamespaceScope.mockImplementation((_c: string, names: string[]) => Promise.resolve(scopeOf(['team-a', ...names])))
  client.getNamespaceScope.mockImplementation(() => Promise.resolve(scopeOf(['team-a'])))
})

describe('isValidNamespaceName', () => {
  test.each([
    ['team-a', true], ['a', true], ['a1-b2', true], ['x'.repeat(63), true],
    ['', false], ['Team', false], ['-a', false], ['a-', false], ['a_b', false], ['a.b', false], ['x'.repeat(64), false],
  ])('%s → %s', (name, valid) => {
    expect(isValidNamespaceName(name)).toBe(valid)
  })
})

describe('register', () => {
  test('a cluster without hints is not registered (no evaluation in Scout)', async () => {
    await useNamespaceScopeStore().register('c1')
    expect(client.setNamespaceScope).not.toHaveBeenCalled()
  })

  test('re-reads storage before sending — another window wrote meanwhile (R34)', async () => {
    const store = useNamespaceScopeStore()
    localStorage.setItem(KEY, JSON.stringify({ c1: ['team-c', 'team-b'] }))
    await store.register('c1')
    expect(client.setNamespaceScope).toHaveBeenCalledWith('c1', ['team-b', 'team-c'])
    expect(store.scopes.c1?.namespaces.map(n => n.name)).toEqual(['team-a', 'team-b', 'team-c'])
  })

  test('off Desktop no hints are sent, but the scope is read (Server, stage 2)', async () => {
    platform.desktop = false
    localStorage.setItem(KEY, JSON.stringify({ c1: ['team-b'] }))
    const store = useNamespaceScopeStore()
    await store.register('c1')
    expect(await store.addHint('c1', 'team-c')).toBeNull()
    await store.removeHint('c1', 'team-b')
    expect(client.setNamespaceScope).not.toHaveBeenCalled()
    await store.load('c1')
    expect(client.getNamespaceScope).toHaveBeenCalledWith('c1', false)
    expect(store.hintsEnabled()).toBe(false)
  })

  test('invalid stored entries are dropped', async () => {
    localStorage.setItem(KEY, JSON.stringify({ c1: ['team-b', 'Bad Name', 7], c2: 'nope' }))
    await useNamespaceScopeStore().register('c1')
    expect(client.setNamespaceScope).toHaveBeenCalledWith('c1', ['team-b'])
  })
})

describe('hints', () => {
  test('addHint validates, stores sorted and registers', async () => {
    const store = useNamespaceScopeStore()
    expect(await store.addHint('c1', 'Not Valid')).toMatch(/lowercase/)
    expect(client.setNamespaceScope).not.toHaveBeenCalled()

    expect(await store.addHint('c1', ' team-c ')).toBeNull()
    expect(await store.addHint('c1', 'team-b')).toBeNull()
    expect(JSON.parse(localStorage.getItem(KEY)!)).toEqual({ c1: ['team-b', 'team-c'] })
    expect(client.setNamespaceScope).toHaveBeenLastCalledWith('c1', ['team-b', 'team-c'])
    expect(store.hintsFor('c1')).toEqual(['team-b', 'team-c'])
  })

  test('the limit is enforced before Scout is asked', async () => {
    localStorage.setItem(KEY, JSON.stringify({ c1: Array.from({ length: MAX_NAMESPACE_HINTS }, (_, i) => `ns-${i}`) }))
    const store = useNamespaceScopeStore()
    expect(await store.addHint('c1', 'one-more')).toMatch(/At most/)
    expect(client.setNamespaceScope).not.toHaveBeenCalled()
  })

  test('removing the last hint still reaches Scout (an emptied set)', async () => {
    const store = useNamespaceScopeStore()
    await store.addHint('c1', 'team-b')
    await store.removeHint('c1', 'team-b')
    expect(client.setNamespaceScope).toHaveBeenLastCalledWith('c1', [])
    expect(localStorage.getItem(KEY)).toBe('{}')

    client.setNamespaceScope.mockClear()
    await store.register('c1') // nothing sent since: no call
    expect(client.setNamespaceScope).not.toHaveBeenCalled()
  })

  test('another window\'s write re-registers the clusters this page works with', async () => {
    const store = useNamespaceScopeStore()
    await store.addHint('c1', 'team-b')
    client.setNamespaceScope.mockClear()

    // The other window wrote storage, then the event arrives here. (Stores of
    // earlier tests still listen on window — the app has one — so calls are
    // checked by arguments, not counted.)
    const newValue = JSON.stringify({ c1: ['team-b', 'team-d'], c9: ['x'] })
    localStorage.setItem(KEY, newValue)
    window.dispatchEvent(new StorageEvent('storage', { key: KEY, newValue }))
    await vi.waitFor(() => expect(client.setNamespaceScope).toHaveBeenCalledWith('c1', ['team-b', 'team-d']))
    expect(client.setNamespaceScope).not.toHaveBeenCalledWith('c9', expect.anything())
    expect(store.hintsFor('c9')).toEqual(['x']) // known, but not this page's cluster: not pushed
  })
})

describe('load / errors / forget', () => {
  test('load reads the scope, refresh is passed through', async () => {
    const store = useNamespaceScopeStore()
    await store.load('c1', true)
    expect(client.getNamespaceScope).toHaveBeenCalledWith('c1', true)
    expect(store.scopes.c1?.limited).toBe(true)
    expect(store.loading.c1).toBe(false)
  })

  test('an error is kept per cluster and cleared by the next success', async () => {
    const store = useNamespaceScopeStore()
    client.getNamespaceScope.mockRejectedValueOnce(new Error('evaluate namespace scope: timeout'))
    await store.load('c1')
    expect(store.errors.c1).toMatch(/timeout/)
    await store.load('c1')
    expect(store.errors.c1).toBeNull()
  })

  test('a cluster without a scope (FAILED_PRECONDITION) is not an error and is not asked again for a while', async () => {
    vi.useFakeTimers()
    const store = useNamespaceScopeStore()
    client.getNamespaceScope.mockRejectedValueOnce(new ConnectError('namespace scope is not available for this cluster', Code.FailedPrecondition))
    await store.load('remote-1')
    expect(store.errors['remote-1']).toBeNull()
    expect(store.isUnavailable('remote-1')).toBe(true)

    client.getNamespaceScope.mockClear()
    await store.load('remote-1')
    expect(client.getNamespaceScope).not.toHaveBeenCalled()

    vi.advanceTimersByTime(UNAVAILABLE_RETRY_MS)
    await store.load('remote-1')
    expect(client.getNamespaceScope).toHaveBeenCalledTimes(1)
  })

  test('a FAILED_PRECONDITION drops the scope an earlier answer left', async () => {
    const store = useNamespaceScopeStore()
    await store.load('c1')
    expect(store.scopes.c1).toBeDefined()
    client.getNamespaceScope.mockRejectedValueOnce(new ConnectError('no scope', Code.FailedPrecondition))
    await store.load('c1', true)
    expect(store.scopes.c1).toBeUndefined()
  })

  test('an identity change forgets what was answered for the old groups (N14)', async () => {
    const store = useNamespaceScopeStore()
    await store.load('c1')
    client.getNamespaceScope.mockRejectedValueOnce(new ConnectError('no scope', Code.FailedPrecondition))
    await store.load('c2')
    expect(store.scopes.c1).toBeDefined()
    expect(store.isUnavailable('c2')).toBe(true)

    window.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'identity' } }))
    expect(store.scopes.c1).toBeUndefined()
    expect(store.isUnavailable('c2')).toBe(false)
  })

  test('forgetCluster drops its hints and scope only', async () => {
    const store = useNamespaceScopeStore()
    await store.addHint('c1', 'team-b')
    await store.addHint('c2', 'team-x')
    store.forgetCluster('c1')
    expect(JSON.parse(localStorage.getItem(KEY)!)).toEqual({ c2: ['team-x'] })
    expect(store.scopes.c1).toBeUndefined()
    expect(store.scopes.c2).toBeDefined()
  })
})
