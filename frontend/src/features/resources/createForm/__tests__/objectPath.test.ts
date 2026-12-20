/**
 * objectPath.test.ts — paths as segments and as the server's field-path text.
 */
import { describe, expect, it } from 'vitest'
import {
  deleteAt, fieldPathCovers, getAt, isPathPrefix, parseFieldPath, setAt, toFieldPath,
} from '../objectPath'

describe('objectPath', () => {
  it('reads, writes and creates what is missing on the way', () => {
    const root: Record<string, unknown> = {}
    setAt(root, ['spec', 'containers', 0, 'image'], 'nginx')
    expect(root).toEqual({ spec: { containers: [{ image: 'nginx' }] } })
    expect(getAt(root, ['spec', 'containers', 0, 'image'])).toBe('nginx')
    expect(getAt(root, ['spec', 'missing', 'x'])).toBeUndefined()
  })

  it('keeps a map key with dots and slashes as one segment', () => {
    const root: Record<string, unknown> = {}
    setAt(root, ['metadata', 'labels', 'app.kubernetes.io/name'], 'web')
    expect(root).toEqual({ metadata: { labels: { 'app.kubernetes.io/name': 'web' } } })
  })

  it('deletes a property and splices a list element', () => {
    const root = { a: { b: 1, c: 2 }, list: ['x', 'y', 'z'] }
    deleteAt(root, ['a', 'b'])
    deleteAt(root, ['list', 1])
    deleteAt(root, ['nope', 'deeper'])
    expect(root).toEqual({ a: { c: 2 }, list: ['x', 'z'] })
  })

  it('turns segments into field-path text and back', () => {
    const path = ['spec', 'template', 'spec', 'containers', 1, 'ports', 0, 'containerPort']
    expect(toFieldPath(path)).toBe('spec.template.spec.containers[1].ports[0].containerPort')
    expect(parseFieldPath(toFieldPath(path))).toEqual(path)
  })

  it('reads a leading dot and a map key in brackets', () => {
    expect(parseFieldPath('.spec.replicas')).toEqual(['spec', 'replicas'])
    expect(parseFieldPath('metadata.labels[app.kubernetes.io/name]')).toEqual(['metadata', 'labels', 'app.kubernetes.io/name'])
    expect(parseFieldPath('spec.containers[0]')).toEqual(['spec', 'containers', 0])
  })

  it('compares prefixes as segments and as text', () => {
    expect(isPathPrefix(['spec'], ['spec', 'replicas'])).toBe(true)
    expect(isPathPrefix(['spec', 'r'], ['spec', 'replicas'])).toBe(false)
    expect(fieldPathCovers('spec.containers', 'spec.containers[0].image')).toBe(true)
    expect(fieldPathCovers('metadata.labels', 'metadata.labels[app]')).toBe(true)
    expect(fieldPathCovers('spec.container', 'spec.containers')).toBe(false)
  })
})
