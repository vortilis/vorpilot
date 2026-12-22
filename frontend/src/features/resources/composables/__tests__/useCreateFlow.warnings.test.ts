/**
 * useCreateFlow.warnings.test.ts — the API server's warnings in a create:
 * a dry-run that passes with warnings stops before the create (the warnings
 * show, the button reads Create anyway); pressing again with the same text
 * dry-runs and creates, even when the warnings changed (no loop), and the new
 * ones go to the notice; another text asks again; the warnings show only
 * while the form holds that text (an edit drops them for good) and clear on a
 * refusal; a refusal after leaving and a thrown create; the notice is queued
 * before onCreated with what the press drew beyond what was seen — the second
 * call's warnings included — and also after a refused create; leaving during
 * the dry-run still cancels.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { effectScope, nextTick, ref, type EffectScope } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import type { ApplyManifestResponse } from '@/services/adapters/types'

const applyManifest = vi.fn()
const checkCreateAccess = vi.fn()
const success = vi.fn()
const error = vi.fn()
const noticeUnseen = vi.fn()

vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ applyManifest, checkCreateAccess }) }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => ({ success, error }) }))
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm: vi.fn() }) }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
vi.mock('@/composables/useIdentityChange', () => ({ onIdentityChange: () => () => {} }))
vi.mock('@/composables/useApplyWarningsNotice', () => ({ useApplyWarningsNotice: () => ({ noticeUnseen }) }))

import { useCreateFlow, type CreateFlowOptions } from '../useCreateFlow'
import { namespaceDependents } from '../../createForm/namespaceKinds'

function answer(warnings: string[] = [], kind = 'Deployment', name = 'web', failed = false): ApplyManifestResponse {
  return {
    success: !failed, status: failed ? 'FAILED' : 'SUCCESS', message: '',
    results: [{
      documentIndex: 0, apiVersion: 'v1', kind, name, namespace: 'a',
      status: failed ? 'FAILED' : 'SUCCESS', action: failed ? 'ACTION_UNSPECIFIED' : 'CREATED', warnings,
    }],
  }
}

function deferred<T>() {
  let resolve: (value: T) => void = () => {}
  const promise = new Promise<T>(res => { resolve = res })
  return { promise, resolve }
}

const texts = (w: { rows: { text: string }[] }) => w.rows.map(r => r.text)

const scopes: EffectScope[] = []

function setup(overrides: Partial<CreateFlowOptions> = {}) {
  const text = ref('kind: Deployment\nspec: privileged')
  const options: CreateFlowOptions = {
    clusterId: 'prod',
    target: { group: 'apps', version: 'v1', kind: 'Deployment', namespaced: true, resource: 'deployments' },
    namespace: () => 'a',
    name: () => 'web',
    manifest: () => text.value,
    validate: () => true,
    interpret: response => response.results?.[0]?.status !== 'FAILED',
    onCreated: vi.fn(),
    beforeOpenInYaml: vi.fn(),
    ...overrides,
  }
  const scope = effectScope()
  scopes.push(scope)
  const flow = scope.run(() => useCreateFlow(options))!
  return { flow, options, scope, text }
}

describe('useCreateFlow — the API server\'s warnings', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    for (const spy of [applyManifest, checkCreateAccess, success, error, noticeUnseen]) spy.mockReset()
    checkCreateAccess.mockResolvedValue({ allowed: true, reason: '' })
  })

  afterEach(() => {
    scopes.splice(0).forEach(scope => scope.stop())
  })

  it('a dry-run with warnings stops before the create and asks to create anyway', async () => {
    applyManifest.mockResolvedValue(answer(['would violate PodSecurity "restricted"']))
    const { flow, options } = setup()

    expect(await flow.create()).toBe(false)

    expect(applyManifest).toHaveBeenCalledTimes(1)
    expect(applyManifest.mock.calls[0][0].dryRun).toBe(true)
    expect(flow.acknowledged.value).toBe(true)
    expect(flow.clusterWarnings.value).toEqual(['Deployment/web: would violate PodSecurity "restricted"'])
    expect(options.onCreated).not.toHaveBeenCalled()
    expect(noticeUnseen).not.toHaveBeenCalled()
  })

  it('Create anyway with the same text dry-runs and creates, even when the warnings changed', async () => {
    applyManifest.mockResolvedValueOnce(answer(['first']))
    const { flow, options } = setup()
    await flow.create()

    applyManifest
      .mockResolvedValueOnce(answer(['first', 'now also this'])) // the dry-run again
      .mockResolvedValueOnce(answer(['first', 'now also this', 'on write']))
    expect(await flow.create()).toBe(true)

    expect(applyManifest.mock.calls.map(call => call[0].dryRun)).toEqual([true, true, false])
    expect(options.onCreated).toHaveBeenCalledTimes(1)
    const { title, before, after } = noticeUnseen.mock.calls[0][0]
    expect(title).toBe('The cluster warned while creating')
    expect(texts(before)).toEqual(['first'])
    expect(texts(after)).toEqual(['first', 'now also this', 'on write'])
    expect(flow.acknowledged.value).toBe(false)
    expect(flow.clusterWarnings.value).toEqual([])
  })

  it('another text asks again; the warnings show only while the form holds their text', async () => {
    applyManifest.mockResolvedValue(answer(['w']))
    const { flow, text } = setup()
    await flow.create()
    expect(flow.clusterWarnings.value).toHaveLength(1)

    text.value = 'kind: Deployment\nspec: changed'
    expect(flow.acknowledged.value).toBe(false)
    expect(flow.clusterWarnings.value).toEqual([])

    expect(await flow.create()).toBe(false) // a new question, not a create
    expect(applyManifest).toHaveBeenCalledTimes(2)
    expect(applyManifest.mock.calls.every(call => call[0].dryRun)).toBe(true)
    expect(flow.acknowledged.value).toBe(true)
  })

  it('an edit drops the warnings: editing back does not bring them back', async () => {
    applyManifest.mockResolvedValue(answer(['w']))
    const { flow, text } = setup()
    const original = text.value
    await flow.create()
    text.value = 'kind: Deployment\nspec: changed'
    await nextTick()
    text.value = original
    await nextTick()
    expect(flow.acknowledged.value).toBe(false)
    expect(flow.clusterWarnings.value).toEqual([])
  })

  it('a create refused after leaving says it failed and still queues the warnings it drew', async () => {
    const real = deferred<ApplyManifestResponse>()
    applyManifest.mockResolvedValueOnce(answer()).mockReturnValueOnce(real.promise)
    const { flow, scope } = setup()
    const creating = flow.create()
    await vi.waitFor(() => expect(applyManifest).toHaveBeenCalledTimes(2))
    scope.stop()
    real.resolve(answer(['warned on the way'], 'Deployment', 'web', true))
    expect(await creating).toBe(false)
    expect(error).toHaveBeenCalledWith('Creating Deployment web failed', 'in a')
    expect(texts(noticeUnseen.mock.calls[0][0].after)).toEqual(['warned on the way'])
  })

  it('a create that throws shows the error and queues nothing new', async () => {
    applyManifest.mockResolvedValueOnce(answer()).mockRejectedValueOnce(new Error('connection reset'))
    const { flow } = setup()
    expect(await flow.create()).toBe(false)
    expect(flow.generalErrors.value).toEqual(['connection reset'])
    const calls = noticeUnseen.mock.calls
    expect(calls.every(([opts]) => opts.after.rows.length === 0)).toBe(true)
  })

  it('a refused dry-run clears the warnings', async () => {
    applyManifest.mockResolvedValueOnce(answer(['w']))
    const { flow } = setup()
    await flow.create()
    applyManifest.mockResolvedValueOnce(answer([], 'Deployment', 'web', true))
    expect(await flow.create()).toBe(false)
    expect(flow.acknowledged.value).toBe(false)
    expect(flow.clusterWarnings.value).toEqual([])
  })

  it('a plain create queues the notice before onCreated, with what the write added', async () => {
    const order: string[] = []
    noticeUnseen.mockImplementation(() => order.push('notice'))
    applyManifest.mockResolvedValueOnce(answer()).mockResolvedValueOnce(answer(['only on write']))
    const { flow } = setup({ onCreated: () => { order.push('onCreated') } })

    expect(await flow.create()).toBe(true)

    expect(order).toEqual(['notice', 'onCreated'])
    const { before, after } = noticeUnseen.mock.calls[0][0]
    expect(texts(before)).toEqual([])
    expect(texts(after)).toEqual(['only on write'])
  })

  it('a refused create still queues the warnings it drew', async () => {
    applyManifest.mockResolvedValueOnce(answer()).mockResolvedValueOnce(answer(['warned, then refused'], 'Deployment', 'web', true))
    const { flow, options } = setup()
    expect(await flow.create()).toBe(false)
    expect(options.onCreated).not.toHaveBeenCalled()
    expect(texts(noticeUnseen.mock.calls[0][0].after)).toEqual(['warned, then refused'])
  })

  it('leaving during the dry-run cancels, warnings or not', async () => {
    const dryRun = deferred<ApplyManifestResponse>()
    applyManifest.mockReturnValueOnce(dryRun.promise)
    const { flow, scope } = setup()
    const creating = flow.create()
    scope.stop()
    dryRun.resolve(answer())
    expect(await creating).toBe(false)
    expect(applyManifest).toHaveBeenCalledTimes(1)
  })

  it('the second call\'s warnings join the notice', async () => {
    const name = 'team-b'
    applyManifest
      .mockResolvedValueOnce(answer([], 'Namespace', name))
      .mockResolvedValueOnce(answer([], 'Namespace', name))
      .mockResolvedValueOnce({
        success: true, status: 'SUCCESS', message: '',
        results: [{
          documentIndex: 0, apiVersion: 'networking.k8s.io/v1', kind: 'NetworkPolicy', name: 'default-deny-ingress',
          namespace: name, status: 'SUCCESS', action: 'CREATED', warnings: ['policy warns'],
        }],
      })
    const { flow } = setup({
      target: { group: '', version: 'v1', kind: 'Namespace', namespaced: false, resource: 'namespaces' },
      namespace: () => '',
      name: () => name,
      manifest: () => `apiVersion: v1\nkind: Namespace\nmetadata:\n  name: ${name}\n`,
      dependents: () => namespaceDependents({ deny: true, allowSameNamespace: false }, name),
    })

    expect(await flow.create()).toBe(true)
    expect(texts(noticeUnseen.mock.calls[0][0].after)).toEqual(['policy warns'])
  })
})
