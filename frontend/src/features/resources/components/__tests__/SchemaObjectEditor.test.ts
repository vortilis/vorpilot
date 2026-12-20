/**
 * SchemaObjectEditor.test.ts — the editor of a form drawn from a schema over
 * the form's object (required fields are on screen from the start, a field
 * the form cannot edit is a "Set in YAML" line, an added optional field can be
 * removed again, list elements are added with "Add <item>" and removed one by
 * one keeping the others' typed text, typing reaches the object, errors show
 * on their fields, owned properties are not shown).
 */
import { describe, it, expect, vi, afterEach } from 'vitest'
import { effectScope, nextTick, type EffectScope } from 'vue'
import { mount } from '@vue/test-utils'
import type { ResourceSchemaResponse } from '@/services/adapters/types'

const getResourceSchema = vi.fn()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ getResourceSchema }) }))

import SchemaObjectEditor from '../createForm/SchemaObjectEditor.vue'
import { useCreateDoc } from '../../composables/useCreateDoc'
import { propertyNode, type ObjectNode } from '../../createForm/schemaModel'
import { addProperty, type Owned } from '../../createForm/schemaView'
import { FORM_DOC } from '../../createForm/formDocContext'

const SCHEMA: ResourceSchemaResponse = {
  schemaJson: JSON.stringify({ type: 'object', properties: { metadata: {}, spec: { $ref: '#/components/schemas/Spec' } } }),
  definitionsJson: JSON.stringify({
    Spec: {
      type: 'object', required: ['serviceName', 'ports', 'extra'],
      properties: {
        serviceName: { type: 'string', description: 'The governing Service' },
        replicas: { type: 'integer' },
        paused: { type: 'boolean' },
        ports: { type: 'array', items: { type: 'object', required: ['name'], properties: { name: { type: 'string' }, port: { type: 'integer' } } } },
        extra: { type: 'object', 'x-kubernetes-preserve-unknown-fields': true },
      },
    },
  }),
}

const scopes: EffectScope[] = []

async function mountEditor(owned?: Owned) {
  getResourceSchema.mockResolvedValue(SCHEMA)
  const scope = effectScope()
  scopes.push(scope)
  const form = scope.run(() => useCreateDoc(
    {
      clusterId: 'prod', initial: {}, seedFromSchema: true,
      target: { group: 'apps', version: 'v1', kind: 'StatefulSet', namespaced: true, resource: 'statefulsets' },
    },
    () => ({ anchors: () => [{ path: [], tab: 'main' }], handTargets: () => [], nameError: () => null }),
  ))!
  for (let i = 0; i < 4; i++) { await nextTick(); await Promise.resolve() }
  const state = form.schema.value!
  const schema = { doc: form.doc, setErrors: form.setErrors, errors: { get value() { return { ...form.doc.errors } } } }
  const specNode = propertyNode(state.source, state.root, 'spec') as ObjectNode
  const wrapper = mount(SchemaObjectEditor, {
    props: { node: specNode, path: ['spec'], owned },
    global: { provide: { [FORM_DOC as symbol]: { doc: schema.doc, source: () => state.source } } },
  })
  const spec = () => schema.doc.object.spec as Record<string, unknown>
  return { wrapper, schema, specNode, spec, source: state.source }
}

describe('SchemaObjectEditor', () => {
  afterEach(() => {
    scopes.splice(0).forEach(scope => scope.stop())
  })

  it('shows required fields, a YAML-only line and the Add field menu', async () => {
    const { wrapper } = await mountEditor()
    const text = wrapper.text()
    expect(text).toContain('serviceName')
    expect(text).toContain('The governing Service')
    expect(text).toContain('Set in YAML: the form cannot edit this field.')
    expect(text).toContain('Add port')
    expect(text).toContain('Add field')
    expect(text).not.toContain('replicas')
  })

  it('typing reaches the object and clears that field error', async () => {
    const { wrapper, schema, spec } = await mountEditor()
    schema.setErrors({ 'spec.serviceName': 'Required' })
    await nextTick()
    expect(wrapper.text()).toContain('Required')
    await wrapper.find('input').setValue('db')
    expect(spec().serviceName).toBe('db')
    expect(schema.errors.value).toEqual({})
  })

  it('an added optional field can be removed again', async () => {
    const { wrapper, schema, specNode, spec, source } = await mountEditor()
    addProperty(source, specNode, schema.doc, ['spec'], 'replicas')
    await nextTick()
    expect(wrapper.text()).toContain('replicas')
    await wrapper.find('input[inputmode="numeric"]').setValue('3')
    expect(spec().replicas).toBe(3)
    await wrapper.find('button[title="Remove replicas"]').trigger('click')
    expect('replicas' in spec()).toBe(false)
    expect(wrapper.text()).not.toContain('replicas')
  })

  it('draws an optional boolean as a choice, not a native select', async () => {
    const { wrapper, schema, specNode, source } = await mountEditor()
    addProperty(source, specNode, schema.doc, ['spec'], 'paused')
    await nextTick()
    expect(wrapper.find('select').exists()).toBe(false)
    expect(wrapper.find('button[aria-label="paused: Not set"]').exists()).toBe(true)
  })

  it('adding what an object lacked drops the error shown on it and its parents', async () => {
    const { wrapper, schema } = await mountEditor()
    schema.setErrors({ spec: 'Invalid value', 'spec.ports': 'Required value', 'spec.serviceName': 'keep' })
    await nextTick()
    const addPort = wrapper.findAll('button').find(button => button.text() === 'Add port')!
    await addPort.trigger('click')
    expect(schema.errors.value).toEqual({ 'spec.serviceName': 'keep' })
  })

  it('removes list elements one by one and keeps the others’ typed text', async () => {
    const { wrapper, spec } = await mountEditor()
    const addPort = wrapper.findAll('button').find(button => button.text() === 'Add port')!
    await addPort.trigger('click')
    await addPort.trigger('click')
    expect(spec().ports).toHaveLength(2)
    expect(wrapper.text()).toContain('port 2')
    const nameInputs = () => wrapper.findAll('input').filter(input => !input.attributes('inputmode'))
    await nameInputs()[2].setValue('second')
    await wrapper.find('button[title="Remove port 1"]').trigger('click')
    expect(spec().ports).toEqual([{ name: 'second' }])
    expect(wrapper.text()).not.toContain('port 2')
  })

  it('does not show what a hand-made section owns', async () => {
    const { wrapper } = await mountEditor({ serviceName: true })
    expect(wrapper.text()).not.toContain('serviceName')
    expect(wrapper.text()).toContain('Add port')
  })
})
