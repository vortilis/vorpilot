/**
 * labelSelectors.test.ts — the label selector rules shared by the
 * NetworkPolicy and PodDisruptionBudget pages: key and value checks, the
 * errors by field path, the labelSelector text of a list call (an empty value,
 * a prefixed key, every operator), selectorMatches as the API server reads a
 * selector (nil, empty, conditions, refused ones), the same-selector compare,
 * the one namespace named by name, and a derived name cut to fit.
 */
import { describe, it, expect } from 'vitest'
import {
  isEmptySelector, labelKeyError, labelValueError, namedNamespace, sameSelector, selectorErrors, selectorMatches,
  selectorString,
} from '../labelSelectors'
import { derivedName } from '../objectNames'

describe('label keys and values', () => {
  it('takes a name and a prefixed name', () => {
    expect(labelKeyError('app')).toBeNull()
    expect(labelKeyError('app.kubernetes.io/name')).toBeNull()
    expect(labelKeyError('My_App.v1')).toBeNull()
  })

  it('refuses what the server refuses in a key', () => {
    expect(labelKeyError('')).toBe('Required')
    expect(labelKeyError('a/b/c')).toMatch(/one "\/"/)
    expect(labelKeyError('/app')).toMatch(/prefix/)
    expect(labelKeyError('example.com/')).toMatch(/name after/)
    expect(labelKeyError('Example.com/app')).toMatch(/^Prefix:/)
    expect(labelKeyError('-app')).toMatch(/starts and ends/)
    expect(labelKeyError('a'.repeat(64))).toMatch(/63/)
  })

  it('takes an empty value and refuses a bad one', () => {
    expect(labelValueError('')).toBeNull()
    expect(labelValueError('v1.2_3')).toBeNull()
    expect(labelValueError('has space')).toMatch(/starts and ends/)
    expect(labelValueError('a'.repeat(64))).toBe('At most 63 characters')
  })
})

describe('selectorErrors', () => {
  it('puts a label error on matchLabels with the key named', () => {
    expect(selectorErrors({ matchLabels: { 'bad key': 'x' } }, 'spec.podSelector'))
      .toEqual({ 'spec.podSelector.matchLabels': expect.stringMatching(/^bad key: /) })
    expect(selectorErrors({ matchLabels: { app: 'a b' } }, 'spec.selector'))
      .toEqual({ 'spec.selector.matchLabels': expect.stringMatching(/^app: /) })
  })

  it('puts a condition error on its key, operator or values', () => {
    const errors = selectorErrors({
      matchExpressions: [
        { operator: 'In', values: ['a'] },
        { key: 'tier', operator: 'In' },
        { key: 'tier', operator: 'Exists', values: ['x'] },
        { key: 'tier', operator: 'Gt', values: ['1'] },
        { key: 'tier', operator: 'NotIn', values: ['ok', 'not ok'] },
      ],
    }, 's')
    expect(errors).toEqual({
      's.matchExpressions[0].key': 'Required',
      's.matchExpressions[1].values': 'Required for In and NotIn',
      's.matchExpressions[2].values': 'Exists takes no values',
      's.matchExpressions[3].operator': 'Must be one of: In, NotIn, Exists, DoesNotExist',
      's.matchExpressions[4].values': expect.stringMatching(/^not ok: /),
    })
  })

  it('has nothing to say about an empty or absent selector', () => {
    expect(selectorErrors({}, 's')).toEqual({})
    expect(selectorErrors(undefined, 's')).toEqual({})
    expect(isEmptySelector({})).toBe(true)
    expect(isEmptySelector({ matchLabels: {}, matchExpressions: [] })).toBe(true)
    expect(isEmptySelector({ matchLabels: { app: 'web' } })).toBe(false)
  })
})

