/**
 * useSelectedPods.test.ts — the pods a selector selects now, and the
 * namespace's other policies: one call 300 ms after the last change, pages of
 * 50 and at most two ("+" on any further page), each pod reduced to its
 * labels, owner kind and readiness, no call for a selector the server would
 * refuse, a late answer dropped, a namespace or identity change reading
 * again, the call aborted when the form closes, no permission said as
 * nothing; useNamespacePolicies reading names and
 * selectors once per namespace and saying nothing when it cannot.
 */
import { describe, it, expect, afterEach, beforeEach, vi } from 'vitest'
import { effectScope, nextTick, ref, type EffectScope } from 'vue'
import { ConnectError, Code } from '@connectrpc/connect'

let listResources = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ listResources: (...args: unknown[]) => listResources(...args) }),
}))

import { podFacts, selectedPodsText, useSelectedPods } from '../useSelectedPods'
import { NETWORK_POLICIES, useNamespacePolicies } from '../useNamespacePolicies'

const scopes: EffectScope[] = []

function setup(selector: { value: unknown }) {
  const namespace = ref('team-a')
  const scope = effectScope()
  scopes.push(scope)
  const pods = scope.run(() => useSelectedPods('prod', namespace, () => selector.value))!
  return { pods, namespace }
}

const pod = (name: string, extra: Record<string, unknown> = {}) => ({
  metadata: { name, labels: { app: 'web' }, ownerReferences: [{ kind: 'ReplicaSet', name: 'web-1', controller: true }] },
  status: { conditions: [{ type: 'Ready', status: 'True' }] },
  ...extra,
})

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  scopes.splice(0).forEach(scope => scope.stop())
  vi.useRealTimers()
})

describe('podFacts', () => {
  it('keeps the labels, the controller kind and readiness', () => {
    expect(podFacts(pod('a'))).toEqual({ labels: { app: 'web' }, ownerKind: 'ReplicaSet', ready: true })
    expect(podFacts({ metadata: { name: 'b' }, status: {} })).toEqual({ labels: {}, ownerKind: null, ready: false })
    // Being deleted: not counted as ready.
    expect(podFacts({ ...pod('c'), metadata: { ...pod('c').metadata, deletionTimestamp: 'x' } }).ready).toBe(false)
  })

  it('says the count', () => {
    expect(selectedPodsText('ready', 0, false)).toBe('Selects no pods now.')
    expect(selectedPodsText('ready', 1, false)).toBe('Selects 1 pod now.')
    expect(selectedPodsText('ready', 100, true)).toBe('Selects 100+ pods now.')
    expect(selectedPodsText('loading', 0, false)).toBe('Counting the pods…')
    expect(selectedPodsText('denied', 0, false)).toBe('')
  })
})

describe('useSelectedPods', () => {
  it('lists after the delay, by labelSelector, in pages of 50 and at most two', async () => {
    listResources = vi.fn()
      .mockResolvedValueOnce({ items: [pod('a'), pod('b')], continueToken: 'next' })
      .mockResolvedValueOnce({ items: [pod('c')], continueToken: 'more' })
    const selector = ref<unknown>({ matchLabels: { app: 'web' } })
    const { pods } = setup(selector)
    expect(pods.status.value).toBe('loading')
    expect(listResources).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(300)
    expect(listResources).toHaveBeenCalledTimes(2)
    expect(listResources.mock.calls[0][0]).toEqual({
      clusterId: 'prod', namespace: 'team-a', resourceType: 'pods', labelSelector: 'app=web', limit: 50, continueToken: undefined,
    })
    expect(listResources.mock.calls[1][0].continueToken).toBe('next')
    expect(pods.pods.value).toHaveLength(3)
    expect(pods.text.value).toBe('Selects 3+ pods now.')
  })

  it('waits for the last change, and drops a late answer', async () => {
    let release: (value: unknown) => void = () => {}
    listResources = vi.fn()
      .mockImplementationOnce(() => new Promise(resolve => { release = resolve }))
      .mockResolvedValueOnce({ items: [] })
    const selector = ref<unknown>({ matchLabels: { app: 'web' } })
    const { pods } = setup(selector)
    await vi.advanceTimersByTimeAsync(300)
    selector.value = { matchLabels: { app: 'api' } }
    await nextTick()
    await vi.advanceTimersByTimeAsync(100)
    selector.value = { matchLabels: { app: 'db' } }
    await nextTick()
    await vi.advanceTimersByTimeAsync(300)
    release({ items: [pod('late')] })
    await vi.advanceTimersByTimeAsync(0)
    expect(listResources).toHaveBeenCalledTimes(2)
    expect(listResources.mock.calls[1][0].labelSelector).toBe('app=db')
    expect(pods.text.value).toBe('Selects no pods now.')
  })

  it('makes no call for a selector the server would refuse', async () => {
    listResources = vi.fn()
    const { pods } = setup(ref({ matchExpressions: [{ key: 'tier', operator: 'In' }] }))
    await vi.advanceTimersByTimeAsync(1000)
    expect(listResources).not.toHaveBeenCalled()
    expect(pods.status.value).toBe('invalid')
    expect(pods.text.value).toBe('')
  })

  it('reads again in another namespace, and says nothing without permission', async () => {
    listResources = vi.fn()
      .mockResolvedValueOnce({ items: [pod('a')] })
      .mockRejectedValueOnce(new ConnectError('no', Code.PermissionDenied))
    const { pods, namespace } = setup(ref({}))
    await vi.advanceTimersByTimeAsync(300)
    expect(pods.text.value).toBe('Selects 1 pod now.')
    namespace.value = 'team-b'
    await nextTick()
    expect(pods.pods.value).toEqual([])
    await vi.advanceTimersByTimeAsync(300)
    expect(listResources.mock.calls[1][0]).toMatchObject({ namespace: 'team-b', labelSelector: '' })
    expect(pods.status.value).toBe('denied')
    expect(pods.text.value).toBe('')
  })
})

