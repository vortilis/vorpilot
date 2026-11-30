/**
 * useCreateResourceForm.test.ts — the create dialog's flow: checks
 * before any call, dry-run then create in mode CREATE, server errors kept in
 * the dialog (no second call), an older hub reported, a denial blocks Create,
 * the preview masks Secret values, and Open in YAML hands the manifest to the
 * Deploy editor's session — asking first when that session holds content.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { effectScope, nextTick, type EffectScope } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import type { ApplyManifestResponse } from '@/services/adapters/types'

const applyManifest = vi.fn()
const checkCreateAccess = vi.fn()
const success = vi.fn()
const confirm = vi.fn()
const push = vi.fn()

vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ applyManifest, checkCreateAccess }) }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => ({ success }) }))
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm }) }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push }) }))
vi.mock('@/composables/useIdentityChange', () => ({ onIdentityChange: () => () => {} }))

import { useCreateResourceForm } from '../useCreateResourceForm'
import { useYamlEditorSessionStore } from '@/stores/yamlEditorSessionStore'
import type { CreateResourceContext } from '../../createForm/dialogContext'

const POD: CreateResourceContext = {
  clusterId: 'prod',
  namespace: 'team-a',
  target: { group: '', version: 'v1', kind: 'Pod', namespaced: true, resource: 'pods' },
}

const created = (action = 'CREATED'): ApplyManifestResponse => ({
  success: true, status: 'SUCCESS', message: '',
  results: [{ documentIndex: 0, apiVersion: 'v1', kind: 'Pod', name: 'web', namespace: 'team-a', status: 'SUCCESS', action }],
})

const scopes: EffectScope[] = []

function setup(context: CreateResourceContext = POD) {
  const close = vi.fn()
  const scope = effectScope()
  scopes.push(scope)
  const form = scope.run(() => useCreateResourceForm(context, close))!
  return { form, close, scope }
}

const flush = async () => { await nextTick(); await Promise.resolve(); await nextTick() }

describe('useCreateResourceForm', () => {
  afterEach(() => {
    scopes.splice(0).forEach(scope => scope.stop())
  })

  beforeEach(() => {
    setActivePinia(createPinia())
    for (const spy of [applyManifest, checkCreateAccess, success, confirm, push]) spy.mockReset()
    checkCreateAccess.mockResolvedValue({ allowed: true, reason: '' })
  })

  it('prefills the namespace and checks values before any call', async () => {
    const { form } = setup()
    expect(form.values.namespace).toBe('team-a')
    await form.create()
    expect(applyManifest).not.toHaveBeenCalled()
    expect(form.fieldErrors.value).toMatchObject({ name: 'Required', image: 'Required' })
  })

  it('dry-runs, then creates in mode CREATE, then notifies and closes', async () => {
    applyManifest.mockResolvedValue(created())
    const { form, close } = setup()
    form.setValue('name', 'web')
    form.setValue('image', 'nginx')
    await form.create()
    expect(applyManifest.mock.calls.map(([request]) => [request.mode, request.dryRun])).toEqual([['CREATE', true], ['CREATE', false]])
    expect(applyManifest.mock.calls[0][0].manifest).toContain('image: nginx')
    expect(success).toHaveBeenCalledWith('Created Pod web', 'in team-a')
    expect(close).toHaveBeenCalled()
  })

  it('keeps a dry-run refusal in the dialog and stops', async () => {
    applyManifest.mockResolvedValue({
      success: false, status: 'FAILED', message: '',
      results: [{
        documentIndex: 0, apiVersion: 'v1', kind: 'Pod', name: 'web', namespace: 'team-a', status: 'FAILED', reason: 'Invalid',
        fieldErrors: [{ field: 'spec.containers[0].image', message: 'Invalid image', type: 'FieldValueInvalid' }],
      }],
    })
    const { form, close } = setup()
    form.setValue('name', 'web')
    form.setValue('image', 'NGINX')
    await form.create()
    expect(applyManifest).toHaveBeenCalledTimes(1)
    expect(form.fieldErrors.value).toEqual({ image: 'Invalid image' })
    expect(close).not.toHaveBeenCalled()
    expect(success).not.toHaveBeenCalled()

    form.setValue('labels', [{ key: 'team', value: 'a' }])
    expect(form.fieldErrors.value).toEqual({ image: 'Invalid image' }) // another field: kept
    form.setValue('image', 'nginx')
    expect(form.fieldErrors.value).toEqual({}) // the edited field loses its error
  })

  it('closing the dialog during the dry-run cancels the create', async () => {
    let answerDryRun: (response: ApplyManifestResponse) => void = () => {}
    applyManifest.mockReturnValueOnce(new Promise(resolve => { answerDryRun = resolve }))
    const { form, scope } = setup()
    form.setValue('name', 'web')
    form.setValue('image', 'nginx')
    const pending = form.create()
    scope.stop() // Cancel / Esc / route change unmounts the dialog
    answerDryRun(created())
    await pending
    expect(applyManifest).toHaveBeenCalledTimes(1)
    expect(applyManifest.mock.calls[0][0].dryRun).toBe(true)
    expect(success).not.toHaveBeenCalled()
  })

  it('ignores Create while a create is running', async () => {
    let answerDryRun: (response: ApplyManifestResponse) => void = () => {}
    applyManifest.mockReturnValueOnce(new Promise(resolve => { answerDryRun = resolve })).mockResolvedValue(created())
    const { form } = setup()
    form.setValue('name', 'web')
    form.setValue('image', 'nginx')
    const first = form.create()
    await form.create()
    answerDryRun(created())
    await first
    expect(applyManifest).toHaveBeenCalledTimes(2) // one dry-run, one create
  })

  it('drops an access answer for a namespace no longer chosen', async () => {
    let answerOld: (value: { allowed: boolean; reason: string }) => void = () => {}
    checkCreateAccess.mockReset()
      .mockReturnValueOnce(new Promise(resolve => { answerOld = resolve }))
      .mockResolvedValue({ allowed: true, reason: '' })
    vi.useFakeTimers()
    try {
      const { form } = setup()
      form.setValue('namespace', 'team-b')
      await vi.advanceTimersByTimeAsync(500)
      answerOld({ allowed: false, reason: '' })
      await flush()
      expect(form.deniedHint.value).toBe('')
      expect(form.canCreate.value).toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('reports an older hub instead of a creation', async () => {
    applyManifest.mockResolvedValue(created('UPDATED'))
    const { form, close } = setup()
    form.setValue('name', 'web')
    form.setValue('image', 'nginx')
    await form.create()
    expect(form.generalErrors.value[0]).toContain('does not support creating')
    expect(close).not.toHaveBeenCalled()
  })

  it('blocks Create when the namespace is denied', async () => {
    checkCreateAccess.mockResolvedValue({ allowed: false, reason: '' })
    const { form } = setup()
    await flush()
    expect(form.canCreate.value).toBe(false)
    expect(form.deniedHint.value).toBe("You don't have permission to create Pod in team-a")
  })

  it('masks Secret values in the preview', () => {
    const { form } = setup({ ...POD, target: { ...POD.target, kind: 'Secret', resource: 'secrets' } })
    form.setValue('name', 'db')
    form.setValue('data', [{ key: 'password', value: 'hunter2' }])
    form.togglePreview()
    expect(form.showPreview.value).toBe(true)
    expect(form.preview.value).not.toContain('hunter2')
  })

  it('opens the manifest in the Deploy editor through its session', async () => {
    const { form, close } = setup()
    form.setValue('name', 'web')
    await form.openInYaml()
    expect(confirm).not.toHaveBeenCalled()
    const session = useYamlEditorSessionStore().get()!
    expect(session.editedManifest).toContain('name: web')
    expect(session).toMatchObject({ activeTemplateShortName: null, showDiff: false, originalManifest: '' })
    expect(close).toHaveBeenCalled()
    expect(push).toHaveBeenCalledWith('/c/prod/deploy')
  })

  it('asks before replacing content in the Deploy editor', async () => {
    const sessions = useYamlEditorSessionStore()
    sessions.save({
      editedManifest: 'kind: Mine', originalManifest: '', activeTemplateShortName: 'x',
      activeTemplateOriginalContent: '', showDiff: true, validationResult: null, savedAt: Date.now(),
    })
    const { form } = setup()
    confirm.mockResolvedValueOnce('cancel')
    await form.openInYaml()
    expect(sessions.get()!.editedManifest).toBe('kind: Mine')
    expect(push).not.toHaveBeenCalled()

    confirm.mockResolvedValueOnce('confirm')
    await form.openInYaml()
    expect(sessions.get()!.editedManifest).toContain('kind: Pod')
    expect(push).toHaveBeenCalled()
  })
})
