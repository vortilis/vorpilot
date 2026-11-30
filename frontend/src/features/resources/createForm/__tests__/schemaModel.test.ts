/**
 * schemaModel.test.ts — reading a kind's OpenAPI schema as form nodes
 * the node class of every schema shape, $ref with its own
 * keys on top, cycles and missing components, the depth limit, the root
 * (exclusions, when spec counts as required), nested ObjectMeta, singular names.
 */
import { describe, it, expect } from 'vitest'
import {
  classify, MAX_DEPTH, parseSchemaSource, propertyNode, rootNode, singular,
  type JsonSchema, type ObjectNode, type SchemaSource,
} from '../schemaModel'

const META = 'io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta'
const QUANTITY = 'io.k8s.apimachinery.pkg.api.resource.Quantity'

const definitions: Record<string, JsonSchema> = {
  [META]: {
    type: 'object',
    properties: { name: { type: 'string' }, labels: { type: 'object', additionalProperties: { type: 'string' } }, annotations: { type: 'object', additionalProperties: { type: 'string' } }, uid: { type: 'string' } },
  },
  [QUANTITY]: { oneOf: [{ type: 'string' }, { type: 'number' }], description: 'Quantity' },
  Self: { type: 'object', properties: { child: { $ref: '#/components/schemas/Self' }, size: { type: 'integer' } } },
}

const source = (schema: JsonSchema = {}): SchemaSource => ({ schema, definitions })
const node = (schema: JsonSchema) => classify(source(), schema, [], 1, false)

describe('parseSchemaSource', () => {
  it('parses the two JSON texts and refuses anything that is not an object', () => {
    expect(parseSchemaSource('{"type":"object"}', '{}')).toEqual({ schema: { type: 'object' }, definitions: {} })
    expect(parseSchemaSource('{"type":"object"}', '')).not.toBeNull()
    expect(parseSchemaSource('[]', '{}')).toBeNull()
    expect(parseSchemaSource('{', '{}')).toBeNull()
    expect(parseSchemaSource('{}', 'null')).toBeNull()
  })
})

describe('classify', () => {
  it.each([
    ['string', { type: 'string' }, { kind: 'scalar', type: 'string' }],
    ['enum', { type: 'string', enum: ['A', 'B'] }, { kind: 'scalar', type: 'string', enum: ['A', 'B'] }],
    ['integer with bounds', { type: 'integer', minimum: 0, maximum: 10 }, { kind: 'scalar', type: 'integer', min: 0, max: 10 }],
    ['number', { type: 'number' }, { kind: 'scalar', type: 'number' }],
    ['boolean', { type: 'boolean' }, { kind: 'scalar', type: 'boolean' }],
    ['int-or-string (built-in)', { type: 'string', format: 'int-or-string', oneOf: [{ type: 'integer' }, { type: 'string' }] }, { kind: 'scalar', type: 'intOrString' }],
    ['int-or-string (CRD)', { 'x-kubernetes-int-or-string': true, anyOf: [{ type: 'integer' }, { type: 'string' }] }, { kind: 'scalar', type: 'intOrString' }],
    ['Quantity by oneOf', { oneOf: [{ type: 'number' }, { type: 'string' }] }, { kind: 'scalar', type: 'quantity' }],
    ['Quantity by $ref', { $ref: `#/components/schemas/${QUANTITY}` }, { kind: 'scalar', type: 'quantity', description: 'Quantity' }],
    ['map of strings', { type: 'object', additionalProperties: { type: 'string' } }, { kind: 'map', valueType: 'string' }],
    ['map of Quantity', { type: 'object', additionalProperties: { $ref: `#/components/schemas/${QUANTITY}` } }, { kind: 'map', valueType: 'quantity' }],
    ['list of strings', { type: 'array', items: { type: 'string' } }, { kind: 'list', itemType: 'string' }],
    ['list of integers', { type: 'array', items: { type: 'integer' } }, { kind: 'list', itemType: 'integer' }],
  ])('%s', (_name, schema, expected) => {
    expect(node(schema)).toEqual(expected)
  })

  it.each([
    ['preserve-unknown-fields', { type: 'object', 'x-kubernetes-preserve-unknown-fields': true }, 'object'],
    ['embedded resource', { type: 'object', 'x-kubernetes-embedded-resource': true, properties: { a: { type: 'string' } } }, 'object'],
    ['no schema at all', {}, 'object'],
    ['map of objects', { type: 'object', additionalProperties: { type: 'object', properties: { a: { type: 'string' } } } }, 'object'],
    ['object without properties', { type: 'object' }, 'object'],
    ['oneOf of objects', { oneOf: [{ type: 'object' }, { type: 'string' }] }, 'object'],
    ['anyOf', { anyOf: [{ type: 'string' }, { type: 'boolean' }] }, 'object'],
    ['allOf of several', { allOf: [{ $ref: `#/components/schemas/${META}` }, { type: 'object' }] }, 'object'],
    ['list of free nodes', { type: 'array', items: { type: 'object', 'x-kubernetes-preserve-unknown-fields': true } }, 'array'],
    ['list without items', { type: 'array' }, 'array'],
    ['missing component', { $ref: '#/components/schemas/Gone' }, 'object'],
  ])('%s is free', (_name, schema, shape) => {
    expect(node(schema)).toMatchObject({ kind: 'free', shape })
  })

  it('takes scalar defaults only, ignoring empty ones, and marks passwords', () => {
    expect(node({ type: 'integer', default: 3 })).toMatchObject({ default: '3' })
    expect(node({ type: 'boolean', default: false })).toMatchObject({ default: 'false' })
    expect(node({ type: 'string', default: '' })).not.toHaveProperty('default')
    expect(node({ type: 'string', format: 'password' })).toMatchObject({ secret: true })
  })

  it('resolves $ref with the node own keys on top', () => {
    const result = node({ $ref: '#/components/schemas/Self', description: 'own' }) as ObjectNode
    expect(result).toMatchObject({ kind: 'object', description: 'own', properties: ['child', 'size'], refPath: ['Self'] })
  })

  it('leaves a component already on the path to YAML', () => {
    const self = node({ $ref: '#/components/schemas/Self' }) as ObjectNode
    expect(propertyNode(source(), self, 'child')).toMatchObject({ kind: 'free' })
    expect(propertyNode(source(), self, 'size')).toMatchObject({ kind: 'scalar', type: 'integer' })
  })

  it('a property name a field path cannot carry is free', () => {
    const parent = node({ type: 'object', properties: { 'a.b': { type: 'string' }, 'x[0]': { type: 'string' }, ok: { type: 'string' } } }) as ObjectNode
    expect(propertyNode(source(), parent, 'a.b').kind).toBe('free')
    expect(propertyNode(source(), parent, 'x[0]').kind).toBe('free')
    expect(propertyNode(source(), parent, 'ok').kind).toBe('scalar')
  })

  it(`objects deeper than ${MAX_DEPTH} levels are left to YAML`, () => {
    let schema: JsonSchema = { type: 'object', properties: { leaf: { type: 'string' } } }
    for (let i = 0; i < MAX_DEPTH + 2; i++) schema = { type: 'object', properties: { next: schema } }
    let current = classify(source(), schema, [], 0, false)
    let depth = 0
    while (current.kind === 'object') {
      current = propertyNode(source(), current, current.properties[0])
      depth++
    }
    expect(current.kind).toBe('free')
    expect(depth).toBe(MAX_DEPTH + 1)
  })
})

