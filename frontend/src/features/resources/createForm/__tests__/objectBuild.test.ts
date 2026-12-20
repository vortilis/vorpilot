/**
 * objectBuild.test.ts — what the pruned object keeps and leaves out, and masking.
 */
import { describe, expect, it } from 'vitest'
import { MASK, maskPaths, pruneObject } from '../objectBuild'

const never = () => false

describe('pruneObject', () => {
  it('drops null, undefined and objects emptied by pruning', () => {
    const out = pruneObject({ spec: { a: null, b: undefined, resources: { limits: {} } }, kind: 'Pod' }, never)
    expect(out).toEqual({ kind: 'Pod' })
  })

  it('keeps 0, false and empty strings', () => {
    const out = pruneObject({
      spec: { backoffLimit: 0, suspend: false, storageClassName: '' },
      metadata: { labels: { tier: '' }, annotations: { note: '' } },
    }, never)
    expect(out).toEqual({
      spec: { backoffLimit: 0, suspend: false, storageClassName: '' },
      metadata: { labels: { tier: '' }, annotations: { note: '' } },
    })
  })

  it('keeps every list element, even an empty one', () => {
    const out = pruneObject({ items: [{}, { a: {} }] }, never)
    expect(out).toEqual({ items: [{}, {}] })
  })

  it('keeps the empty objects and lists keep() names', () => {
    const keep = (path: readonly (string | number)[]) => path[path.length - 1] === 'emptyDir' || path[path.length - 1] === 'ingress'
    const out = pruneObject({ volumes: [{ name: 'tmp', emptyDir: {} }], ingress: [], other: [] }, keep)
    expect(out).toEqual({ volumes: [{ name: 'tmp', emptyDir: {} }], ingress: [] })
  })

  it('does not change the source object', () => {
    const source = { a: { b: {} } }
    pruneObject(source, never)
    expect(source).toEqual({ a: { b: {} } })
  })
})

describe('maskPaths', () => {
  it('masks a scalar and every value of a map', () => {
    const object = { stringData: { user: 'u', pass: 'p' }, spec: { token: 't' } }
    maskPaths(object, [['stringData'], ['spec', 'token'], ['missing']])
    expect(object).toEqual({ stringData: { user: MASK, pass: MASK }, spec: { token: MASK } })
  })
})
