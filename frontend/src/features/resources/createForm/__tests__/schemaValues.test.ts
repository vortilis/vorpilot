/**
 * schemaValues.test.ts — the value tree of a form built from a schema
 * the initial state, adding and removing fields and list
 * elements, the object it builds (empty values, {} / [] / placeholders, typed
 * values, the three-state boolean, masking), the checks, where a server error
 * goes (map keys and indexes included) and which errors an edit drops.
 */
import { describe, it, expect } from 'vitest'
import { propertyNode, rootNode, type JsonSchema, type ObjectNode, type SchemaSource } from '../schemaModel'
import {
  addableFields, addField, addItem, buildObject, clearErrorsAbove, clearErrorsUnder, formFieldFor, freeRequiredPaths, initialRoot,
  pathForCause, removeField, removeItem, treePaths, validateTree,
  type ArrayValue, type ObjectValue, type ScalarValue,
} from '../schemaValues'
import { MASK } from '../buildManifest'

const META = 'io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta'

// A StatefulSet-like kind: required objects, a list of objects, typed maps,
// a free required node, a password.
const definitions: Record<string, JsonSchema> = {
  [META]: { type: 'object', properties: { labels: { type: 'object', additionalProperties: { type: 'string' } } } },
  Spec: {
    type: 'object', required: ['selector', 'template', 'extra'],
    properties: {
      replicas: { type: 'integer', minimum: 0 },
      paused: { type: 'boolean' },
      ratio: { type: 'number' },
      selector: { type: 'object', properties: { matchLabels: { type: 'object', additionalProperties: { type: 'string' } } } },
      template: { type: 'object', properties: { metadata: { $ref: `#/components/schemas/${META}` }, spec: { $ref: '#/components/schemas/PodSpec' } } },
      weights: { type: 'object', additionalProperties: { type: 'integer' } },
      ports: { type: 'array', items: { type: 'integer' } },
      extra: { type: 'object', 'x-kubernetes-preserve-unknown-fields': true },
      raw: { type: 'object', 'x-kubernetes-preserve-unknown-fields': true },
      token: { type: 'string', format: 'password' },
      port: { type: 'string', format: 'int-or-string' },
      mode: { type: 'string', enum: ['Fast', 'Slow'], default: 'Fast' },
    },
  },
  PodSpec: {
    type: 'object', required: ['containers'],
    properties: {
      containers: { type: 'array', items: { $ref: '#/components/schemas/Container' } },
      nodeSelector: { type: 'object', additionalProperties: { type: 'string' } },
      hostNetwork: { type: 'boolean' },
    },
  },
  Container: {
    type: 'object', required: ['name'],
    properties: { name: { type: 'string' }, image: { type: 'string' }, privileged: { type: 'boolean' } },
  },
}

const source: SchemaSource = {
  schema: { type: 'object', properties: { metadata: {}, spec: { $ref: '#/components/schemas/Spec' }, status: {} } },
  definitions,
}

function setup(): { root: ObjectNode; value: ObjectValue } {
  const root = rootNode(source)
  if (!root) throw new Error('no root')
  return { root, value: initialRoot(source, root) }
}

const spec = (value: ObjectValue) => value.fields.spec as ObjectValue

function childObject(parent: ObjectNode, name: string): ObjectNode {
  const node = propertyNode(source, parent, name)
  if (node.kind !== 'object') throw new Error(`${name} is ${node.kind}`)
  return node
}

const specNodeOf = (root: ObjectNode) => childObject(root, 'spec')

describe('initial state', () => {
  it('shows required fields down the tree and spec always', () => {
    const { value } = setup()
    expect(Object.keys(spec(value).fields).sort()).toEqual(['extra', 'selector', 'template'])
    expect((spec(value).fields.template as ObjectValue).fields).toEqual({})
  })

  it('a required boolean starts false, an optional one unset, an enum with its default', () => {
    const { root, value } = setup()
    const sNode = specNodeOf(root)
    addField(source, sNode, spec(value), 'mode')
    addField(source, sNode, spec(value), 'paused')
    expect((spec(value).fields.mode as ScalarValue).text).toBe('Fast')
    expect((spec(value).fields.paused as ScalarValue).text).toBe('')

    const required: SchemaSource = {
      schema: { type: 'object', properties: { spec: { type: 'object', required: ['on'], properties: { on: { type: 'boolean' } } } } },
      definitions: {},
    }
    const rootOfRequired = rootNode(required)!
    expect(spec(initialRoot(required, rootOfRequired)).fields.on).toEqual({ kind: 'scalar', text: 'false' })
  })
})

