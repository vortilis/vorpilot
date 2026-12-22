/**
 * limitRangeKinds.test.ts — the LimitRange page's rules: the defaults the
 * API fills for a Container (limit from max, request from the limit, else
 * min) and the example from them; the order checks where the API puts them,
 * the ratio (at least 1, at most max/min), exact compares (700m vs 0.7), a
 * type twice, a PVC without min or max, at least one value (the form's own
 * rule); the warnings — values from max or min, a ratio no container without
 * resources meets, a ratio without a default limit, Pod max, min and ratio
 * with no Container default (refusing only pods where no container sets the
 * value); server causes in brackets.
 */
import { describe, it, expect } from 'vitest'
import { reactive } from 'vue'
import { createDoc, type FormDoc } from '../formDoc'
import {
  containerExample, filledDefaults, initialLimitRange, limitCauseAlias, limitRangeChecks, limitRangeWarnings,
} from '../limitRangeKinds'

const withLimits = (limits: Record<string, unknown>[]) => {
  const object = initialLimitRange('team-a')
  object.spec = { limits }
  return object
}
const newDoc = (limits: Record<string, unknown>[]): FormDoc => reactive(createDoc(withLimits(limits))) as FormDoc

describe('limitRangeKinds', () => {
  it('fills a Container as the API does and says what a bare container gets', () => {
    const item = { type: 'Container', max: { cpu: '2' }, min: { memory: '64Mi' }, default: { memory: '512Mi' } }
    expect(filledDefaults(item)).toEqual({
      limit: { memory: { value: '512Mi', from: 'default' }, cpu: { value: '2', from: 'max' } },
      request: { memory: { value: '512Mi', from: 'default' }, cpu: { value: '2', from: 'max' } },
    })
    expect(containerExample({ type: 'Container', min: { cpu: '100m' } })).toBe('A container without resources gets requests of CPU 100m.')
    expect(containerExample({ type: 'Container' })).toBeNull()
  })

  it('checks the order where the API puts each error', () => {
    const doc = newDoc([{ type: 'Container', min: { cpu: '500m' }, default: { cpu: '200m' }, defaultRequest: { cpu: '300m' }, max: { cpu: '0.25' } }])
    expect(limitRangeChecks(doc)).toEqual({
      'spec.limits[0].min.cpu': 'Above the max 0.25',
      'spec.limits[0].defaultRequest.cpu': 'Below the min 500m',
      'spec.limits[0].default.cpu': 'Below the min 500m',
    })
    expect(limitRangeChecks(newDoc([{ type: 'Container', min: { cpu: '700m' }, max: { cpu: '0.7' } }]))).toEqual({})
  })

  it('checks the ratio, a type twice and a PVC without bounds', () => {
    const doc = newDoc([
      { type: 'Container', min: { cpu: '250m' }, max: { cpu: '1' }, maxLimitRequestRatio: { cpu: '5', memory: '0.5' } },
      { type: 'Container' },
      { type: 'PersistentVolumeClaim' },
    ])
    expect(limitRangeChecks(doc)).toEqual({
      'spec.limits[0].maxLimitRequestRatio.cpu': 'Above max/min (1 / 250m)',
      'spec.limits[0].maxLimitRequestRatio.memory': 'Must be at least 1',
      'spec.limits[1]': 'Container is in the list already',
      'spec.limits[2]': 'Set the min or the max storage',
    })
  })

  it('warns of values from max or min, ratios and Pod limits without defaults', () => {
    expect(limitRangeWarnings(withLimits([{ type: 'Container', max: { cpu: '2' } }]))).toEqual([
      'Containers without resources will get a CPU limit of 2 (the max), a CPU request of 2 (the max).',
    ])
    expect(limitRangeWarnings(withLimits([{ type: 'Container', default: { cpu: '1' }, defaultRequest: { cpu: '100m' }, maxLimitRequestRatio: { cpu: '4', memory: '2' } }]))).toEqual([
      'Containers without resources will be refused: their CPU limit 1 is more than 4 times the request 100m.',
      'Every container without a memory limit will be refused: the ratio needs a limit, and nothing here gives a default.',
    ])
    expect(limitRangeWarnings(withLimits([{ type: 'Pod', max: { memory: '1Gi' }, min: { cpu: '100m' }, maxLimitRequestRatio: { cpu: '2' } }]))).toEqual([
      'Pods in which no container sets a memory limit will be refused: the Pod limits need one, and no Container default gives it.',
      'Pods in which no container sets a CPU limit will be refused: the Pod limits need one, and no Container default gives it.',
      'Pods in which no container sets a CPU request or limit will be refused: the Pod min needs one, and no Container default gives it.',
    ])
    expect(limitRangeWarnings(withLimits([{ type: 'Container', default: { memory: '512Mi' } }, { type: 'Pod', max: { memory: '1Gi' } }]))).toEqual([])
  })

  it('needs at least one value (the form’s own rule)', () => {
    expect(limitRangeChecks(newDoc([{ type: 'Container' }]))).toEqual({ 'spec.limits': 'Set at least one limit' })
    expect(limitRangeChecks(newDoc([]))).toEqual({ 'spec.limits': 'Set at least one limit' })
  })

  it('reads the server cause of a cell', () => {
    expect(limitCauseAlias('spec.limits[0].max[cpu]')).toBe('spec.limits[0].max.cpu')
    expect(limitCauseAlias('spec.limits[1].limits')).toBe('spec.limits[1].limits')
  })
})
