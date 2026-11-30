/**
 * jobCronJob.cancel.test.ts — Job retrigger and the CronJob actions run like
 * the other bulk actions: the signal reaches the adapter, an abort settles the
 * operation (isBulkAbort) and starts no further namespace, and each update
 * comes with its group's namespace.
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import type { CronJobActionCallback, CronJobActionRequest, JobActionCallback, JobActionRequest } from '@/services/adapters/types'

const executeCronJobAction = vi.fn()
const executeJobAction = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ executeCronJobAction, executeJobAction }),
}))

import { isBulkAbort } from '../bulkGroups'
import { useCronJobAction } from '../useCronJobAction'
import { useJobAction } from '../useJobAction'

const ref = (namespace: string, resourceType: string) => ({ uid: '', clusterId: 'c1', namespace, name: 'nightly', resourceType })

describe('CronJob and Job actions — cancel', () => {
  beforeEach(() => {
    executeCronJobAction.mockReset()
    executeJobAction.mockReset()
  })

  it('a CronJob suspend passes the signal, settles on abort and names each update\'s namespace', async () => {
    const signals: (AbortSignal | undefined)[] = []
    executeCronJobAction.mockImplementation((req: CronJobActionRequest, onUpdate: CronJobActionCallback, signal?: AbortSignal) => {
      signals.push(signal)
      onUpdate({ case: 'cronjobStatus', value: { cronjobName: req.names[0], status: 'SUCCESS' } })
    })
    const controller = new AbortController()
    const namespaces: string[] = []
    const run = useCronJobAction().suspend(
      [ref('team-a', 'cronjobs'), ref('team-b', 'cronjobs')],
      (_u, namespace) => namespaces.push(namespace),
      controller.signal
    )
    await Promise.resolve()
    controller.abort()
    expect(isBulkAbort(await run.catch((e) => e))).toBe(true)
    expect(signals.every((s) => s === controller.signal)).toBe(true)
    expect(namespaces.sort()).toEqual(['team-a', 'team-b'])
  })

  it('a Job retrigger aborted before it starts never reaches the adapter', async () => {
    const controller = new AbortController()
    controller.abort()
    const err = await useJobAction().retrigger([ref('a', 'jobs')], undefined, controller.signal).catch((e) => e)
    expect(isBulkAbort(err)).toBe(true)
    expect(executeJobAction).not.toHaveBeenCalled()
  })

  it('a Job retrigger resolves with its summary when the stream completes', async () => {
    executeJobAction.mockImplementation((_r: JobActionRequest, onUpdate: JobActionCallback, _s: unknown, onComplete: () => void) => {
      onUpdate({ case: 'summary', value: { totalTargets: 1, successful: 1, failed: 0, failedTargets: [], startedAt: new Date(), completedAt: new Date() } })
      onComplete()
    })
    const summary = await useJobAction().retrigger([ref('a', 'jobs')])
    expect(summary).toMatchObject({ totalTargets: 1, successful: 1 })
  })
})
