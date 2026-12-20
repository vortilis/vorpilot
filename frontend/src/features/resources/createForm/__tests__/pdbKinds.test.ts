/**
 * pdbKinds.test.ts — the PodDisruptionBudget page's rules: the budget chosen
 * as read from the object or its shown mark, the other one going on a switch,
 * its value required and checked (a whole number ≥ 0, a percent up to 100%),
 * the controller's arithmetic (percents rounded up: 50%, 70%, 10% of 3; a
 * whole Min available against the pods), the example by replicas or by the
 * pods selected now, and the warnings: no eviction against the ready pods,
 * owners that cannot be scaled, pods without an owner.
 */
import { describe, it, expect } from 'vitest'
import { reactive } from 'vue'
import { createDoc, writeText, type FormDoc } from '../formDoc'
import { pruneObject } from '../objectBuild'
import {
  budgetExample, budgetKindOf, budgetValueError, budgetWarnings, desiredHealthy, initialPdb, pdbChecks, pdbKeep,
  setBudgetKind,
} from '../pdbKinds'
import type { SelectedPod } from '../../composables/useSelectedPods'

const newDoc = (): FormDoc => reactive(createDoc(initialPdb('team-a'))) as FormDoc
const pod = (ownerKind: string | null, ready = true): SelectedPod => ({ labels: { app: 'web' }, ownerKind, ready })
const three = [pod('ReplicaSet'), pod('ReplicaSet'), pod('ReplicaSet')]

describe('the budget', () => {
  it('is Min available until another is chosen; the chosen one is required', () => {
    const doc = newDoc()
    expect(budgetKindOf(doc)).toBe('minAvailable')
    expect(pdbChecks(doc)).toEqual({ 'spec.minAvailable': 'Required' })
    setBudgetKind(doc, 'maxUnavailable')
    expect(budgetKindOf(doc)).toBe('maxUnavailable')
    expect(pdbChecks(doc)).toEqual({ 'spec.maxUnavailable': 'Required' })
  })

  it('removes the other value on a switch', () => {
    const doc = newDoc()
    writeText(doc, ['spec', 'minAvailable'], 'intOrString', '2')
    setBudgetKind(doc, 'maxUnavailable')
    expect(doc.object.spec).toEqual({ selector: {} })
    writeText(doc, ['spec', 'maxUnavailable'], 'intOrString', '25%')
    expect(budgetKindOf(doc)).toBe('maxUnavailable')
    expect(pdbChecks(doc)).toEqual({})
  })

  it('checks a value: a whole number at least 0, or a percent up to 100%', () => {
    expect(budgetValueError(0)).toBeNull()
    expect(budgetValueError('100%')).toBeNull()
    expect(budgetValueError(-1)).toBe('Must be at least 0')
    expect(budgetValueError('101%')).toBe('At most 100%')
    expect(budgetValueError('half')).toBe('A whole number or a percent, like 50%')
    expect(budgetValueError('1.5%')).toBe('A whole number or a percent, like 50%')
  })

  it('keeps an empty selector: it covers every pod', () => {
    const doc = newDoc()
    writeText(doc, ['spec', 'minAvailable'], 'intOrString', '1')
    expect(pruneObject(doc.object, path => pdbKeep(path)).spec).toEqual({ selector: {}, minAvailable: 1 })
  })
})

describe('the controller\'s arithmetic', () => {
  it('rounds percents up', () => {
    expect(desiredHealthy('maxUnavailable', '50%', 3)).toBe(1)
    expect(desiredHealthy('minAvailable', '70%', 3)).toBe(3)
    expect(desiredHealthy('maxUnavailable', '10%', 3)).toBe(2)
    expect(desiredHealthy('minAvailable', 2, 3)).toBe(2)
    expect(desiredHealthy('maxUnavailable', 5, 3)).toBe(0)
    expect(desiredHealthy('minAvailable', 'x', 3)).toBeNull()
  })

  it('gives an example with the replicas', () => {
    expect(budgetExample('maxUnavailable', '50%', 3, null)).toBe('With 3 replicas: at least 1 stays up, 2 can be evicted at a time.')
    expect(budgetExample('minAvailable', '70%', 3, null)).toBe('With 3 replicas: all must stay up, no pod can be evicted.')
    expect(budgetExample('maxUnavailable', '10%', 3, null)).toBe('With 3 replicas: at least 2 stay up, 1 can be evicted at a time.')
  })

  it('gives an example with the pods now, without one when nothing is known', () => {
    expect(budgetExample('minAvailable', 2, undefined, three)).toBe('Now 3 pods: at least 2 stay up, 1 can be evicted at a time.')
    // A percent goes by the owners' scale: the pod without an owner is not counted.
    expect(budgetExample('minAvailable', '50%', undefined, [...three, pod(null)])).toBe('Now 3 pods: at least 2 stay up, 1 can be evicted at a time.')
    expect(budgetExample('minAvailable', 2, undefined, null)).toBeNull()
    expect(budgetExample('minAvailable', undefined, 3, null)).toBeNull()
  })
})

describe('warnings', () => {
  it('says when no pod can be evicted, against the ready pods', () => {
    expect(budgetWarnings('minAvailable', 3, three)).toEqual([
      'With 3 ready pods now, no pod can be evicted: draining a node will wait.',
    ])
    expect(budgetWarnings('minAvailable', 2, [pod('ReplicaSet'), pod('ReplicaSet', false), pod('ReplicaSet')])).toEqual([
      'With 2 ready pods now, no pod can be evicted: draining a node will wait.',
    ])
    expect(budgetWarnings('minAvailable', 2, three)).toEqual([])
  })

  it('says Max unavailable 0 allows nothing, even with no pods', () => {
    expect(budgetWarnings('maxUnavailable', '0%', null)).toEqual([
      'Max unavailable 0: no pod can ever be evicted, and draining a node will wait.',
    ])
  })

  it('allows no eviction when one pod has an owner that cannot be scaled, or none has an owner', () => {
    const mixed = [...three, pod('DaemonSet')]
    expect(budgetExample('maxUnavailable', 1, undefined, mixed)).toBe('Now 4 pods: no pod can be evicted.')
    expect(budgetExample('maxUnavailable', 1, 3, mixed)).toBe('Now 4 pods: no pod can be evicted.')
    expect(budgetWarnings('maxUnavailable', 1, mixed)[0]).toMatch(/^No pod can be evicted: the controller cannot count/)
    const unowned = [pod(null), pod(null)]
    expect(budgetExample('minAvailable', '50%', undefined, unowned)).toBe('Now 2 pods: no pod can be evicted.')
    expect(budgetWarnings('maxUnavailable', '50%', unowned)[0]).toMatch(/^No pod can be evicted/)
    // A whole Min available goes by the pods: no scale needed.
    expect(budgetExample('minAvailable', 1, undefined, mixed)).toBe('Now 4 pods: at least 1 stays up, 3 can be evicted at a time.')
    expect(budgetWarnings('minAvailable', 1, mixed)).toEqual([])
  })

  it('names pods the controller cannot scale, for a percent or Max unavailable only', () => {
    const daemon = [pod('DaemonSet'), pod('DaemonSet')]
    expect(budgetWarnings('maxUnavailable', 1, daemon)).toContain('Some of these pods have no scalable owner: use a whole number in Min available.')
    expect(budgetWarnings('minAvailable', '50%', [pod(null)])).toContain('Pods without an owner are not counted: use a whole number in Min available.')
    expect(budgetWarnings('minAvailable', 1, daemon)).toEqual([])
  })
})
