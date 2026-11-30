/**
 * bulkProgressRun.test.ts — a bulk run under the progress dialog: the rows it
 * starts and the updates its updaters put on them agree on the key (same-named
 * resources of two namespaces and two kinds included), the dialog's Cancel
 * aborts the run, and the rows left without a result are closed by how it
 * ended.
 */
import { describe, it, expect, beforeEach } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useActionDialogsStore, NOT_STARTED_MESSAGE } from '@/stores/actionDialogsStore'
import { bulkAbortError } from '../bulkGroups'
import {
  BULK_PROGRESS_ID,
  bulkProgressUpdater,
  runWithBulkProgress,
  workloadProgressUpdater,
} from '../bulkProgressRun'

const web = (namespace: string, resourceType = 'deployments') => ({
  uid: '', clusterId: 'c1', resourceType, namespace, name: 'web',
})

function rows() {
  return useActionDialogsStore().getBulkProgress(BULK_PROGRESS_ID)!.items!
}

describe('runWithBulkProgress', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('workload updates land on their own rows, by namespace', async () => {
    const store = useActionDialogsStore()
    const onUpdate = workloadProgressUpdater(store)
    const result = await runWithBulkProgress(store, 'Scaling', [web('team-a'), web('team-b')], async () => {
      onUpdate(
        { case: 'workloadStatus', value: { workloadName: 'web', status: 'SUCCESS', currentReplicas: 1, targetReplicas: 0 } },
        { namespace: 'team-b', resourceType: 'deployments' }
      )
      return 'summary'
    })
    expect(result).toEqual({ kind: 'completed', value: 'summary' })
    // team-b got its result; team-a never did, and says so.
    expect(rows().map((r) => [r.namespace, r.status])).toEqual([['team-a', 'error'], ['team-b', 'done']])
  })

  it('delete and label updates land on their own rows, by kind', async () => {
    const store = useActionDialogsStore()
    const onUpdate = bulkProgressUpdater(store)
    await runWithBulkProgress(store, 'Deleting', [web('ns', 'pods'), web('ns', 'serviceaccounts')], async () => {
      const base = { resourceNamespace: 'ns', resourceName: 'web', completed: false, totalCount: 0, processedCount: 0 }
      onUpdate({ ...base, resourceType: 'serviceaccounts', success: false, message: '' }) // IN_PROGRESS
      expect(rows().map((r) => r.status)).toEqual(['pending', 'in_progress'])
      onUpdate({ ...base, resourceType: 'serviceaccounts', success: true, message: '' })
      onUpdate({ ...base, resourceType: 'pods', success: false, message: 'denied' })
    })
    expect(rows().map((r) => [r.status, r.message])).toEqual([['error', 'denied'], ['done', undefined]])
  })

  it('the dialog\'s Cancel aborts the run, which ends cancelled', async () => {
    const store = useActionDialogsStore()
    let seen: AbortSignal | undefined
    const run = runWithBulkProgress(store, 'Scaling', [web('a'), web('b')], (signal) => {
      seen = signal
      return new Promise((_, reject) => signal.addEventListener('abort', () => reject(bulkAbortError())))
    })
    expect(store.cancelBulkProgress(BULK_PROGRESS_ID)).toBe(true)
    expect(await run).toEqual({ kind: 'cancelled' })
    expect(seen?.aborted).toBe(true)
    expect(rows().map((r) => [r.status, r.message])).toEqual([
      ['cancelled', NOT_STARTED_MESSAGE],
      ['cancelled', NOT_STARTED_MESSAGE],
    ])
  })

  it('a failed run gives the rows without a result its error, and returns it', async () => {
    const store = useActionDialogsStore()
    const error = new Error('scale stopped: dial timeout')
    const result = await runWithBulkProgress(store, 'Scaling', [web('a')], async () => { throw error })
    expect(result).toEqual({ kind: 'failed', error })
    expect(rows()[0]).toMatchObject({ status: 'error', message: 'scale stopped: dial timeout' })
  })
})
