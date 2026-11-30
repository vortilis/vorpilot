/**
 * useTableCompare.test.ts — two selected rows (on any page) open the compare
 * page at once; one row asks "Compare with…" and opens it with the answer;
 * a cancelled dialog opens nothing.
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { setActivePinia, createPinia } from 'pinia'

const push = vi.hoisted(() => vi.fn())
vi.mock('vue-router', () => ({ useRouter: () => ({ push }) }))

import { useTableCompare } from '../useTableCompare'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'

const rows = [
  { uid: 'a', name: 'api', namespace: 'web', cells: [] },
  { uid: 'b', name: 'worker', namespace: 'web', cells: [] },
  { uid: 'c', name: 'cron', namespace: 'jobs', cells: [] },
]

function setup(selected: string[]) {
  return useTableCompare({
    clusterId: ref('staging'), resourceType: ref('apps.deployments'), items: ref(rows), selectedIds: ref(new Set(selected)),
  })
}

beforeEach(() => {
  setActivePinia(createPinia())
  push.mockClear()
})

describe('useTableCompare', () => {
  it('compares exactly two selected rows straight away', () => {
    expect(setup(['a']).canCompareSelected.value).toBe(false)
    expect(setup(['a', 'b', 'c']).canCompareSelected.value).toBe(false)
    const two = setup(['c', 'a'])
    expect(two.canCompareSelected.value).toBe(true)
    two.compareSelected()
    expect(push).toHaveBeenCalledWith({
      name: 'compare',
      query: { lc: 'staging', lt: 'apps.deployments', lns: 'web', ln: 'api', rc: 'staging', rt: 'apps.deployments', rns: 'jobs', rn: 'cron' },
    })
  })

  it('asks for the other side of one row, and opens nothing when cancelled', async () => {
    const dialogs = useActionDialogsStore()
    const show = vi.spyOn(dialogs, 'showCustomDialog')
      .mockResolvedValueOnce({ clusterId: 'prod', resourceType: 'apps.deployments', namespace: 'web', name: 'api' })
      .mockResolvedValueOnce(null)
    const { compareWith } = setup([])
    await compareWith('a')
    expect(show).toHaveBeenCalledWith('action.compareWith', {
      source: { clusterId: 'staging', resourceType: 'apps.deployments', namespace: 'web', name: 'api' },
    })
    expect(push.mock.calls[0][0].query).toMatchObject({ lc: 'staging', rc: 'prod', rn: 'api' })
    await compareWith('a')
    expect(push).toHaveBeenCalledTimes(1)
  })
})
