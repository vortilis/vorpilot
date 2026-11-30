/**
 * SchemaObjectEditor.test.ts — the editor of a form built from a schema
 * (required fields are on screen from the start, a field
 * the form cannot edit is a "Set in YAML" line, an added optional field can be
 * removed again, list elements are added with "Add <item>" and removed one by
 * one, typing reaches the value tree, and errors show on their nodes).
 */
import { describe, it, expect, vi, afterEach } from 'vitest'
import { effectScope, nextTick, ref, type EffectScope } from 'vue'
import { mount } from '@vue/test-utils'
import type { ResourceSchemaResponse } from '@/services/adapters/types'

const getResourceSchema = vi.fn()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ getResourceSchema }) }))

import SchemaObjectEditor from '../createForm/SchemaObjectEditor.vue'
import { SCHEMA_EDITOR, useSchemaForm } from '../../composables/useSchemaForm'
import { propertyNode, type ObjectNode } from '../../createForm/schemaModel'
import type { ArrayValue, ObjectValue, ScalarValue } from '../../createForm/schemaValues'

const SCHEMA: ResourceSchemaResponse = {
  schemaJson: JSON.stringify({ type: 'object', properties: { metadata: {}, spec: { $ref: '#/components/schemas/Spec' } } }),
  definitionsJson: JSON.stringify({
    Spec: {
      type: 'object', required: ['serviceName', 'ports', 'extra'],
      properties: {
        serviceName: { type: 'string', description: 'The governing Service' },
        replicas: { type: 'integer' },
        ports: { type: 'array', items: { type: 'object', required: ['name'], properties: { name: { type: 'string' }, port: { type: 'integer' } } } },
        extra: { type: 'object', 'x-kubernetes-preserve-unknown-fields': true },
      },
    },
  }),
}

const scopes: EffectScope[] = []

async function mountEditor() {
  getResourceSchema.mockResolvedValue(SCHEMA)
  const scope = effectScope()
  scopes.push(scope)
  const schema = scope.run(() => useSchemaForm(
    { clusterId: 'prod', namespace: 'a', target: { group: 'apps', version: 'v1', kind: 'StatefulSet', namespaced: true, resource: 'statefulsets' } },
    { enabled: true, busy: ref(false) },
  ))!
  for (let i = 0; i < 4; i++) { await nextTick(); await Promise.resolve() }
  const state = schema.state.value!
  const specNode = propertyNode(state.source, state.root, 'spec') as ObjectNode
  const spec = state.value.fields.spec as ObjectValue
  const wrapper = mount(SchemaObjectEditor, {
    props: { node: specNode, value: spec, path: 'spec' },
    global: { provide: { [SCHEMA_EDITOR as symbol]: schema.editor } },
  })
  return { wrapper, schema, specNode, spec }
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

  it('typing reaches the value tree and clears that field error', async () => {
    const { wrapper, schema, spec } = await mountEditor()
    schema.setErrors({ 'spec.serviceName': 'Required' })
    await nextTick()
    expect(wrapper.text()).toContain('Required')
    await wrapper.find('input').setValue('db')
    expect((spec.fields.serviceName as ScalarValue).text).toBe('db')
    expect(schema.errors.value).toEqual({})
  })

  it('an added optional field can be removed again', async () => {
    const { wrapper, schema, specNode, spec } = await mountEditor()
    schema.editor.addField(specNode, spec, 'spec', 'replicas')
    await nextTick()
    expect(wrapper.text()).toContain('replicas')
    await wrapper.find('button[title="Remove replicas"]').trigger('click')
    expect('replicas' in spec.fields).toBe(false)
  })

  it('adding what an object lacked drops the error shown on it and its parents', async () => {
    const { wrapper, schema } = await mountEditor()
    schema.setErrors({ spec: 'Invalid value', 'spec.ports': 'Required value', 'spec.serviceName': 'keep' })
    await nextTick()
    const addPort = wrapper.findAll('button').find(button => button.text() === 'Add port')!
    await addPort.trigger('click')
    expect(schema.errors.value).toEqual({ 'spec.serviceName': 'keep' })
  })

  it('adds list elements with their required fields and removes them one by one', async () => {
    const { wrapper, spec } = await mountEditor()
    const addPort = wrapper.findAll('button').find(button => button.text() === 'Add port')!
    await addPort.trigger('click')
    await addPort.trigger('click')
    const ports = spec.fields.ports as ArrayValue
    expect(ports.items).toHaveLength(2)
    expect(wrapper.text()).toContain('port 2')
    await wrapper.find('button[title="Remove port 1"]').trigger('click')
    expect(ports.items).toHaveLength(1)
    expect(wrapper.text()).not.toContain('port 2')
  })
})
