/**
 * grpcWeb-mappers-bulk.test.ts — bulk action updates over gRPC-Web:
 * a per-resource update takes the namespace of its request (TargetStatusUpdate
 * carries none), so a caller can match it to a namespaced resource — as with
 * the Wails adapter; the summary has neither name nor namespace.
 */
import { describe, it, expect } from 'vitest'
import { mapBulkActionUpdate } from '../grpcWeb-mappers-actions'

type Update = Parameters<typeof mapBulkActionUpdate>[0]

const target = (name: string, status: number, errorMessage = '') =>
  ({ update: { case: 'targetStatus', value: { resourceName: name, status, errorMessage } } }) as unknown as Update

describe('mapBulkActionUpdate', () => {
  it('gives a per-resource update the namespace of the request', () => {
    expect(mapBulkActionUpdate(target('vorp-shell-abc', 3, 'forbidden'), 'team-a')).toMatchObject({
      resourceName: 'vorp-shell-abc', resourceNamespace: 'team-a', success: false, message: 'forbidden', completed: false,
    })
    expect(mapBulkActionUpdate(target('p', 2), 'team-a')).toMatchObject({ resourceNamespace: 'team-a', success: true })
  })

  it('keeps cluster-scoped updates and old callers at an empty namespace', () => {
    expect(mapBulkActionUpdate(target('crb', 2), '').resourceNamespace).toBe('')
    expect(mapBulkActionUpdate(target('crb', 2)).resourceNamespace).toBe('')
  })

  it('the summary has no resource', () => {
    const summary = { update: { case: 'summary', value: { totalTargets: 2, successful: 2, failed: 0 } } } as unknown as Update
    expect(mapBulkActionUpdate(summary, 'team-a')).toMatchObject({ resourceName: '', resourceNamespace: '', completed: true })
  })
})
