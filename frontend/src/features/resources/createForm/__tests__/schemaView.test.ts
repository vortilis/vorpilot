/**
 * schemaView.test.ts — a form drawn from a schema over the form's object: the
 * initial object, what is on screen, adding and removing fields (partly owned
 * objects included), the pruned object (required {} / [] / placeholders kept,
 * list elements kept, typed values), the required checks, where a server
 * error goes, password masking, and anchoring deep in the object.
 */
import { describe, it, expect } from 'vitest'
import { propertyNode, rootNode, type JsonSchema, type ObjectNode, type SchemaSource } from '../schemaModel'
import {
  addProperty, addableOf, freeRequiredPaths, initialObject, isOwnedPath, nodeAt, pathsOnScreen, removeProperty, requiredErrors,
  rowsOf, schemaKeep, secretPaths,
} from '../schemaView'
import { addElement, createDoc, removeElement, writeRows, writeText, nextRowId, type FormDoc } from '../formDoc'
import { maskPaths, MASK, pruneObject } from '../objectBuild'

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
      security: {
        type: 'object',
        properties: { runAsUser: { type: 'integer' }, privileged: { type: 'boolean' }, required: { type: 'boolean' } },
        required: ['required'],
      },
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

function setup(): { root: ObjectNode; spec: ObjectNode; doc: FormDoc } {
  const root = rootNode(source)
  if (!root) throw new Error('no root')
  const doc = createDoc(initialObject(source, root, ['spec']))
  return { root, spec: propertyNode(source, root, 'spec') as ObjectNode, doc }
}

const build = (root: ObjectNode, doc: FormDoc) => pruneObject(doc.object, schemaKeep(source, root))
const names = (root: ObjectNode, doc: FormDoc, path: (string | number)[], node: ObjectNode, owned?: Parameters<typeof rowsOf>[4]) =>
  rowsOf(source, node, doc, path, owned).map(row => row.name)

describe('initial object', () => {
  it('holds required fields down the tree, spec always, placeholders for free ones', () => {
    const { doc } = setup()
    expect(doc.object).toEqual({ spec: { selector: {}, template: {}, extra: {} } })
  })

  it('a required boolean starts false; an added enum takes its default; an added boolean is unset', () => {
    const { spec, doc } = setup()
    addProperty(source, spec, doc, ['spec'], 'mode')
    addProperty(source, spec, doc, ['spec'], 'paused')
    expect((doc.object.spec as Record<string, unknown>).mode).toBe('Fast')
    expect('paused' in (doc.object.spec as Record<string, unknown>)).toBe(false)
    const required: SchemaSource = {
      schema: { type: 'object', properties: { spec: { type: 'object', required: ['on'], properties: { on: { type: 'boolean' } } } } },
      definitions: {},
    }
    expect(initialObject(required, rootNode(required)!, ['spec'])).toEqual({ spec: { on: false } })
  })
})

describe('on screen', () => {
  it('shows required and added fields; free ones are not offered', () => {
    const { root, spec, doc } = setup()
    expect(names(root, doc, ['spec'], spec)).toEqual(['selector', 'template', 'extra'])
    expect(addableOf(source, spec, doc, ['spec'])).toEqual(['replicas', 'paused', 'ratio', 'weights', 'ports', 'token', 'port', 'mode', 'security'])
    addProperty(source, spec, doc, ['spec'], 'replicas')
    expect(names(root, doc, ['spec'], spec)).toEqual(['replicas', 'selector', 'template', 'extra'])
    removeProperty(doc, ['spec', 'replicas'])
    expect(names(root, doc, ['spec'], spec)).toEqual(['selector', 'template', 'extra'])
  })

  it('hides fully owned properties and shows a partly owned object only with keys of its own', () => {
    const { root, spec, doc } = setup()
    const owned = { replicas: true, security: { runAsUser: true } } as const
    writeText(doc, ['spec', 'security', 'runAsUser'], 'integer', '1000')
    expect(names(root, doc, ['spec'], spec, owned)).not.toContain('security')
    expect(addableOf(source, spec, doc, ['spec'], owned)).not.toContain('replicas')
    expect(addableOf(source, spec, doc, ['spec'], owned)).toContain('security')
    writeText(doc, ['spec', 'security', 'privileged'], 'boolean', 'true')
    expect(names(root, doc, ['spec'], spec, owned)).toContain('security')
    const security = propertyNode(source, spec, 'security') as ObjectNode
    expect(rowsOf(source, security, doc, ['spec', 'security'], owned.security).map(r => r.name)).toEqual(['privileged', 'required'])
  })

  it('removing a partly owned object keeps what its owners set', () => {
    const { doc } = setup()
    writeText(doc, ['spec', 'security', 'runAsUser'], 'integer', '1000')
    writeText(doc, ['spec', 'security', 'privileged'], 'boolean', 'true')
    removeProperty(doc, ['spec', 'security'], { runAsUser: true })
    expect((doc.object.spec as Record<string, unknown>).security).toEqual({ runAsUser: 1000 })
    removeProperty(doc, ['spec', 'security'], { privileged: true })
    expect('security' in (doc.object.spec as Record<string, unknown>)).toBe(false)
  })
})

