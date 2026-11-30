/**
 * useBulkAction.resourceType.test.ts — every update a caller receives carries
 * the resource type of its group: the adapters' updates have only name
 * and namespace, which collide for same-named resources of two kinds (the
 * Shell set's ServiceAccount and Pod).
 */
import { describe, it, expect, vi } from 'vitest'
import type { BulkActionUpdate, BulkActionRequest } from '@/services/adapters/types'

const executeBulkAction = vi.fn((req: BulkActionRequest, cb: (u: BulkActionUpdate) => void) => {
  for (const r of req.resources) {
    cb({ resourceName: r.name, resourceNamespace: r.namespace, success: true, message: '', completed: false, totalCount: 0, processedCount: 0 })
  }
  cb({ resourceName: '', resourceNamespace: '', success: true, message: 'done', completed: true, totalCount: req.resources.length, processedCount: req.resources.length })
  return () => {}
})
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ executeBulkAction }) }))

import { useBulkAction } from '../useBulkAction'

describe('useBulkAction — resourceType on updates', () => {
  it('tags each update with its group\'s type', async () => {
    const updates: BulkActionUpdate[] = []
    const summary = await useBulkAction().executeDelete(
      [
        { uid: '', name: 'vorp-shell-abc', namespace: 'team-a', resourceType: 'serviceaccounts', clusterId: 'c1' },
        { uid: '', name: 'vorp-shell-abc', namespace: 'team-a', resourceType: 'pods', clusterId: 'c1' },
      ],
      undefined,
      (u) => updates.push(u),
    )

    const perResource = updates.filter((u) => u.resourceName)
    expect(perResource.map((u) => u.resourceType).sort()).toEqual(['pods', 'serviceaccounts'])
    expect(summary).toMatchObject({ totalTargets: 2, successful: 2, failed: 0 })
  })
})
