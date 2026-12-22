/**
 * quotaKinds.test.ts — the ResourceQuota page's rules: count/ keys (core
 * without a group); rows written into spec.hard beside the section keys;
 * the scope pairs and the PriorityClass selector; the checks — whole
 * counters (count/* too, requests.* extended not), no negatives, a scope
 * only with what it counts (count/pods and an extended resource allowed,
 * other count/* and per-class keys never counted), at least one resource,
 * a priority class picked; server causes in brackets; LimitRange defaults
 * that pods without requests or limits need.
 */
import { describe, it, expect } from 'vitest'
import { reactive } from 'vue'
import { createDoc, type FormDoc } from '../formDoc'
import {
  countKey, hardWithRows, initialQuota, isIntegerKey, limitRangeDefaults, missingDefaults, pairChoice, priorityChoice,
  quotaCauseAlias, quotaChecks, scopeConflict, scopesWithPair, selectorWithPriority, type QuotaRow,
} from '../quotaKinds'

const newDoc = (spec: Record<string, unknown> = {}): FormDoc => {
  const object = initialQuota('team-a')
  object.spec = spec
  return reactive(createDoc(object)) as FormDoc
}

describe('quotaKinds', () => {
  it('names count/ keys with the group, core without', () => {
    expect(countKey({ group: 'apps', name: 'deployments' })).toBe('count/deployments.apps')
    expect(countKey({ group: '', name: 'secrets' })).toBe('count/secrets')
  })

  it('writes complete rows beside the section keys, and drops keys of rows gone', () => {
    const rows: QuotaRow[] = [
      { id: 1, kind: 'count', target: 'count/deployments.apps', value: '10' },
      { id: 2, kind: 'class', className: 'fast', resource: 'requests.storage', value: '100Gi' },
      { id: 3, kind: 'other', key: 'requests.nvidia.com/gpu', value: '' },
      { id: 4, kind: 'other', key: 'x', value: 'abc' },
    ]
    expect(hardWithRows({ 'requests.cpu': '4', 'count/old': '1' }, rows)).toEqual({
      'requests.cpu': '4',
      'count/deployments.apps': '10',
      'fast.storageclass.storage.k8s.io/requests.storage': '100Gi',
    })
  })

  it('sets one scope pair without touching the other, and the PriorityClass selector', () => {
    const object = initialQuota('a')
    object.spec = { scopes: ['BestEffort'] }
    expect(pairChoice(object, 'bestEffort')).toBe('BestEffort')
    expect(scopesWithPair(object, 'terminating', 'NotTerminating')).toEqual(['BestEffort', 'NotTerminating'])
    expect(scopesWithPair(object, 'bestEffort', 'any')).toBeUndefined()
    object.spec = { scopeSelector: selectorWithPriority(object, 'In') }
    expect(priorityChoice(object)).toBe('In')
    expect(selectorWithPriority(object, 'any')).toBeUndefined()
  })

  it('knows the counters as the API does', () => {
    for (const key of ['pods', 'services.nodeports', 'count/deployments.apps', 'count/pods', 'example.com/widgets']) {
      expect(isIntegerKey(key)).toBe(true)
    }
    for (const key of ['requests.cpu', 'requests.nvidia.com/gpu', 'requests.storage']) expect(isIntegerKey(key)).toBe(false)
  })

  it('allows a scope only with what it counts', () => {
    expect(scopeConflict('requests.cpu', ['BestEffort'])).toBe('Not counted with the scope BestEffort')
    expect(scopeConflict('requests.cpu', ['NotBestEffort', 'Terminating'])).toBeNull()
    expect(scopeConflict('services', ['Terminating'])).toBe('Not counted with the scope Terminating')
    expect(scopeConflict('count/pods', ['BestEffort'])).toBeNull()
    expect(scopeConflict('requests.nvidia.com/gpu', ['PriorityClass'])).toBeNull()
    expect(scopeConflict('count/deployments.apps', ['PriorityClass'])).toBe('Never counted with a scope')
    expect(scopeConflict('fast.storageclass.storage.k8s.io/requests.storage', ['NotTerminating'])).toBe('Never counted with a scope')
    expect(scopeConflict('services', [])).toBeNull()
  })

  it('checks values, the rows, at least one resource and a picked priority class', () => {
    expect(quotaChecks(newDoc(), [])).toEqual({ 'spec.hard': 'Set at least one resource' })
    const doc = newDoc({ hard: { pods: '1.5', 'requests.cpu': '-1' } })
    expect(quotaChecks(doc, [{ id: 7, kind: 'count', target: '', value: '3' }])).toEqual({
      'quotaRow.7': 'Pick a kind',
      'spec.hard.pods': 'Must be a whole number',
      'spec.hard.requests.cpu': 'Must not be negative',
    })
    const scoped = newDoc({ hard: { pods: '10' }, scopeSelector: { matchExpressions: [{ scopeName: 'PriorityClass', operator: 'In', values: [] }] } })
    expect(quotaChecks(scoped, [])).toEqual({ 'spec.scopeSelector.matchExpressions[0].values': 'Pick at least one priority class' })
    const twice = newDoc({ hard: { services: '10' } })
    expect(quotaChecks(twice, [
      { id: 8, kind: 'other', key: 'pods', value: '2' },
      { id: 9, kind: 'other', key: 'count/x', value: '1' },
      { id: 10, kind: 'other', key: 'count/x', value: '2' },
    ])).toEqual({ 'quotaRow.8': 'pods has its own field', 'quotaRow.10': 'count/x is in another row' })
  })

  it('never lets a row write a section field’s key', () => {
    const rows: QuotaRow[] = [{ id: 1, kind: 'other', key: 'pods', value: '5' }]
    expect(hardWithRows({}, rows)).toEqual({})
    expect(hardWithRows({ pods: '3' }, rows)).toEqual({ pods: '3' })
  })

  it('reads the server cause of a hard key', () => {
    expect(quotaCauseAlias('spec.hard[count/deployments.apps]')).toBe('spec.hard.count/deployments.apps')
    expect(quotaCauseAlias('spec.scopes')).toBe('spec.scopes')
  })

  it('says which pods are refused for lack of a LimitRange default, and nothing when the list is unread', () => {
    const lr = limitRangeDefaults({
      metadata: { name: 'defaults' }, spec: { limits: [{ type: 'Container', defaultRequest: { cpu: '100m' }, default: { memory: '1Gi' } }] },
    })!
    expect(lr).toEqual({ name: 'defaults', requests: ['cpu'], limits: ['memory'] })
    expect(missingDefaults(['requests.cpu', 'limits.memory'], [lr])).toEqual([])
    expect(missingDefaults(['cpu', 'limits.cpu', 'requests.memory'], [lr])).toEqual([
      'Pods with a container that sets no CPU limit will be refused: no LimitRange here gives a default limit.',
      'Pods with a container that sets neither a memory request nor a limit will be refused: no LimitRange here gives a default request.',
    ])
    expect(missingDefaults(['limits.memory'], [], true)).toEqual([
      'Pods this quota counts with a container that sets no memory limit will be refused: no LimitRange here gives a default limit.',
    ])
    expect(missingDefaults(['requests.cpu'], null)).toEqual([])
  })
})
