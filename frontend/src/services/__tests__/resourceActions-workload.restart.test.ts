/**
 * resourceActions-workload.restart.test.ts — a Restart of several workloads
 * runs under the bulk progress dialog like the other bulk actions: the
 * dialog's Cancel aborts the operation (the signal reaches useWorkloadAction),
 * the rows left are closed, and a cancelled restart reports no failure.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useActionDialogsStore, NOT_STARTED_MESSAGE } from '@/stores/actionDialogsStore'
import { bulkAbortError } from '@/composables/bulkGroups'
import { BULK_PROGRESS_ID } from '@/composables/bulkProgressRun'
import { createWorkloadActions } from '../resourceActions-workload'

const executeRestart = vi.fn()
const addNotification = vi.fn()

// A panel ref (its kind); toKeyboardRef below makes it a deployments ref.
const resource = (namespace: string) => ({ name: 'web', namespace, kind: 'Deployment', clusterId: 'c1' })

function actions() {
  const dialogStore = useActionDialogsStore()
  vi.spyOn(dialogStore, 'confirm').mockResolvedValue('confirm')
  return {
    dialogStore,
    restart: createWorkloadActions({
      dialogStore,
      notifications: { addNotification } as never,
      workloadAction: { executeRestart } as never,
      toKeyboardRef: (r) => ({ uid: '', clusterId: r.clusterId, namespace: r.namespace, name: r.name, resourceType: 'deployments' }),
    }).restart,
  }
}

describe('restart under the bulk progress dialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    executeRestart.mockReset()
    addNotification.mockReset()
  })

  it('Cancel aborts the restart, closes its rows and reports no failure', async () => {
    let signal: AbortSignal | undefined
    executeRestart.mockImplementation((_refs: unknown, _onUpdate: unknown, s: AbortSignal) => {
      signal = s
      return new Promise((_, reject) => s.addEventListener('abort', () => reject(bulkAbortError())))
    })
    const { dialogStore, restart } = actions()
    const run = restart([resource('team-a'), resource('team-b')] as never)
    await vi.waitFor(() => expect(executeRestart).toHaveBeenCalled())

    expect(dialogStore.cancelBulkProgress(BULK_PROGRESS_ID)).toBe(true)
    expect(await run).toEqual({ success: false, cancelled: true })
    expect(signal?.aborted).toBe(true)
    expect(dialogStore.getBulkProgress(BULK_PROGRESS_ID)!.items!.map((i) => [i.namespace, i.status, i.message])).toEqual([
      ['team-a', 'cancelled', NOT_STARTED_MESSAGE],
      ['team-b', 'cancelled', NOT_STARTED_MESSAGE],
    ])
    expect(addNotification).not.toHaveBeenCalled()
  })

  it('a stopped restart closes its rows with the error and notifies it', async () => {
    executeRestart.mockRejectedValue(new Error('[unavailable] restart stopped: dial timeout'))
    const { dialogStore, restart } = actions()
    const result = await restart([resource('a'), resource('b')] as never)
    expect(result.success).toBe(false)
    expect(dialogStore.getBulkProgress(BULK_PROGRESS_ID)!.items!.every((i) => i.status === 'error')).toBe(true)
    expect(addNotification).toHaveBeenCalledWith(expect.objectContaining({ type: 'error', title: 'Restart failed' }))
  })

  it('one restarted, one failed: the success notice names only the restarted one', async () => {
    executeRestart.mockImplementation(async (_refs: unknown, onUpdate: (u: unknown) => void) => {
      onUpdate({ case: 'workloadStatus', value: { workloadName: 'web', status: 'SUCCESS' } })
      onUpdate({ case: 'workloadStatus', value: { workloadName: 'api', status: 'FAILED', errorMessage: 'not found' } })
      return { successful: 1, failed: 1, total: 2, failedTargets: ['api'] }
    })
    const { restart } = actions()
    await restart([resource('a'), { ...resource('a'), name: 'api' }] as never)
    expect(addNotification).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'success', title: 'Workload restarted', message: 'web' })
    )
    expect(addNotification).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'error', title: '1 restart(s) failed', message: 'api: not found' })
    )
  })

  it('a summary with failures names each failed workload with its reason', async () => {
    // Every target failed: the stream ends OK after its summary, as on both transports.
    executeRestart.mockImplementation(async (_refs: unknown, onUpdate: (u: unknown) => void) => {
      onUpdate({ case: 'workloadStatus', value: { workloadName: 'web', status: 'FAILED', errorMessage: 'forbidden' } })
      return { successful: 0, failed: 1, total: 1, failedTargets: ['web'] }
    })
    const { restart } = actions()
    const result = await restart([resource('a')] as never)
    expect(result).toEqual({ success: false })
    expect(addNotification).toHaveBeenCalledTimes(1)
    expect(addNotification).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'error', title: '1 restart(s) failed', message: 'web: forbidden' })
    )
  })
})
