/**
 * useCreateResourceForm.schema.test.ts — the create dialog with a form built
 * from the schema: the schema is asked for only for kinds
 * without a curated form, what was typed while it loads is kept, a failure
 * keeps the short form, closing aborts the request and drops a late answer, a
 * schema that comes during a create is applied after it, the schema part is
 * checked before any call and goes into the manifest, required fields only
 * YAML can set are listed, and server errors land on their nodes.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { effectScope, nextTick, type EffectScope } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import type { ApplyManifestResponse, ResourceSchemaResponse } from '@/services/adapters/types'

const applyManifest = vi.fn()
const checkCreateAccess = vi.fn()
const getResourceSchema = vi.fn()
const success = vi.fn()

vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ applyManifest, checkCreateAccess, getResourceSchema }) }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => ({ success }) }))
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm: vi.fn() }) }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
vi.mock('@/composables/useIdentityChange', () => ({ onIdentityChange: () => () => {} }))

import { useCreateResourceForm } from '../useCreateResourceForm'
import type { CreateResourceContext } from '../../createForm/dialogContext'
import type { ObjectValue, ScalarValue } from '../../createForm/schemaValues'

const STATEFULSET: CreateResourceContext = {
  clusterId: 'prod',
  namespace: 'team-a',
  target: { group: 'apps', version: 'v1', kind: 'StatefulSet', namespaced: true, resource: 'statefulsets' },
}

const SCHEMA: ResourceSchemaResponse = {
  schemaJson: JSON.stringify({
    type: 'object',
    properties: { apiVersion: { type: 'string' }, kind: { type: 'string' }, metadata: {}, spec: { $ref: '#/components/schemas/Spec' }, status: {} },
  }),
  definitionsJson: JSON.stringify({
    Spec: {
      type: 'object', required: ['selector', 'serviceName', 'extra'],
      properties: {
        selector: { type: 'object', properties: { matchLabels: { type: 'object', additionalProperties: { type: 'string' } } } },
        serviceName: { type: 'string' },
        extra: { type: 'object', 'x-kubernetes-preserve-unknown-fields': true },
      },
    },
  }),
}

const refusal = (field: string, message: string): ApplyManifestResponse => ({
  success: false, status: 'FAILED', message: '',
  results: [{
    documentIndex: 0, apiVersion: 'apps/v1', kind: 'StatefulSet', name: 'db', namespace: 'team-a', status: 'FAILED',
    reason: 'Invalid', fieldErrors: [{ field, message, type: 'FieldValueInvalid' }],
  }],
})

const scopes: EffectScope[] = []

function setup(context: CreateResourceContext = STATEFULSET) {
  const close = vi.fn()
  const scope = effectScope()
  scopes.push(scope)
  const form = scope.run(() => useCreateResourceForm(context, close))!
  return { form, close, scope }
}

function deferred<T>() {
  let resolve: (value: T) => void = () => {}
  let reject: (error: unknown) => void = () => {}
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

const flush = async () => { for (let i = 0; i < 4; i++) { await nextTick(); await Promise.resolve() } }

const specValue = (form: ReturnType<typeof setup>['form']) => form.schemaState.value!.value.fields.spec as ObjectValue

describe('useCreateResourceForm with a schema', () => {
  afterEach(() => {
    scopes.splice(0).forEach(scope => scope.stop())
  })

  beforeEach(() => {
    setActivePinia(createPinia())
    for (const spy of [applyManifest, checkCreateAccess, getResourceSchema, success]) spy.mockReset()
    checkCreateAccess.mockResolvedValue({ allowed: true, reason: '' })
  })

  it('a curated kind never asks for a schema', () => {
    setup({ ...STATEFULSET, target: { group: '', version: 'v1', kind: 'Pod', namespaced: true, resource: 'pods' } })
    expect(getResourceSchema).not.toHaveBeenCalled()
  })

  it('loads the schema for the kind and keeps what was typed meanwhile', async () => {
    const answer = deferred<ResourceSchemaResponse>()
    getResourceSchema.mockReturnValue(answer.promise)
    const { form } = setup()
    expect(getResourceSchema.mock.calls[0][0]).toEqual({ clusterId: 'prod', group: 'apps', version: 'v1', kind: 'StatefulSet' })
    expect(form.schemaLoading.value).toBe(true)
    form.setValue('name', 'db')
    answer.resolve(SCHEMA)
    await flush()
    expect(form.schemaLoading.value).toBe(false)
    expect(form.schemaState.value).not.toBeNull()
    expect(form.values.name).toBe('db')
    expect(form.yamlOnly.value).toEqual(['spec.extra'])
  })

  it('a failure keeps the short form', async () => {
    getResourceSchema.mockRejectedValue(new Error('Unimplemented'))
    const { form } = setup()
    await flush()
    expect(form.schemaLoading.value).toBe(false)
    expect(form.schemaState.value).toBeNull()
    expect(form.yamlOnly.value).toEqual([])
  })

  it('closing the dialog aborts the request and drops a late answer', async () => {
    const answer = deferred<ResourceSchemaResponse>()
    getResourceSchema.mockReturnValue(answer.promise)
    const { form, scope } = setup()
    const signal = getResourceSchema.mock.calls[0][1] as AbortSignal
    scope.stop()
    expect(signal.aborted).toBe(true)
    answer.resolve(SCHEMA)
    await flush()
    expect(form.schemaState.value).toBeNull()
  })

  it('a schema that comes during a create is applied after it', async () => {
    const answer = deferred<ResourceSchemaResponse>()
    getResourceSchema.mockReturnValue(answer.promise)
    const dryRun = deferred<ApplyManifestResponse>()
    applyManifest.mockReturnValueOnce(dryRun.promise)
    const { form } = setup()
    form.setValue('name', 'db')
    const creating = form.create()
    answer.resolve(SCHEMA)
    await flush()
    expect(form.schemaState.value).toBeNull()
    dryRun.resolve(refusal('spec.selector', 'Required value'))
    await creating
    expect(form.schemaState.value).not.toBeNull()
  })

  it('checks the schema part before any call and writes it into the manifest', async () => {
    getResourceSchema.mockResolvedValue(SCHEMA)
    applyManifest.mockResolvedValue(refusal('spec.selector', 'Required value'))
    const { form } = setup()
    await flush()
    form.setValue('name', 'db')
    await form.create()
    expect(applyManifest).not.toHaveBeenCalled()
    expect(form.schemaErrors.value).toEqual({ 'spec.serviceName': 'Required' })

    ;(specValue(form).fields.serviceName as ScalarValue).text = 'db'
    await form.create()
    const manifest = applyManifest.mock.calls[0][0].manifest as string
    expect(manifest).toContain('serviceName: db')
    expect(manifest).toContain('selector: {}')
    expect(manifest).toContain('extra: {}')
    expect(form.schemaErrors.value).toEqual({ 'spec.selector': 'Required value' })
    expect(form.generalErrors.value).toEqual([])
  })
})
