/**
 * usePickerList.test.ts — picker names read on first opening: pages reduced to
 * names (with a mark: the default IngressClass or StorageClass, a volume's
 * claim, a claim or snapshot not ready, a ReplicaSet's owner — those last —,
 * an autoscaler's target), the field selector sent, a long list cut and marked, a refusal or
 * failure leaving typed input, a namespace change or closing dropping a late
 * answer.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { effectScope, nextTick, ref, type EffectScope } from 'vue'
import { ConnectError, Code } from '@connectrpc/connect'

// A fresh mock per test instead of mockClear/mockReset: after either, vitest
// reports a later rejecting mock as the test's failure even when the code
// under test catches it.
let listResources = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ listResources: (...args: unknown[]) => listResources(...args) }),
}))

import { MAX_NAMES, PICKERS, pickerProblem, usePickerList, type PickerSpec } from '../usePickerList'

const item = (name: string, extra: Record<string, unknown> = {}) => ({ metadata: { name }, ...extra })
const scopes: EffectScope[] = []

function setup(spec: PickerSpec = PICKERS.secrets, ns = 'team-a') {
  const namespace = ref(ns)
  const scope = effectScope()
  scopes.push(scope)
  const picker = scope.run(() => usePickerList('prod', namespace, spec))!
  return { picker, namespace, scope }
}

const settle = () => new Promise(resolve => setTimeout(resolve, 20))

function deferred<T>() {
  let resolve: (value: T) => void = () => {}
  const promise = new Promise<T>(res => { resolve = res })
  return { promise, resolve }
}

describe('usePickerList', () => {
  beforeEach(() => { listResources = vi.fn() })
  afterEach(() => scopes.splice(0).forEach(scope => scope.stop()))

  it('reads nothing until opened, then keeps only sorted names', async () => {
    listResources.mockResolvedValue({ items: [item('b', { data: { password: 'x' } }), item('a')] })
    const { picker } = setup()
    expect(listResources).not.toHaveBeenCalled()
    picker.open()
    await vi.waitFor(() => expect(picker.status.value).toBe('ready'))
    expect(picker.names.value).toEqual(['a', 'b'])
    expect(listResources.mock.calls[0][0]).toMatchObject({
      clusterId: 'prod', namespace: 'team-a', resourceType: 'secrets', fieldSelector: 'type!=helm.sh/release.v1', limit: 25,
    })
    picker.open()
    expect(listResources).toHaveBeenCalledTimes(1)
  })

  it('marks the default IngressClass, read cluster-wide', async () => {
    const isDefault = { annotations: { 'ingressclass.kubernetes.io/is-default-class': 'true' } }
    listResources.mockResolvedValue({ items: [{ metadata: { name: 'nginx', ...isDefault } }, item('traefik')] })
    const { picker } = setup(PICKERS.ingressClasses)
    picker.open()
    await vi.waitFor(() => expect(picker.status.value).toBe('ready'))
    expect(picker.names.value).toEqual(['nginx', 'traefik'])
    expect(picker.notes.value).toEqual({ nginx: 'default' })
    expect(listResources.mock.calls[0][0]).toMatchObject({ namespace: '', resourceType: 'ingressclasses' })
  })

  async function notesOf(spec: PickerSpec, items: Record<string, unknown>[]) {
    listResources.mockResolvedValue({ items })
    const { picker } = setup(spec)
    picker.open()
    await vi.waitFor(() => expect(picker.status.value).toBe('ready'))
    return { names: picker.names.value, notes: picker.notes.value }
  }

  it('marks the default StorageClass, by either annotation', async () => {
    const marked = (key: string) => ({ annotations: { [key]: 'true' } })
    const { notes } = await notesOf(PICKERS.storageClasses, [
      { metadata: { name: 'fast', ...marked('storageclass.kubernetes.io/is-default-class') } },
      { metadata: { name: 'old', ...marked('storageclass.beta.kubernetes.io/is-default-class') } },
      item('slow'),
    ])
    expect(notes).toEqual({ fast: 'default', old: 'default' })
  })

  it('marks volumes by their claim, claims and snapshots by what they lack', async () => {
    const volume = (name: string, phase: string, claimRef?: Record<string, unknown>) => item(name, { spec: { claimRef }, status: { phase } })
    expect((await notesOf(PICKERS.persistentVolumes, [
      volume('free', 'Available'),
      volume('held', 'Available', { namespace: 'team-a', name: 'db' }),
      volume('used', 'Bound', { namespace: 'team-b', name: 'web' }),
      volume('old', 'Released', { namespace: 'team-a', name: 'gone' }),
    ])).notes).toEqual({ held: 'reserved for team-a/db', used: 'bound to team-b/web', old: 'Released' })
    const claims = [item('a', { status: { phase: 'Bound' } }), item('b', { status: { phase: 'Pending' } })]
    expect((await notesOf(PICKERS.cloneSources, claims)).notes).toEqual({ b: 'Pending' })
    // A pod's volume may well wait for its first pod: no mark there.
    expect((await notesOf(PICKERS.pvcs, claims)).notes).toEqual({})
    expect((await notesOf(PICKERS.volumeSnapshots, [item('s1', { status: { readyToUse: true } }), item('s2', { status: {} })])).notes)
      .toEqual({ s2: 'not ready' })
    expect(listResources.mock.calls.at(-1)?.[0]).toMatchObject({ resourceType: 'snapshot.storage.k8s.io.volumesnapshots' })
  })

  it('puts the ReplicaSets a Deployment owns last, its idle ones after them, and marks the owner', async () => {
    const owned = (name: string, replicas: number) => ({
      metadata: { name, ownerReferences: [{ kind: 'Deployment', name: 'web', controller: true }] }, spec: { replicas },
    })
    const { names, notes } = await notesOf(PICKERS.replicaSets, [owned('web-1', 0), owned('web-2', 2), item('z-own')])
    expect(names).toEqual(['z-own', 'web-2', 'web-1'])
    expect(notes).toEqual({ 'web-1': 'Deployment web', 'web-2': 'Deployment web' })
  })

  it('marks each autoscaler with its target', async () => {
    const { notes } = await notesOf(PICKERS.autoscalers, [item('web', { spec: { scaleTargetRef: { kind: 'Deployment', name: 'web' } } })])
    expect(notes).toEqual({ web: 'Deployment/web' })
  })

  it('pages until the cap and marks a longer list', async () => {
    let n = 0
    listResources.mockImplementation(async () => ({
      items: Array.from({ length: 25 }, () => item(`cm-${String(n++).padStart(4, '0')}`)), continueToken: 'more',
    }))
    const { picker } = setup(PICKERS.configMaps)
    picker.open()
    await vi.waitFor(() => expect(picker.status.value).toBe('ready'))
    expect(picker.names.value).toHaveLength(MAX_NAMES)
    expect(picker.truncated.value).toBe(true)
  })

  it('ends on a list that repeats itself', async () => {
    listResources.mockImplementation(async () => ({ items: [item('same')], continueToken: 'more' }))
    const { picker } = setup(PICKERS.configMaps)
    picker.open()
    await vi.waitFor(() => expect(picker.status.value).toBe('ready'))
    expect(picker.names.value).toEqual(['same'])
  })

  it('reads every field selector of a kind and merges the names', async () => {
    listResources.mockImplementation(async (request: { fieldSelector?: string }) => ({
      items: [item(request.fieldSelector?.endsWith('dockercfg') ? 'old-registry' : 'registry')],
    }))
    const { picker } = setup(PICKERS.pullSecrets)
    picker.open()
    await vi.waitFor(() => expect(picker.status.value).toBe('ready'))
    expect(listResources.mock.calls.map(call => call[0].fieldSelector)).toEqual([
      'type=kubernetes.io/dockerconfigjson', 'type=kubernetes.io/dockercfg',
    ])
    expect(picker.names.value).toEqual(['old-registry', 'registry'])
  })

  it('turns a refusal into typed input with a plain hint', async () => {
    listResources.mockRejectedValue(new ConnectError('forbidden: secrets is forbidden', Code.PermissionDenied))
    const { picker } = setup()
    picker.open()
    await settle()
    expect(picker.status.value).toBe('denied')
    expect(pickerProblem(picker.status.value)).toBe("You don't have permission to list these; type the name.")
  })

  it('turns another failure into typed input without the raw error', async () => {
    listResources.mockImplementation(async () => { throw new Error('boom: secret value inside') })
    const { picker } = setup()
    picker.open()
    await settle()
    expect(picker.status.value).toBe('failed')
    expect(pickerProblem(picker.status.value)).toBe('The list could not be read; type the name.')
  })

  it('drops a late answer after a namespace change, and reads again on the next opening', async () => {
    const first = deferred<{ items: unknown[] }>()
    listResources.mockReturnValueOnce(first.promise).mockResolvedValueOnce({ items: [item('new')] })
    const { picker, namespace } = setup()
    picker.open()
    namespace.value = 'team-b'
    await nextTick()
    first.resolve({ items: [item('old')] })
    await Promise.resolve()
    expect(picker.status.value).toBe('idle')
    expect(picker.names.value).toEqual([])
    picker.open()
    await vi.waitFor(() => expect(picker.names.value).toEqual(['new']))
    expect(listResources.mock.calls[1][0].namespace).toBe('team-b')
    expect((listResources.mock.calls[0][1] as AbortSignal).aborted).toBe(true)
  })

  it('puts headless Services first', async () => {
    listResources.mockResolvedValue({ items: [
      item('api', { spec: { clusterIP: '10.0.0.1' } }), item('db', { spec: { clusterIP: 'None' } }), item('cache', { spec: {} }),
    ] })
    const { picker } = setup(PICKERS.services)
    picker.open()
    await vi.waitFor(() => expect(picker.status.value).toBe('ready'))
    expect(picker.names.value).toEqual(['db', 'api', 'cache'])
  })

  it('drops the list on an identity change, so the next opening reads with the new identity', async () => {
    listResources.mockResolvedValue({ items: [item('a')] })
    const { picker } = setup()
    picker.open()
    await vi.waitFor(() => expect(picker.status.value).toBe('ready'))
    window.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'identity' } }))
    expect(picker.status.value).toBe('idle')
    expect(picker.names.value).toEqual([])
  })

  it('reads a cluster-scoped kind without a namespace and keeps it on a namespace change', async () => {
    listResources.mockResolvedValue({ items: [item('fast')] })
    const { picker, namespace } = setup(PICKERS.storageClasses, '')
    picker.open()
    await vi.waitFor(() => expect(picker.status.value).toBe('ready'))
    namespace.value = 'other'
    await nextTick()
    expect(picker.names.value).toEqual(['fast'])
    expect(listResources.mock.calls[0][0].namespace).toBe('')
  })
})
