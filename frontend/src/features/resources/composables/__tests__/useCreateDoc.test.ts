/**
 * useCreateDoc.test.ts — the form state every create form shares: the order
 * of the checks (name, namespace, typed text, the kind's, the schema's) and
 * the manifest limit after them; a server cause on the longest covering
 * target and its tab; a refusal the kind rewrites; the manifest's pruning with the kind's keep, the
 * preview's copy (the kind's changes, the schema's password fields masked);
 * the schema not asked for when the kind has no Other fields; the schema
 * asked for the kind and dropped on unmount (the request aborted, a late
 * answer ignored), a failure leaving no schema; a page's object left as it is
 * when the schema comes, the generic page's seeded with what it does not
 * hold yet — reported, never replacing a root field already set — and a
 * schema that comes during a create applied only after it.
 */
import { describe, it, expect, vi, afterEach } from 'vitest'
import { effectScope, nextTick, type EffectScope } from 'vue'
import type { ApplyManifestResponse, ResourceSchemaResponse } from '@/services/adapters/types'

const getResourceSchema = vi.fn()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ getResourceSchema }) }))

import { useCreateDoc, type CreateDocOptions, type CreateKindSpec } from '../useCreateDoc'
import { writeText } from '../../createForm/formDoc'
import { parseManifest } from '@/lib/manifestYaml'

const SCHEMA: ResourceSchemaResponse = {
  schemaJson: JSON.stringify({ type: 'object', properties: { metadata: {}, spec: { $ref: '#/components/schemas/Spec' } } }),
  definitionsJson: JSON.stringify({
    Spec: { type: 'object', required: ['size'], properties: { size: { type: 'integer' }, token: { type: 'string', format: 'password' } } },
  }),
}

const TARGET = { group: 'example.com', version: 'v1', kind: 'Widget', namespaced: true, resource: 'widgets' }
const scopes: EffectScope[] = []
const flush = async () => { for (let i = 0; i < 4; i++) { await nextTick(); await Promise.resolve() } }

type Tab = 'main' | 'spec'

function deferred<T>() {
  let resolve: (value: T) => void = () => {}
  const promise = new Promise<T>(res => { resolve = res })
  return { promise, resolve }
}

function setup(spec: Partial<CreateKindSpec<Tab>> = {}, options: Partial<CreateDocOptions> = {}, scope = effectScope()) {
  scopes.push(scope)
  return scope.run(() => useCreateDoc<Tab>(
    { clusterId: 'prod', target: TARGET, initial: { apiVersion: 'example.com/v1', kind: 'Widget', metadata: { namespace: 'a' } }, ...options },
    () => ({
      anchors: () => [{ path: ['spec'], tab: 'spec' }],
      handTargets: () => [{ path: 'metadata.name', tab: 'main' }, { path: 'spec', tab: 'spec' }],
      nameError: () => null,
      ...spec,
    }),
  ))!
}

const refusal = (field: string): ApplyManifestResponse => ({
  success: false, status: 'FAILED', message: '',
  results: [{
    documentIndex: 0, apiVersion: 'example.com/v1', kind: 'Widget', name: 'w', namespace: 'a', status: 'FAILED',
    reason: 'Invalid', fieldErrors: [{ field, message: 'bad', type: 'FieldValueInvalid' }],
  }],
})

afterEach(() => {
  scopes.splice(0).forEach(scope => scope.stop())
  getResourceSchema.mockReset()
})