describe('selectorString', () => {
  it('writes labels, an empty value and a prefixed key', () => {
    expect(selectorString({ matchLabels: { app: 'web', 'example.com/flag': '' } })).toBe('app=web,example.com/flag=')
  })

  it('writes every operator', () => {
    expect(selectorString({
      matchExpressions: [
        { key: 'tier', operator: 'In', values: ['a', 'b'] },
        { key: 'env', operator: 'NotIn', values: ['dev'] },
        { key: 'canary', operator: 'Exists' },
        { key: 'legacy', operator: 'DoesNotExist' },
      ],
    })).toBe('tier in (a,b),env notin (dev),canary,!legacy')
  })

  it('is empty for an empty selector and null for one the server would refuse', () => {
    expect(selectorString({})).toBe('')
    expect(selectorString({ matchExpressions: [{ key: 'tier', operator: 'In' }] })).toBeNull()
    expect(selectorString(undefined)).toBeNull()
  })
})

describe('selectorMatches', () => {
  const pod = { app: 'web', tier: 'front' }

  it('reads nil as none and empty as all', () => {
    expect(selectorMatches(undefined, pod)).toBe(false)
    expect(selectorMatches(null, pod)).toBe(false)
    expect(selectorMatches({}, pod)).toBe(true)
    expect(selectorMatches({ matchLabels: {}, matchExpressions: [] }, pod)).toBe(true)
  })

  it('needs every label and every condition', () => {
    expect(selectorMatches({ matchLabels: { app: 'web' } }, pod)).toBe(true)
    expect(selectorMatches({ matchLabels: { app: 'web', tier: 'back' } }, pod)).toBe(false)
    expect(selectorMatches({ matchExpressions: [{ key: 'tier', operator: 'In', values: ['front', 'back'] }] }, pod)).toBe(true)
    expect(selectorMatches({ matchExpressions: [{ key: 'canary', operator: 'DoesNotExist' }] }, pod)).toBe(true)
    expect(selectorMatches({ matchExpressions: [{ key: 'canary', operator: 'Exists' }] }, pod)).toBe(false)
  })

  it('needs the key of an empty label value, and NotIn takes a pod without the key', () => {
    expect(selectorMatches({ matchLabels: { flag: '' } }, pod)).toBe(false)
    expect(selectorMatches({ matchLabels: { flag: '' } }, { flag: '' })).toBe(true)
    expect(selectorMatches({ matchExpressions: [{ key: 'env', operator: 'NotIn', values: ['dev'] }] }, pod)).toBe(true)
  })

  it('selects nothing with a selector the server would refuse', () => {
    expect(selectorMatches({ matchExpressions: [{ key: 'tier', operator: 'Gt', values: ['1'] }] }, pod)).toBe(false)
    expect(selectorMatches({ matchExpressions: [{ key: 'tier', operator: 'In' }] }, pod)).toBe(false)
  })
})

describe('sameSelector and namedNamespace', () => {
  it('compares labels in any order, conditions in order', () => {
    expect(sameSelector({ matchLabels: { a: '1', b: '2' } }, { matchLabels: { b: '2', a: '1' } })).toBe(true)
    expect(sameSelector({ matchLabels: { a: '1' } }, { matchLabels: { a: '2' } })).toBe(false)
    expect(sameSelector({}, { matchLabels: {} })).toBe(true)
  })

  it('finds the one namespace a selector names by name', () => {
    expect(namedNamespace({ matchLabels: { 'kubernetes.io/metadata.name': 'shop' } })).toBe('shop')
    expect(namedNamespace({ matchExpressions: [{ key: 'kubernetes.io/metadata.name', operator: 'In', values: ['shop'] }] })).toBe('shop')
    expect(namedNamespace({ matchExpressions: [{ key: 'kubernetes.io/metadata.name', operator: 'In', values: ['a', 'b'] }] })).toBeNull()
    expect(namedNamespace({ matchLabels: { 'kubernetes.io/metadata.name': 'shop', team: 'x' } })).toBeNull()
    expect(namedNamespace({ matchLabels: { team: 'x' } })).toBeNull()
    expect(namedNamespace({})).toBeNull()
  })
})

describe('derivedName', () => {
  it('adds the suffix, cut to 253 without a trailing "-" or "."', () => {
    expect(derivedName('web', 'policy')).toBe('web-policy')
    const long = derivedName(`${'a'.repeat(244)}-.bbbb`, 'policy')
    expect(long.length).toBeLessThanOrEqual(253)
    expect(long).toBe(`${'a'.repeat(244)}-policy`)
  })
})
