/**
 * resourceActions-jobCronJob.test.ts — Job retrigger and the CronJob actions
 * of several objects run under the bulk progress dialog: each update lands on
 * its own row (namespace and name, so two namespaces' "nightly" stay apart),
 * and the dialog's Cancel aborts the run, closes the rows left and reports no
 * failure.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useActionDialogsStore, NOT_STARTED_MESSAGE } from '@/stores/actionDialogsStore'
import { bulkAbortError } from '@/composables/bulkGroups'
import { BULK_PROGRESS_ID } from '@/composables/bulkProgressRun'
import { createJobActions } from '../resourceActions-job'
import { createCronJobActions } from '../resourceActions-cronjob'

const addNotification = vi.fn()
const retrigger = vi.fn()
const trigger = vi.fn()

const ref = (resourceType: 'jobs' | 'cronjobs') => (r: { name: string; namespace: string; clusterId: string }) =>
  ({ uid: '', clusterId: r.clusterId, namespace: r.namespace, name: r.name, resourceType })
const twoNamespaces = (kind: string) => [
  { name: 'nightly', namespace: 'team-a', kind, clusterId: 'c1' },
  { name: 'nightly', namespace: 'team-b', kind, clusterId: 'c1' },
]

function context() {
  const dialogStore = useActionDialogsStore()
  vi.spyOn(dialogStore, 'confirm').mockResolvedValue('confirm')
  return { dialogStore, notifications: { addNotification } as never, router: { push: vi.fn() } as never }
}

const rows = (dialogStore: ReturnType<typeof useActionDialogsStore>) =>
  dialogStore.getBulkProgress(BULK_PROGRESS_ID)!.items!.map((i) => [i.namespace, i.status, i.message])

/** An operation that runs until its signal aborts */
const untilAborted = (_refs: unknown, _onUpdate: unknown, s: AbortSignal) =>
  new Promise((_, reject) => s.addEventListener('abort', () => reject(bulkAbortError())))

describe('Job retrigger and CronJob trigger under the bulk progress dialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    addNotification.mockReset()
    retrigger.mockReset()
    trigger.mockReset()
  })

  it('a Job update lands on the row of its namespace', async () => {
    retrigger.mockImplementation(async (_refs: unknown, onUpdate: (u: unknown, ns: string) => void) => {
      onUpdate({ case: 'jobStatus', value: { sourceJobName: 'nightly', status: 'SUCCESS', createdJobName: 'nightly-r1' } }, 'team-b')
      onUpdate({ case: 'jobStatus', value: { sourceJobName: 'nightly', status: 'FAILED', errorMessage: 'forbidden' } }, 'team-a')
      return { totalTargets: 2, successful: 1, failed: 1, failedTargets: ['nightly'] }
    })
    const ctx = context()
    const { retriggerJob } = createJobActions({ ...ctx, jobAction: { retrigger } as never, toKeyboardRef: ref('jobs') as never })

    expect(await retriggerJob(twoNamespaces('Job') as never)).toEqual({ success: false })
    expect(rows(ctx.dialogStore)).toEqual([
      ['team-a', 'error', 'forbidden'],
      ['team-b', 'done', undefined],
    ])
  })

  it('Cancel aborts a Job retrigger, closes its rows and reports no failure', async () => {
    retrigger.mockImplementation(untilAborted)
    const ctx = context()
    const { retriggerJob } = createJobActions({ ...ctx, jobAction: { retrigger } as never, toKeyboardRef: ref('jobs') as never })
    const run = retriggerJob(twoNamespaces('Job') as never)
    await vi.waitFor(() => expect(retrigger).toHaveBeenCalled())

    expect(ctx.dialogStore.cancelBulkProgress(BULK_PROGRESS_ID)).toBe(true)
    expect(await run).toEqual({ success: false, cancelled: true })
    expect(rows(ctx.dialogStore)).toEqual([
      ['team-a', 'cancelled', NOT_STARTED_MESSAGE],
      ['team-b', 'cancelled', NOT_STARTED_MESSAGE],
    ])
    expect(addNotification).not.toHaveBeenCalled()
  })

  it('a CronJob suspend with a failure: the success notice names only the suspended one', async () => {
    const suspend = vi.fn(async (_refs: unknown, onUpdate: (u: unknown, ns: string) => void) => {
      onUpdate({ case: 'cronjobStatus', value: { cronjobName: 'nightly', status: 'SUCCESS' } }, 'team-a')
      onUpdate({ case: 'cronjobStatus', value: { cronjobName: 'nightly', status: 'FAILED', errorMessage: 'not found' } }, 'team-b')
      return { totalTargets: 2, successful: 1, failed: 1, failedTargets: ['nightly'] }
    })
    const ctx = context()
    const { suspendCronJob } = createCronJobActions({
      ...ctx, cronJobAction: { trigger, suspend, resume: vi.fn() } as never, toKeyboardRef: ref('cronjobs') as never,
    })

    await suspendCronJob(twoNamespaces('CronJob') as never)
    const success = addNotification.mock.calls.find((c) => c[0].type === 'success')![0]
    expect([success.title, success.message]).toEqual(['CronJob suspended', 'nightly'])
    expect(rows(ctx.dialogStore).map((r) => r[1])).toEqual(['done', 'error'])
  })

  it('Cancel aborts a CronJob trigger, closes its rows and reports no failure', async () => {
    trigger.mockImplementation(untilAborted)
    const ctx = context()
    const { triggerCronJob } = createCronJobActions({
      ...ctx, cronJobAction: { trigger, suspend: vi.fn(), resume: vi.fn() } as never, toKeyboardRef: ref('cronjobs') as never,
    })
    const run = triggerCronJob(twoNamespaces('CronJob') as never)
    await vi.waitFor(() => expect(trigger).toHaveBeenCalled())

    expect(ctx.dialogStore.cancelBulkProgress(BULK_PROGRESS_ID)).toBe(true)
    expect(await run).toEqual({ success: false, cancelled: true })
    expect(rows(ctx.dialogStore).map((r) => r[1])).toEqual(['cancelled', 'cancelled'])
    expect(addNotification).not.toHaveBeenCalled()
  })
})
