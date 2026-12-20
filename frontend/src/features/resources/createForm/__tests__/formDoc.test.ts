/**
 * formDoc.test.ts — the form state: drafts, map rows, list elements that move,
 * errors that follow edits.
 */
import { describe, expect, it } from 'vitest'
import {
  addElement, createDoc, invalidInputs, moveElement, nextRowId, overlayInvalidDrafts, readPairs, readRows, readText, writePairs,
  removeElement, removeField, showField, isShown, writeItems, writeRows, writeText, writeValue, type Row,
} from '../formDoc'
import { cloneObject } from '../objectBuild'

const CONTAINERS = ['spec', 'containers']

describe('formDoc scalars', () => {
  it('puts a valid value into the object and keeps the typed text', () => {
    const doc = createDoc({})
    writeText(doc, ['spec', 'replicas'], 'integer', '03')
    expect(doc.object).toEqual({ spec: { replicas: 3 } })
    expect(readText(doc, ['spec', 'replicas'], 'integer')).toBe('03')
  })

  it('keeps invalid text out of the object and reports it', () => {
    const doc = createDoc({ spec: { replicas: 2 } })
    writeText(doc, ['spec', 'replicas'], 'integer', '3x')
    expect(doc.object).toEqual({ spec: {} })
    expect(invalidInputs(doc)).toEqual([{ path: ['spec', 'replicas'], error: 'Must be a whole number' }])
  })

  it('removes the value when the text is cleared', () => {
    const doc = createDoc({ spec: { workingDir: '/app' } })
    writeText(doc, ['spec', 'workingDir'], 'string', '')
    expect(doc.object).toEqual({ spec: {} })
  })

  it('shows what the object holds while there is no draft', () => {
    const doc = createDoc({ spec: { mode: 420 } })
    expect(readText(doc, ['spec', 'mode'], 'octal')).toBe('0644')
  })

  it('drops the draft when a value is set by a choice', () => {
    const doc = createDoc({})
    writeText(doc, ['a'], 'integer', 'x')
    writeValue(doc, ['a'], 5)
    expect(invalidInputs(doc)).toEqual([])
    expect(readText(doc, ['a'], 'integer')).toBe('5')
  })

  it('clears the errors on the edited path and above it', () => {
    const doc = createDoc({})
    doc.errors = { spec: 'Required value', 'spec.replicas': 'bad', 'spec.selector': 'missing' }
    writeText(doc, ['spec', 'replicas'], 'integer', '1')
    expect(doc.errors).toEqual({ 'spec.selector': 'missing' })
  })
})

describe('formDoc maps', () => {
  const row = (key: string, value: string): Row => ({ id: nextRowId(), key, value })

  it('keeps rows in order with an empty one being typed', () => {
    const doc = createDoc({})
    const rows = [row('b', '1'), row('', ''), row('a', '2')]
    writeRows(doc, ['metadata', 'labels'], rows)
    expect(doc.object).toEqual({ metadata: { labels: { b: '1', a: '2' } } })
    expect(readRows(doc, ['metadata', 'labels'])).toBe(rows)
    expect(invalidInputs(doc)).toEqual([])
  })

  it('reports duplicate keys and keeps the first', () => {
    const doc = createDoc({})
    writeRows(doc, ['labels'], [row('a', '1'), row('a', '2')])
    expect(doc.object).toEqual({ labels: { a: '1' } })
    expect(invalidInputs(doc)[0].error).toBe('Keys must be unique')
  })

  it('reports a value without a key', () => {
    const doc = createDoc({})
    writeRows(doc, ['labels'], [row('', 'orphan')])
    expect(doc.object).toEqual({})
    expect(invalidInputs(doc)[0].error).toBe('Every value needs a key')
  })

  it('checks typed values of a map', () => {
    const doc = createDoc({})
    writeRows(doc, ['limits'], [row('cpu', '1'), row('pods', 'x')], { valueType: 'integer' })
    expect(doc.object).toEqual({ limits: { cpu: 1 } })
    expect(invalidInputs(doc)[0].error).toBe('pods: must be a whole number')
  })

  it('reads rows from the object before the first edit', () => {
    const doc = createDoc({ labels: { app: 'web', tier: '' } })
    expect(readRows(doc, ['labels']).map(r => [r.key, r.value])).toEqual([['app', 'web'], ['tier', '']])
  })
})