describe('edits', () => {
  it('adds and removes optional fields; required ones stay; free ones are not offered', () => {
    const { root, value } = setup()
    const sNode = specNodeOf(root)
    expect(addableFields(source, sNode, spec(value))).toEqual(['replicas', 'paused', 'ratio', 'weights', 'ports', 'token', 'port', 'mode'])
    addField(source, sNode, spec(value), 'replicas')
    expect(spec(value).fields.replicas).toEqual({ kind: 'scalar', text: '' })
    removeField(sNode, spec(value), 'replicas')
    removeField(sNode, spec(value), 'selector')
    expect(Object.keys(spec(value).fields).sort()).toEqual(['extra', 'selector', 'template'])
  })

  it('a list element starts with its required fields and can be removed', () => {
    const { root, value } = setup()
    const sNode = specNodeOf(root)
    const template = childObject(sNode, 'template')
    const templateValue = spec(value).fields.template as ObjectValue
    addField(source, template, templateValue, 'spec')
    const podSpec = childObject(template, 'spec')
    const containersNode = propertyNode(source, podSpec, 'containers')
    if (containersNode.kind !== 'array') throw new Error('containers')
    const containers = (templateValue.fields.spec as ObjectValue).fields.containers as ArrayValue
    addItem(source, containersNode, containers)
    addItem(source, containersNode, containers)
    expect(containers.items[0]).toEqual({ kind: 'object', fields: { name: { kind: 'scalar', text: '' } } })
    removeItem(containers, 0)
    expect(containers.items).toHaveLength(1)
  })
})

describe('buildObject', () => {
  it('writes required objects as {} and lists as [], a placeholder for a free required node', () => {
    const { root, value } = setup()
    expect(buildObject(source, root, value, false)).toEqual({ spec: { selector: {}, template: {}, extra: {} } })
  })

  it('types values by the schema and leaves out empty optional ones', () => {
    const { root, value } = setup()
    const sNode = specNodeOf(root)
    const s = spec(value)
    for (const name of ['replicas', 'paused', 'ratio', 'weights', 'ports', 'token', 'port', 'mode']) addField(source, sNode, s, name)
    ;(s.fields.replicas as ScalarValue).text = ' 3 '
    ;(s.fields.paused as ScalarValue).text = ''
    ;(s.fields.ratio as ScalarValue).text = '0.5'
    s.fields.weights = { kind: 'map', rows: [{ key: 'a', value: '2' }, { key: ' ', value: 'x' }] }
    s.fields.ports = { kind: 'list', items: ['80', ' ', '443'] }
    ;(s.fields.token as ScalarValue).text = 'secret'
    ;(s.fields.port as ScalarValue).text = 'http'
    const built = buildObject(source, root, value, false)?.spec as Record<string, unknown>
    expect(built).toMatchObject({ replicas: 3, ratio: 0.5, weights: { a: 2 }, ports: [80, 443], token: 'secret', port: 'http', mode: 'Fast' })
    expect(built).not.toHaveProperty('paused')
    ;(s.fields.paused as ScalarValue).text = 'false'
    ;(s.fields.port as ScalarValue).text = '8080'
    const again = buildObject(source, root, value, true)?.spec as Record<string, unknown>
    expect(again).toMatchObject({ paused: false, port: 8080, token: MASK })
  })

  it('writes each list element the user added, empty or not', () => {
    const { root, value } = setup()
    const template = childObject(specNodeOf(root), 'template')
    const templateValue = spec(value).fields.template as ObjectValue
    addField(source, template, templateValue, 'spec')
    const built = buildObject(source, root, value, false)?.spec as Record<string, unknown>
    expect(built.template).toEqual({ spec: { containers: [] } })
  })
})