describe('building', () => {
  it('keeps required {} and placeholders, drops empty optional objects', () => {
    const { root, spec, doc } = setup()
    addProperty(source, spec, doc, ['spec'], 'weights')
    expect(build(root, doc)).toEqual({ spec: { selector: {}, template: {}, extra: {} } })
  })

  it('types values and keeps each list element the user added', () => {
    const { root, spec, doc } = setup()
    writeText(doc, ['spec', 'replicas'], 'integer', ' 3 ')
    writeText(doc, ['spec', 'ratio'], 'number', '0.5')
    writeText(doc, ['spec', 'port'], 'intOrString', '8080')
    writeRows(doc, ['spec', 'weights'], [{ id: nextRowId(), key: 'a', value: '2' }], { valueType: 'integer' })
    const template = propertyNode(source, spec, 'template') as ObjectNode
    addProperty(source, template, doc, ['spec', 'template'], 'spec')
    addElement(doc, ['spec', 'template', 'spec', 'containers'], {})
    const built = build(root, doc).spec as Record<string, unknown>
    expect(built).toMatchObject({ replicas: 3, ratio: 0.5, port: 8080, weights: { a: 2 } })
    expect(built.template).toEqual({ spec: { containers: [{}] } })
  })

  it('keeps a required list emptied by removal', () => {
    const { root, spec, doc } = setup()
    const template = propertyNode(source, spec, 'template') as ObjectNode
    addProperty(source, template, doc, ['spec', 'template'], 'spec')
    addElement(doc, ['spec', 'template', 'spec', 'containers'], {})
    removeElement(doc, ['spec', 'template', 'spec', 'containers'], 0, { keepEmpty: true })
    expect((build(root, doc).spec as Record<string, unknown>).template).toEqual({ spec: { containers: [] } })
  })

  it('masks passwords in the preview', () => {
    const { root, doc } = setup()
    writeText(doc, ['spec', 'token'], 'string', 'secret')
    const built = build(root, doc)
    maskPaths(built, secretPaths(source, root, doc, []))
    expect((built.spec as Record<string, unknown>).token).toBe(MASK)
  })
})

describe('checks and errors', () => {
  it('reports required scalars on screen that have no value', () => {
    const { root, spec, doc } = setup()
    const template = propertyNode(source, spec, 'template') as ObjectNode
    addProperty(source, template, doc, ['spec', 'template'], 'spec')
    addElement(doc, ['spec', 'template', 'spec', 'containers'], {})
    expect(requiredErrors(source, root, doc, [])).toEqual({ 'spec.template.spec.containers[0].name': 'Required' })
  })

  it('lists the fields on screen, list elements included, and the free required ones', () => {
    const { root, spec, doc } = setup()
    const template = propertyNode(source, spec, 'template') as ObjectNode
    addProperty(source, template, doc, ['spec', 'template'], 'spec')
    addElement(doc, ['spec', 'template', 'spec', 'containers'], { name: 'a' })
    expect(pathsOnScreen(source, root, doc, [])).toEqual(expect.arrayContaining([
      'spec', 'spec.selector', 'spec.template', 'spec.template.spec', 'spec.template.spec.containers',
      'spec.template.spec.containers[0]', 'spec.template.spec.containers[0].name', 'spec.extra',
    ]))
    expect(freeRequiredPaths(source, root, doc, [])).toEqual(['spec.extra'])
  })
})

describe('isOwnedPath', () => {
  it('tells a hand-made section’s path from an Other-fields one under the same anchor', () => {
    const owned = { image: true, resources: { limits: true } } as const
    expect(isOwnedPath(owned, ['image'])).toBe(true)
    expect(isOwnedPath(owned, ['resources', 'limits', 'cpu'])).toBe(true)
    expect(isOwnedPath(owned, ['resources', 'claims', 0])).toBe(false)
    expect(isOwnedPath(owned, ['resizePolicy', 0, 'resourceName'])).toBe(false)
    expect(isOwnedPath(undefined, ['x'])).toBe(false)
  })
})

describe('anchoring', () => {
  it('finds a node deep in the object, re-based to depth 0', () => {
    const { root } = setup()
    const node = nodeAt(source, root, ['spec', 'template', 'spec', 'containers', 0])
    expect(node?.kind).toBe('object')
    expect(node && node.kind === 'object' ? [node.depth, node.properties] : null).toEqual([0, ['name', 'image', 'privileged']])
    expect(nodeAt(source, root, ['spec', 'nope'])).toBeNull()
  })
})