describe('formDoc pairs', () => {
  it('writes rows as a list of name/value objects, repeats allowed', () => {
    const doc = createDoc({})
    const rows = [{ id: nextRowId(), key: 'X-A', value: '1' }, { id: nextRowId(), key: 'X-A', value: '2' }, { id: nextRowId(), key: '', value: '' }]
    writePairs(doc, ['headers'], rows)
    expect(doc.object).toEqual({ headers: [{ name: 'X-A', value: '1' }, { name: 'X-A', value: '2' }] })
    expect(readPairs(doc, ['headers'])).toBe(rows)
    writePairs(doc, ['headers'], [{ id: nextRowId(), key: '', value: 'orphan' }])
    expect(doc.object).toEqual({})
    expect(invalidInputs(doc)[0].error).toBe('Every value needs a name')
  })

  it('reads pairs from the object before the first edit', () => {
    const doc = createDoc({ headers: [{ name: 'A', value: 'b' }] })
    expect(readPairs(doc, ['headers']).map(r => [r.key, r.value])).toEqual([['A', 'b']])
  })
})

describe('formDoc lists', () => {
  it('writes the valid items and reports the others', () => {
    const doc = createDoc({})
    writeItems(doc, ['groups'], ['1', '', 'x'], 'integer')
    expect(doc.object).toEqual({ groups: [1] })
    expect(invalidInputs(doc)[0].error).toBe('x: must be a whole number')
  })
})

describe('formDoc structure', () => {
  it('keeps the drafts of the other elements when one is removed', () => {
    const doc = createDoc({})
    addElement(doc, CONTAINERS, { name: 'a' })
    addElement(doc, CONTAINERS, { name: 'b' })
    writeText(doc, [...CONTAINERS, 1, 'workingDir'], 'string', 'typed')
    doc.errors = { 'spec.containers[1].image': 'Required value' }
    removeElement(doc, CONTAINERS, 0)
    expect(readText(doc, [...CONTAINERS, 0, 'workingDir'], 'string')).toBe('typed')
    expect(doc.errors).toEqual({})
  })

  it('removes an emptied list', () => {
    const doc = createDoc({})
    addElement(doc, CONTAINERS, { name: 'a' })
    removeElement(doc, CONTAINERS, 0)
    expect(doc.object).toEqual({ spec: {} })
  })

  it('moves an element with its drafts', () => {
    const doc = createDoc({})
    addElement(doc, CONTAINERS, { name: 'main' })
    addElement(doc, CONTAINERS, { name: 'setup' })
    writeText(doc, [...CONTAINERS, 1, 'image'], 'string', 'busy box')
    writeText(doc, [...CONTAINERS, 1, 'x'], 'integer', 'bad')
    const to = moveElement(doc, CONTAINERS, 1, ['spec', 'initContainers'])
    expect(to).toBe(0)
    expect(doc.object).toEqual({ spec: { containers: [{ name: 'main' }], initContainers: [{ name: 'setup', image: 'busy box' }] } })
    expect(invalidInputs(doc)).toEqual([{ path: ['spec', 'initContainers', 0, 'x'], error: 'Must be a whole number' }])
  })

  it('drops the drafts and marks of a removed field', () => {
    const doc = createDoc({ spec: { securityContext: {} } })
    showField(doc, ['spec', 'securityContext', 'runAsUser'])
    writeText(doc, ['spec', 'securityContext', 'runAsGroup'], 'integer', 'x')
    removeField(doc, ['spec', 'securityContext'])
    expect(isShown(doc, ['spec', 'securityContext', 'runAsUser'])).toBe(false)
    expect(invalidInputs(doc)).toEqual([])
    expect(doc.object).toEqual({ spec: {} })
  })

  it('writes invalid text into a copy for Open in YAML', () => {
    const doc = createDoc({ spec: {} })
    writeText(doc, ['spec', 'replicas'], 'integer', '3x')
    writeItems(doc, ['spec', 'groups'], ['1', 'x'], 'integer')
    const copy = cloneObject(doc.object)
    overlayInvalidDrafts(doc, copy)
    expect(copy).toEqual({ spec: { replicas: '3x', groups: ['1', 'x'] } })
    expect(doc.object).toEqual({ spec: { groups: [1] } })
  })
})