describe('useSelectedPods on an identity change and when the form closes', () => {
  it('reads again with the new identity, dropping what the old one read', async () => {
    listResources = vi.fn()
      .mockResolvedValueOnce({ items: [pod('a'), pod('b')] })
      .mockResolvedValueOnce({ items: [pod('a')] })
    const { pods } = setup(ref({}))
    await vi.advanceTimersByTimeAsync(300)
    expect(pods.text.value).toBe('Selects 2 pods now.')
    window.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'identity' } }))
    expect(pods.pods.value).toEqual([])
    await vi.advanceTimersByTimeAsync(300)
    expect(listResources).toHaveBeenCalledTimes(2)
    expect(pods.text.value).toBe('Selects 1 pod now.')
  })

  it('aborts the call and drops its answer when the form closes', async () => {
    let signal: AbortSignal | undefined
    let release: (value: unknown) => void = () => {}
    listResources = vi.fn((_request: unknown, s: AbortSignal) => {
      signal = s
      return new Promise(resolve => { release = resolve })
    })
    const { pods } = setup(ref({}))
    await vi.advanceTimersByTimeAsync(300)
    scopes.splice(0).forEach(scope => scope.stop())
    expect(signal?.aborted).toBe(true)
    release({ items: [pod('late')] })
    await vi.advanceTimersByTimeAsync(0)
    expect(pods.pods.value).toEqual([])
  })

  it('makes no call when the form closes before the delay', async () => {
    listResources = vi.fn()
    setup(ref({}))
    scopes.splice(0).forEach(scope => scope.stop())
    await vi.advanceTimersByTimeAsync(1000)
    expect(listResources).not.toHaveBeenCalled()
  })
})

describe('useNamespacePolicies', () => {
  it('keeps names and pod selectors, read once per namespace', async () => {
    listResources = vi.fn().mockResolvedValue({
      items: [
        { metadata: { name: 'deny' }, spec: { podSelector: {} } },
        { metadata: { name: 'web' }, spec: { podSelector: { matchLabels: { app: 'web' } } } },
      ],
    })
    const namespace = ref('team-a')
    const scope = effectScope()
    scopes.push(scope)
    const policies = scope.run(() => useNamespacePolicies('prod', namespace, NETWORK_POLICIES))!
    await vi.advanceTimersByTimeAsync(0)
    expect(policies.items.value).toEqual([
      { name: 'deny', selector: {} },
      { name: 'web', selector: { matchLabels: { app: 'web' } } },
    ])
    expect(listResources).toHaveBeenCalledTimes(1)
    expect(listResources.mock.calls[0][0]).toMatchObject({ namespace: 'team-a', resourceType: 'networkpolicies' })
  })

  it('says nothing when the list cannot be read', async () => {
    listResources = vi.fn().mockRejectedValue(new ConnectError('no', Code.PermissionDenied))
    const scope = effectScope()
    scopes.push(scope)
    const policies = scope.run(() => useNamespacePolicies('prod', ref('team-a'), NETWORK_POLICIES))!
    await vi.advanceTimersByTimeAsync(0)
    expect(policies.items.value).toEqual([])
  })
})