describe('useCreateDoc', () => {
  it('checks the name, the namespace, typed text, then the kind’s and the schema’s, the first error per field', async () => {
    getResourceSchema.mockResolvedValue(SCHEMA)
    const form = setup({
      nameError: () => 'Required',
      checks: () => ({ 'spec.size': 'From the kind', 'spec.other': 'Kind only' }),
    }, { initial: { apiVersion: 'example.com/v1', kind: 'Widget', metadata: {} } })
    await flush()
    writeText(form.doc, ['spec', 'size'], 'integer', 'x')
    expect(form.validate()).toBe(false)
    expect(form.doc.errors).toEqual({
      'metadata.name': 'Required', 'metadata.namespace': 'Required', 'spec.size': 'Must be a whole number', 'spec.other': 'Kind only',
    })
  })

  it('refuses a manifest over the hub’s limit once the fields are right', () => {
    const form = setup()
    writeText(form.doc, ['spec', 'blob'], 'string', 'x'.repeat(1024 * 1024))
    expect(form.validate()).toBe(false)
    expect(form.doc.errors).toEqual({})
    expect(form.generalErrors.value[0]).toContain('too large to send')
  })

  it('puts a cause on the longest covering target and marks its tab', () => {
    const form = setup()
    expect(form.interpret(refusal('spec.size'), { kind: 'Widget', name: 'w', namespace: 'a' })).toBe(false)
    expect(form.doc.errors).toEqual({ spec: 'size: bad' })
    expect([...form.tabsWithErrors.value]).toEqual(['spec'])
  })

  it('lets the kind rewrite a refusal’s general errors and move one onto a field', () => {
    const form = setup({
      refusal: (general, errors) => {
        errors['metadata.name'] = 'Moved'
        return general.map(message => `Kind: ${message}`)
      },
    })
    const response: ApplyManifestResponse = {
      success: false, status: 'FAILED', message: '',
      results: [{
        documentIndex: 0, apiVersion: 'example.com/v1', kind: 'Widget', name: 'w', namespace: 'a', status: 'FAILED',
        reason: 'Forbidden', errorMessage: 'forbidden',
      }],
    }
    expect(form.interpret(response, { kind: 'Widget', name: 'w', namespace: 'a' })).toBe(false)
    expect(form.generalErrors.value).toEqual(['Kind: forbidden'])
    expect(form.doc.errors).toEqual({ 'metadata.name': 'Moved' })
  })

  it('keeps what the kind keeps, changes the preview’s copy only, masks the schema’s password fields', async () => {
    getResourceSchema.mockResolvedValue(SCHEMA)
    const form = setup({
      keep: path => path.join('.') === 'spec.empty',
      previewCopy: copy => { (copy.spec as Record<string, unknown>).size = 'hidden' },
    })
    await flush()
    form.doc.object.spec = { size: 3, empty: {}, dropped: {}, token: 'hunter2' }
    expect(parseManifest(form.manifest())).toMatchObject({ spec: { size: 3, empty: {}, token: 'hunter2' } })
    expect((parseManifest(form.manifest()) as { spec: object }).spec).not.toHaveProperty('dropped')
    const preview = parseManifest(form.manifest(true)) as { spec: Record<string, unknown> }
    expect(preview.spec).toMatchObject({ size: 'hidden', token: '••••' })
  })

  it('asks for no schema when the kind has no Other fields', () => {
    setup({}, { withSchema: false })
    expect(getResourceSchema).not.toHaveBeenCalled()
  })

  it('asks for the kind’s schema; a failure leaves none', async () => {
    getResourceSchema.mockRejectedValue(new Error('Unimplemented'))
    const form = setup()
    expect(getResourceSchema.mock.calls[0][0]).toEqual({ clusterId: 'prod', group: 'example.com', version: 'v1', kind: 'Widget' })
    expect(form.schemaLoading.value).toBe(true)
    await flush()
    expect(form.schemaLoading.value).toBe(false)
    expect(form.schema.value).toBeNull()
  })

  it('unmounting aborts the schema request and drops a late answer', async () => {
    const answer = deferred<ResourceSchemaResponse>()
    getResourceSchema.mockReturnValue(answer.promise)
    const scope = effectScope()
    const form = setup({}, { seedFromSchema: true }, scope)
    const signal = getResourceSchema.mock.calls[0][1] as AbortSignal
    scope.stop()
    expect(signal.aborted).toBe(true)
    answer.resolve(SCHEMA)
    await flush()
    expect(form.schema.value).toBeNull()
    expect(form.doc.object.spec).toBeUndefined()
  })

  it('leaves a page’s object as it is when the schema comes; the generic page’s is seeded and says with what', async () => {
    getResourceSchema.mockResolvedValue(SCHEMA)
    const onSeeded = vi.fn()
    const page = setup({}, { onSeeded })
    const generic = setup({}, { seedFromSchema: true, onSeeded })
    await flush()
    expect(page.doc.object.spec).toBeUndefined()
    expect(generic.doc.object.spec).toEqual({})
    expect(onSeeded.mock.calls).toEqual([[{ spec: {} }]])
  })

  it('a root field set before the schema came is not replaced by its seed, nor reported', async () => {
    const answer = deferred<ResourceSchemaResponse>()
    getResourceSchema.mockReturnValue(answer.promise)
    const onSeeded = vi.fn()
    const form = setup({}, { seedFromSchema: true, onSeeded })
    form.doc.object.spec = { size: 2 }
    answer.resolve(SCHEMA)
    await flush()
    expect(form.doc.object.spec).toEqual({ size: 2 })
    expect(onSeeded).not.toHaveBeenCalled()
    expect(form.schema.value).not.toBeNull()
  })

  it('a schema that comes during a create is applied after it', async () => {
    const answer = deferred<ResourceSchemaResponse>()
    getResourceSchema.mockReturnValue(answer.promise)
    let busy = true
    const form = setup({}, { seedFromSchema: true, busy: () => busy })
    answer.resolve(SCHEMA)
    await flush()
    expect(form.schema.value).toBeNull()
    expect(form.doc.object.spec).toBeUndefined()
    busy = false
    form.applyPendingSchema()
    expect(form.schema.value).not.toBeNull()
    expect(form.doc.object.spec).toEqual({})
  })

  it('checks the schema’s required fields before any call and writes them into the manifest', async () => {
    getResourceSchema.mockResolvedValue(SCHEMA)
    const form = setup({}, { seedFromSchema: true })
    await flush()
    expect(form.validate()).toBe(false)
    expect(form.doc.errors).toEqual({ 'spec.size': 'Required' })
    writeText(form.doc, ['spec', 'size'], 'integer', '3')
    expect(form.validate()).toBe(true)
    expect(parseManifest(form.manifest())).toMatchObject({ spec: { size: 3 } })
  })
})