describe('validateTree', () => {
  it('checks required scalars, numbers, bounds, typed maps and lists, by path', () => {
    const { root, value } = setup()
    const sNode = specNodeOf(root)
    const s = spec(value)
    for (const name of ['replicas', 'ratio', 'weights', 'ports']) addField(source, sNode, s, name)
    ;(s.fields.replicas as ScalarValue).text = '-1'
    ;(s.fields.ratio as ScalarValue).text = 'half'
    s.fields.weights = { kind: 'map', rows: [{ key: 'a', value: 'x' }] }
    s.fields.ports = { kind: 'list', items: ['80', 'http'] }
    const template = childObject(sNode, 'template')
    addField(source, template, s.fields.template as ObjectValue, 'spec')
    const podSpec = childObject(template, 'spec')
    const containersNode = propertyNode(source, podSpec, 'containers')
    if (containersNode.kind !== 'array') throw new Error('containers')
    addItem(source, containersNode, ((s.fields.template as ObjectValue).fields.spec as ObjectValue).fields.containers as ArrayValue)
    expect(validateTree(source, root, value)).toEqual({
      'spec.replicas': 'Must be at least 0',
      'spec.ratio': 'Must be a number',
      'spec.weights': 'a: must be a whole number',
      'spec.ports': 'http: must be a whole number',
      'spec.template.spec.containers[0].name': 'Required',
    })
  })

  it('a key without a value in a map of numbers is refused; in a map of strings it is fine', () => {
    const { root, value } = setup()
    addField(source, specNodeOf(root), spec(value), 'weights')
    spec(value).fields.weights = { kind: 'map', rows: [{ key: 'a', value: ' ' }] }
    expect(validateTree(source, root, value)).toEqual({ 'spec.weights': 'a: required' })
    const sel = spec(value).fields.selector as ObjectValue
    addField(source, childObject(specNodeOf(root), 'selector'), sel, 'matchLabels')
    sel.fields.matchLabels = { kind: 'map', rows: [{ key: 'app', value: '' }] }
    spec(value).fields.weights = { kind: 'map', rows: [] }
    expect(validateTree(source, root, value)).toEqual({})
  })

  it('duplicate map keys are refused', () => {
    const { root, value } = setup()
    const sel = (spec(value).fields.selector as ObjectValue)
    addField(source, childObject(specNodeOf(root), 'selector'), sel, 'matchLabels')
    sel.fields.matchLabels = { kind: 'map', rows: [{ key: 'app', value: 'a' }, { key: 'app', value: 'b' }] }
    expect(validateTree(source, root, value)).toEqual({ 'spec.selector.matchLabels': 'Keys must be unique' })
  })
})

describe('where errors go', () => {
  it('matches a cause to the longest path on screen, map keys and the object itself included', () => {
    const { root, value } = setup()
    const sel = spec(value).fields.selector as ObjectValue
    addField(source, childObject(specNodeOf(root), 'selector'), sel, 'matchLabels')
    const paths = treePaths(source, root, value)
    expect(paths).toEqual(expect.arrayContaining(['spec', 'spec.selector', 'spec.selector.matchLabels', 'spec.template', 'spec.extra']))
    expect(pathForCause(paths, 'spec.selector.matchLabels[app]')).toBe('spec.selector.matchLabels')
    expect(pathForCause(paths, '.spec.selector')).toBe('spec.selector')
    expect(pathForCause(paths, 'spec.template.spec.containers')).toBe('spec.template')
    expect(pathForCause(paths, 'metadata.name')).toBeNull()
    expect(pathForCause(paths, '')).toBeNull()
  })

  it('removing drops the errors at and under its path only', () => {
    const errors = { 'spec.a': 'x', 'spec.a.b': 'y', 'spec.a[0]': 'z', 'spec.ab': 'keep', other: 'keep' }
    expect(clearErrorsUnder(errors, 'spec.a')).toEqual({ 'spec.ab': 'keep', other: 'keep' })
  })

  it('an edit drops the errors at its path and on the objects holding it', () => {
    const errors = { spec: 'x', 'spec.template': 'y', 'spec.template.spec': 'z', 'spec.selector': 'keep', 'spec.templates': 'keep' }
    expect(clearErrorsAbove(errors, 'spec.template.spec')).toEqual({ 'spec.selector': 'keep', 'spec.templates': 'keep' })
  })

  it('lists required nodes only YAML can set', () => {
    const { root, value } = setup()
    expect(freeRequiredPaths(source, root, value)).toEqual(['spec.extra'])
  })
})

describe('formFieldFor', () => {
  it('draws booleans as three states, enums with an empty choice, typed text', () => {
    expect(formFieldFor('paused', { kind: 'scalar', type: 'boolean' }, false, 'spec.paused'))
      .toMatchObject({ kind: 'select', options: ['', 'true', 'false'], optionLabels: { '': 'Not set' } })
    expect(formFieldFor('paused', { kind: 'scalar', type: 'boolean' }, true, 'spec.paused'))
      .toMatchObject({ kind: 'select', options: ['true', 'false'] })
    expect(formFieldFor('mode', { kind: 'scalar', type: 'string', enum: ['A'] }, true, 'm'))
      .toMatchObject({ kind: 'select', options: ['', 'A'], optionLabels: { '': 'Choose…' } })
    expect(formFieldFor('n', { kind: 'scalar', type: 'integer' }, false, 'n')).toMatchObject({ kind: 'number' })
    expect(formFieldFor('cpu', { kind: 'scalar', type: 'quantity' }, false, 'c')).toMatchObject({ kind: 'text', placeholder: '500m, 1Gi' })
    expect(formFieldFor('t', { kind: 'scalar', type: 'string', secret: true }, false, 't')).toMatchObject({ kind: 'text', secret: true })
    expect(formFieldFor('m', { kind: 'map', valueType: 'string', description: 'd' }, false, 'm')).toMatchObject({ kind: 'keyValue', hint: 'd' })
    expect(formFieldFor('l', { kind: 'list', itemType: 'string' }, false, 'l')).toMatchObject({ kind: 'stringList' })
  })
})
