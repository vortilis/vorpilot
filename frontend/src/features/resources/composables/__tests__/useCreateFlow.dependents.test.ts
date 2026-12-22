/**
 * useCreateFlow.dependents.test.ts — a create that makes more objects after
 * its own (a Namespace's NetworkPolicies): the dry-run and the first call
 * hold the object alone, the dependents go in a second call only after
 * CREATED and without a dry-run; a refusal sends nothing more; the set is the
 * one of the moment Create was pressed (a name changed or a box unticked
 * meanwhile changes nothing, the consequence line included); a failed,
 * thrown or empty second answer is said in a notification while the page
 * still moves on; leaving between the calls still sends the second; busy
 * holds until it ends. Create blocked by the form makes no call; Open in
 * YAML takes the dependents as they were at the click, asks the form's
 * question first (Create waits), ignores a second click, stops when the page
 * is left meanwhile, and never carries a dependent without a namespace.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { effectScope, ref, type EffectScope } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import type { ApplyManifestResponse } from '@/services/adapters/types'
import { parseAllManifests } from '@/lib/manifestYaml'

const applyManifest = vi.fn()
const checkCreateAccess = vi.fn()
const success = vi.fn()
const error = vi.fn()
const confirm = vi.fn()
const push = vi.fn()

vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ applyManifest, checkCreateAccess }) }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => ({ success, error }) }))
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm }) }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push }) }))
vi.mock('@/composables/useIdentityChange', () => ({ onIdentityChange: () => () => {} }))
const noticeUnseen = vi.fn()
vi.mock('@/composables/useApplyWarningsNotice', () => ({ useApplyWarningsNotice: () => ({ noticeUnseen }) }))

import { useCreateFlow, type CreateFlowOptions } from '../useCreateFlow'
import { useYamlEditorSessionStore } from '@/stores/yamlEditorSessionStore'
import { namespaceDependents, type PolicyChoice } from '../../createForm/namespaceKinds'
import type { Dependents } from '../../createForm/dependents'

const createdNamespace: ApplyManifestResponse = {
  success: true, status: 'SUCCESS', message: '',
  results: [{ documentIndex: 0, apiVersion: 'v1', kind: 'Namespace', name: 'team-b', namespace: '', status: 'SUCCESS', action: 'CREATED' }],
}

function policiesAnswer(...results: { name: string; failed?: string; reason?: string }[]): ApplyManifestResponse {
  return {
    success: true, status: 'SUCCESS', message: '',
    results: results.map((r, index) => ({
      documentIndex: index, apiVersion: 'networking.k8s.io/v1', kind: 'NetworkPolicy', name: r.name, namespace: 'team-b',
      ...(r.failed ? { status: 'FAILED', reason: r.reason ?? 'Forbidden', errorMessage: r.failed } : { status: 'SUCCESS', action: 'CREATED' }),
    })),
  }
}

function deferred<T>() {
  let resolve: (value: T) => void = () => {}
  const promise = new Promise<T>(res => { resolve = res })
  return { promise, resolve }
}

const scopes: EffectScope[] = []

function setup(overrides: Partial<CreateFlowOptions> = {}) {
  const state = { name: 'team-b', choice: { deny: true, allowSameNamespace: true } as PolicyChoice }
  const options: CreateFlowOptions = {
    clusterId: 'prod',
    target: { group: '', version: 'v1', kind: 'Namespace', namespaced: false, resource: 'namespaces' },
    namespace: () => '',
    name: () => state.name,
    manifest: () => `apiVersion: v1\nkind: Namespace\nmetadata:\n  name: ${state.name}\n`,
    validate: () => true,
    interpret: response => response.results?.[0]?.action === 'CREATED',
    onCreated: vi.fn(),
    beforeOpenInYaml: vi.fn(),
    dependents: () => namespaceDependents(state.choice, state.name),
    ...overrides,
  }
  const scope = effectScope()
  scopes.push(scope)
  const flow = scope.run(() => useCreateFlow(options))!
  return { flow, options, scope, state }
}

const sentDocs = (call: number) => parseAllManifests(applyManifest.mock.calls[call][0].manifest as string).map(doc => doc.toJSON())

describe('useCreateFlow with dependents', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    for (const spy of [applyManifest, checkCreateAccess, success, error, confirm, push]) spy.mockReset()
    checkCreateAccess.mockResolvedValue({ allowed: true, reason: '' })
  })

  afterEach(() => {
    scopes.splice(0).forEach(scope => scope.stop())
  })

  it('sends the dependents in a second call, after CREATED and without a dry-run', async () => {
    applyManifest.mockResolvedValueOnce(createdNamespace).mockResolvedValueOnce(createdNamespace)
      .mockResolvedValueOnce(policiesAnswer({ name: 'default-deny-ingress' }, { name: 'allow-same-namespace' }))
    const { flow, options } = setup()
    expect(await flow.create()).toBe(true)
    expect(applyManifest.mock.calls.map(call => call[0].dryRun)).toEqual([true, false, false])
    expect(sentDocs(0).map(doc => doc.kind)).toEqual(['Namespace'])
    expect(sentDocs(1).map(doc => doc.kind)).toEqual(['Namespace'])
    expect(sentDocs(2).map(doc => [doc.metadata.name, doc.metadata.namespace])).toEqual([
      ['default-deny-ingress', 'team-b'], ['allow-same-namespace', 'team-b'],
    ])
    expect(applyManifest.mock.calls[2][0].mode).toBe('CREATE')
    expect(success).toHaveBeenCalledWith(
      'Created Namespace team-b', 'with NetworkPolicy default-deny-ingress, NetworkPolicy allow-same-namespace')
    expect(error).not.toHaveBeenCalled()
    expect(options.onCreated).toHaveBeenCalled()
  })

  it('sends nothing more when the object is refused', async () => {
    applyManifest.mockResolvedValueOnce(createdNamespace).mockResolvedValueOnce({
      success: false, status: 'FAILED', message: '',
      results: [{ documentIndex: 0, apiVersion: 'v1', kind: 'Namespace', name: 'team-b', namespace: '', status: 'FAILED', reason: 'AlreadyExists' }],
    })
    const { flow } = setup()
    expect(await flow.create()).toBe(false)
    expect(applyManifest).toHaveBeenCalledTimes(2)
  })

  it('keeps the set of the moment Create was pressed', async () => {
    const real = deferred<ApplyManifestResponse>()
    applyManifest.mockResolvedValueOnce(createdNamespace).mockReturnValueOnce(real.promise)
      .mockResolvedValueOnce(policiesAnswer({ name: 'default-deny-ingress' }, { name: 'allow-same-namespace' }))
    const { flow, state } = setup()
    const creating = flow.create()
    await vi.waitFor(() => expect(applyManifest).toHaveBeenCalledTimes(2))
    state.name = 'other'
    state.choice.deny = false
    real.resolve(createdNamespace)
    await creating
    expect(sentDocs(2).map(doc => doc.metadata.namespace)).toEqual(['team-b', 'team-b'])
  })

  it('says a partial create in a notification and still moves on', async () => {
    applyManifest.mockResolvedValueOnce(createdNamespace).mockResolvedValueOnce(createdNamespace)
      .mockResolvedValueOnce(policiesAnswer({ name: 'default-deny-ingress' }, { name: 'allow-same-namespace', failed: 'denied by policy' }))
    const { flow, options } = setup()
    expect(await flow.create()).toBe(true)
    expect(success).toHaveBeenCalledWith('Created Namespace team-b', 'with NetworkPolicy default-deny-ingress')
    expect(error).toHaveBeenCalledWith(
      'NetworkPolicy allow-same-namespace was not created in team-b',
      "NetworkPolicy allow-same-namespace: denied by policy. Pods in team-b can't reach each other.",
    )
    expect(options.onCreated).toHaveBeenCalled()
    expect(flow.generalErrors.value).toEqual([])
  })

  it('says a thrown or empty second answer in a notification', async () => {
    applyManifest.mockResolvedValueOnce(createdNamespace).mockResolvedValueOnce(createdNamespace)
      .mockRejectedValueOnce(new Error('connection reset'))
    const { flow, options } = setup()
    expect(await flow.create()).toBe(true)
    expect(error).toHaveBeenCalledWith('2 objects were not created in team-b', expect.stringContaining('connection reset'))
    expect(options.onCreated).toHaveBeenCalled()

    error.mockReset()
    applyManifest.mockResolvedValueOnce(createdNamespace).mockResolvedValueOnce(createdNamespace)
      .mockResolvedValueOnce({ success: false, status: 'FAILED', message: 'nothing applied', results: [] })
    await flow.create()
    expect(error).toHaveBeenCalledWith('2 objects were not created in team-b', expect.stringContaining('nothing applied'))
  })

  it('says AlreadyExists of a dependent as already there', async () => {
    applyManifest.mockResolvedValueOnce(createdNamespace).mockResolvedValueOnce(createdNamespace)
      .mockResolvedValueOnce(policiesAnswer(
        { name: 'default-deny-ingress', failed: 'exists', reason: 'AlreadyExists' }, { name: 'allow-same-namespace' }))
    const { flow } = setup()
    await flow.create()
    expect(success).toHaveBeenCalledWith(
      'Created Namespace team-b', 'with NetworkPolicy default-deny-ingress (already there), NetworkPolicy allow-same-namespace')
    expect(error).not.toHaveBeenCalled()
  })

  it('sends the dependents after leaving between the calls, and holds busy until they end', async () => {
    const real = deferred<ApplyManifestResponse>()
    const second = deferred<ApplyManifestResponse>()
    applyManifest.mockResolvedValueOnce(createdNamespace).mockReturnValueOnce(real.promise).mockReturnValueOnce(second.promise)
    const { flow, options, scope } = setup()
    const creating = flow.create()
    await vi.waitFor(() => expect(applyManifest).toHaveBeenCalledTimes(2))
    scope.stop()
    real.resolve(createdNamespace)
    await vi.waitFor(() => expect(applyManifest).toHaveBeenCalledTimes(3))
    expect(flow.busy.value).toBe(true)
    expect(flow.creating.value).toBe(true)
    second.resolve(policiesAnswer({ name: 'default-deny-ingress' }, { name: 'allow-same-namespace' }))
    await creating
    expect(flow.busy.value).toBe(false)
    expect(success).toHaveBeenCalled()
    expect(options.onCreated).not.toHaveBeenCalled()
  })

  it('never sends a dependent outside the created namespace', async () => {
    applyManifest.mockResolvedValueOnce(createdNamespace).mockResolvedValueOnce(createdNamespace)
    const { flow } = setup({
      dependents: () => namespaceDependents({ deny: true, allowSameNamespace: false }, 'someone-else'),
    })
    await flow.create()
    expect(applyManifest).toHaveBeenCalledTimes(2)
    expect(error).toHaveBeenCalledWith('NetworkPolicy default-deny-ingress was not created in team-b', expect.stringContaining('not sent'))
  })

  it('makes no call while the form blocks Create (Cmd+Enter included)', async () => {
    const reason = ref('No permission')
    const { flow } = setup({ blocked: () => reason.value })
    expect(flow.canCreate.value).toBe(false)
    expect(flow.blockedReason.value).toBe('No permission')
    expect(await flow.create()).toBe(false)
    expect(applyManifest).not.toHaveBeenCalled()
    reason.value = ''
    expect(flow.canCreate.value).toBe(true)
  })

  it('opens the dependents in YAML after the form says yes, and ignores a second click meanwhile', async () => {
    const answer = deferred<boolean>()
    const confirmOpenInYaml = vi.fn(() => answer.promise)
    const { flow } = setup({ confirmOpenInYaml })
    const first = flow.openInYaml()
    expect(flow.opening.value).toBe(true)
    await flow.openInYaml()
    expect(confirmOpenInYaml).toHaveBeenCalledTimes(1)
    answer.resolve(true)
    await first
    expect(flow.opening.value).toBe(false)
    const docs = parseAllManifests(useYamlEditorSessionStore().get()!.editedManifest).map(doc => doc.toJSON())
    expect(docs.map(doc => doc.kind)).toEqual(['Namespace', 'NetworkPolicy', 'NetworkPolicy'])
    expect(push).toHaveBeenCalledWith('/c/prod/deploy')
  })

  it('says the consequence of the set fixed at the press, whatever the boxes say later', async () => {
    const real = deferred<ApplyManifestResponse>()
    applyManifest.mockResolvedValueOnce(createdNamespace).mockReturnValueOnce(real.promise)
      .mockResolvedValueOnce(policiesAnswer({ name: 'default-deny-ingress' }, { name: 'allow-same-namespace', failed: 'denied' }))
    const { flow, state } = setup()
    const creating = flow.create()
    await vi.waitFor(() => expect(applyManifest).toHaveBeenCalledTimes(2))
    state.choice.deny = false
    state.choice.allowSameNamespace = false
    real.resolve(createdNamespace)
    await creating
    expect(error).toHaveBeenCalledWith(expect.any(String), expect.stringContaining("Pods in team-b can't reach each other."))
  })

  it('opens what was there at the click, even if the name changes during the question', async () => {
    const answer = deferred<boolean>()
    const confirmOpenInYaml = vi.fn((_dependents: Dependents | null) => answer.promise)
    const { flow, state } = setup({ confirmOpenInYaml })
    const opening = flow.openInYaml()
    expect(confirmOpenInYaml.mock.calls[0][0]?.objects[0].namespace).toBe('team-b')
    expect(flow.canCreate.value).toBe(false)
    state.name = 'other'
    answer.resolve(true)
    await opening
    const docs = parseAllManifests(useYamlEditorSessionStore().get()!.editedManifest).map(doc => doc.toJSON())
    expect(docs.map(doc => doc.metadata.name)).toEqual(['team-b', 'default-deny-ingress', 'allow-same-namespace'])
    expect(docs.slice(1).map(doc => doc.metadata.namespace)).toEqual(['team-b', 'team-b'])
  })

  it('never opens a dependent without a namespace in YAML', async () => {
    const { flow, state } = setup()
    state.name = ''
    await flow.openInYaml()
    expect(useYamlEditorSessionStore().get()).toBeFalsy()
    expect(flow.generalErrors.value).toEqual(['The objects made after this one need a namespace: name it first.'])
    expect(push).not.toHaveBeenCalled()
  })

  it('does nothing more when the page is left during the form question', async () => {
    const answer = deferred<boolean>()
    const { flow, options, scope } = setup({ confirmOpenInYaml: () => answer.promise })
    const opening = flow.openInYaml()
    scope.stop()
    answer.resolve(true)
    await opening
    expect(useYamlEditorSessionStore().get()).toBeFalsy()
    expect(options.beforeOpenInYaml).not.toHaveBeenCalled()
  })

  it('stays when the form says no', async () => {
    const { flow, options } = setup({ confirmOpenInYaml: async () => false })
    await flow.openInYaml()
    expect(useYamlEditorSessionStore().get()).toBeFalsy()
    expect(options.beforeOpenInYaml).not.toHaveBeenCalled()
    expect(push).not.toHaveBeenCalled()
  })
})
