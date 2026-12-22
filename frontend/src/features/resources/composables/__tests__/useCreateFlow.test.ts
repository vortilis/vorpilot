/**
 * useCreateFlow.test.ts — the create of every create page: checks before any
 * call, dry-run then create, a second Create while one runs ignored, after
 * every attempt the form's afterCreate, leaving during the dry-run cancels,
 * leaving during the real step reports the end in a notification — a failure
 * without the server's text; the access answer (a denial blocks Create, an
 * answer for a namespace no longer chosen is dropped); Open in YAML hands the
 * manifest to the Deploy editor's session, asking first when that session
 * holds content.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { effectScope, nextTick, ref, type EffectScope } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import type { ApplyManifestResponse } from '@/services/adapters/types'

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
vi.mock('@/composables/useApplyWarningsNotice', () => ({ useApplyWarningsNotice: () => ({ noticeUnseen: vi.fn() }) }))

import { useCreateFlow, type CreateFlowOptions } from '../useCreateFlow'
import { useYamlEditorSessionStore } from '@/stores/yamlEditorSessionStore'

const created: ApplyManifestResponse = {
  success: true, status: 'SUCCESS', message: '',
  results: [{ documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'a', status: 'SUCCESS', action: 'CREATED' }],
}

function deferred<T>() {
  let resolve: (value: T) => void = () => {}
  const promise = new Promise<T>(res => { resolve = res })
  return { promise, resolve }
}

const scopes: EffectScope[] = []

function setup(overrides: Partial<CreateFlowOptions> = {}) {
  const options: CreateFlowOptions = {
    clusterId: 'prod',
    target: { group: 'apps', version: 'v1', kind: 'Deployment', namespaced: true, resource: 'deployments' },
    namespace: () => 'a',
    name: () => 'web',
    manifest: () => 'kind: Deployment',
    validate: () => true,
    interpret: response => response.results?.[0]?.action === 'CREATED',
    onCreated: vi.fn(),
    beforeOpenInYaml: vi.fn(),
    ...overrides,
  }
  const scope = effectScope()
  scopes.push(scope)
  const flow = scope.run(() => useCreateFlow(options))!
  return { flow, options, scope }
}

describe('useCreateFlow', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    for (const spy of [applyManifest, checkCreateAccess, success, error, confirm, push]) spy.mockReset()
    checkCreateAccess.mockResolvedValue({ allowed: true, reason: '' })
  })

  afterEach(() => {
    scopes.splice(0).forEach(scope => scope.stop())
  })

  it('makes no call when the checks fail', async () => {
    const { flow } = setup({ validate: () => false })
    expect(await flow.create()).toBe(false)
    expect(applyManifest).not.toHaveBeenCalled()
  })

  it('dry-runs, then creates, then reports', async () => {
    applyManifest.mockResolvedValue(created)
    const { flow, options } = setup()
    expect(await flow.create()).toBe(true)
    expect(applyManifest.mock.calls.map(call => call[0].dryRun)).toEqual([true, false])
    expect(success).toHaveBeenCalledWith('Created Deployment web', 'in a')
    expect(options.onCreated).toHaveBeenCalled()
  })

  it('leaving during the dry-run cancels the create', async () => {
    const dryRun = deferred<ApplyManifestResponse>()
    applyManifest.mockReturnValueOnce(dryRun.promise)
    const { flow, scope } = setup()
    const creating = flow.create()
    scope.stop()
    dryRun.resolve(created)
    expect(await creating).toBe(false)
    expect(applyManifest).toHaveBeenCalledTimes(1)
  })

  it('leaving during the real step reports a success without going anywhere', async () => {
    const real = deferred<ApplyManifestResponse>()
    applyManifest.mockResolvedValueOnce(created).mockReturnValueOnce(real.promise)
    const { flow, options, scope } = setup()
    const creating = flow.create()
    await vi.waitFor(() => expect(applyManifest).toHaveBeenCalledTimes(2))
    scope.stop()
    real.resolve(created)
    await creating
    expect(success).toHaveBeenCalled()
    expect(options.onCreated).not.toHaveBeenCalled()
  })

  it('a failure after leaving is reported without the server text', async () => {
    const real = deferred<ApplyManifestResponse>()
    applyManifest.mockResolvedValueOnce(created).mockReturnValueOnce(real.promise)
    const { flow, scope } = setup()
    const creating = flow.create()
    await vi.waitFor(() => expect(applyManifest).toHaveBeenCalledTimes(2))
    scope.stop()
    real.resolve({ success: false, status: 'FAILED', message: 'value "hunter2" is invalid', results: [] })
    await creating
    expect(error).toHaveBeenCalledWith('Creating Deployment web failed', 'in a')
    expect(JSON.stringify(error.mock.calls)).not.toContain('hunter2')
  })

  it('ignores Create while a create runs, and calls afterCreate after each attempt', async () => {
    const dryRun = deferred<ApplyManifestResponse>()
    applyManifest.mockReturnValueOnce(dryRun.promise).mockResolvedValue(created)
    const afterCreate = vi.fn()
    const { flow } = setup({ afterCreate })
    const first = flow.create()
    expect(await flow.create()).toBe(false)
    expect(afterCreate).not.toHaveBeenCalled()
    dryRun.resolve(created)
    await first
    expect(applyManifest).toHaveBeenCalledTimes(2) // one dry-run, one create
    expect(afterCreate).toHaveBeenCalledTimes(1)
    applyManifest.mockRejectedValueOnce(new Error('unreachable'))
    await flow.create()
    expect(afterCreate).toHaveBeenCalledTimes(2)
  })

  it('a denial blocks Create and says where', async () => {
    checkCreateAccess.mockResolvedValue({ allowed: false, reason: '' })
    const { flow } = setup()
    await vi.waitFor(() => expect(flow.canCreate.value).toBe(false))
    expect(flow.deniedHint.value).toBe("You don't have permission to create Deployment in a")
    expect(await flow.create()).toBe(false)
    expect(applyManifest).not.toHaveBeenCalled()
  })

  it('drops an access answer for a namespace no longer chosen', async () => {
    const old = deferred<{ allowed: boolean; reason: string }>()
    checkCreateAccess.mockReset().mockReturnValueOnce(old.promise).mockResolvedValue({ allowed: true, reason: '' })
    vi.useFakeTimers()
    try {
      const namespace = ref('a')
      const { flow } = setup({ namespace: () => namespace.value })
      namespace.value = 'b'
      await vi.advanceTimersByTimeAsync(500)
      old.resolve({ allowed: false, reason: '' })
      await nextTick()
      await Promise.resolve()
      expect(flow.deniedHint.value).toBe('')
      expect(flow.canCreate.value).toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('opens the manifest in the Deploy editor through its session', async () => {
    const { flow, options } = setup({ manifest: () => 'kind: Deployment\nname: web' })
    await flow.openInYaml()
    expect(confirm).not.toHaveBeenCalled()
    const session = useYamlEditorSessionStore().get()!
    expect(session.editedManifest).toBe('kind: Deployment\nname: web')
    expect(session).toMatchObject({ activeTemplateShortName: null, showDiff: false, originalManifest: '' })
    expect(options.beforeOpenInYaml).toHaveBeenCalled()
    expect(push).toHaveBeenCalledWith('/c/prod/deploy')
  })

  it('asks before replacing content in the Deploy editor', async () => {
    const sessions = useYamlEditorSessionStore()
    sessions.save({
      editedManifest: 'kind: Mine', originalManifest: '', activeTemplateShortName: 'x',
      activeTemplateOriginalContent: '', showDiff: true, validationResult: null, savedAt: Date.now(),
    })
    const { flow } = setup()
    confirm.mockResolvedValueOnce('cancel')
    await flow.openInYaml()
    expect(sessions.get()!.editedManifest).toBe('kind: Mine')
    expect(push).not.toHaveBeenCalled()

    confirm.mockResolvedValueOnce('confirm')
    await flow.openInYaml()
    expect(sessions.get()!.editedManifest).toBe('kind: Deployment')
    expect(push).toHaveBeenCalled()
  })
})