describe('nested ObjectMeta', () => {
  const template = {
    type: 'object',
    properties: {
      template: { type: 'object', properties: { metadata: { $ref: `#/components/schemas/${META}` } } },
      claims: { type: 'array', items: { type: 'object', properties: { metadata: { $ref: `#/components/schemas/${META}` } } } },
    },
  }

  it('offers labels and annotations; a list element may also set a name', () => {
    const spec = node(template) as ObjectNode
    const templateNode = propertyNode(source(), spec, 'template') as ObjectNode
    expect(propertyNode(source(), templateNode, 'metadata')).toMatchObject({ kind: 'object', properties: ['labels', 'annotations'] })
    const claims = propertyNode(source(), spec, 'claims')
    if (claims.kind !== 'array') throw new Error('claims must be a list of objects')
    expect(propertyNode(source(), claims.item, 'metadata')).toMatchObject({ properties: ['name', 'labels', 'annotations'] })
  })
})

describe('rootNode', () => {
  it('drops apiVersion, kind, metadata and status', () => {
    const root = rootNode(source({
      type: 'object', required: ['roleRef'],
      properties: {
        apiVersion: { type: 'string' }, kind: { type: 'string' }, metadata: { $ref: `#/components/schemas/${META}` },
        roleRef: { type: 'object', properties: { name: { type: 'string' } } }, subjects: { type: 'array', items: { type: 'object', properties: { name: { type: 'string' } } } },
        status: { type: 'object' },
      },
    }))
    expect(root).toMatchObject({ properties: ['roleRef', 'subjects'], required: ['roleRef'] })
  })

  it('spec with required fields of its own counts as required', () => {
    const root = rootNode(source({ type: 'object', properties: { spec: { type: 'object', required: ['selector'], properties: { selector: { type: 'string' } } } } }))
    expect(root?.required).toEqual(['spec'])
  })

  it('an optional spec without a schema stays optional', () => {
    const root = rootNode(source({ type: 'object', properties: { metadata: {}, spec: { type: 'object', 'x-kubernetes-preserve-unknown-fields': true } } }))
    expect(root).toMatchObject({ properties: ['spec'], required: [] })
  })

  it('nothing left to edit: no schema form', () => {
    expect(rootNode(source({ type: 'object', properties: { apiVersion: { type: 'string' }, metadata: {} } }))).toBeNull()
    expect(rootNode(source({ type: 'string' }))).toBeNull()
  })
})

describe('singular', () => {
  it.each([
    ['containers', 'container'], ['policies', 'policy'], ['addresses', 'address'], ['egress', 'egress'], ['data', 'data'],
    ['tls', 'tls'], ['hostAliases', 'hostAlias'], ['aliases', 'alias'], ['statuses', 'status'], ['series', 'series'],
    ['phases', 'phase'], ['volumeClaimTemplates', 'volumeClaimTemplate'],
  ])(
    '%s → %s', (plural, expected) => expect(singular(plural)).toBe(expected))
})
