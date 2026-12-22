/**
 * reloadGuardHolders.test.ts — every way an operation starts holds the reload
 * guard while its stream is open and lets it go however the stream ends:
 * bulk delete and label, workload, Job and CronJob actions, cordon and drain,
 * and a Helm operation.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { reloadHeld } from '@/lib/reloadGuard'

/** The last stream a client method opened: its update, complete and error callbacks. */
interface OpenStream {
  update: (u: unknown) => void
  complete: () => void
  fail: (err: Error) => void
}
let open: OpenStream | null = null

/** (req, onUpdate, signal, onComplete, onError) — the action streams' shape. */
const actionStream = vi.fn((_req: unknown, onUpdate: (u: unknown) => void, _signal: unknown,
  onComplete: () => void, onError: (err: Error) => void) => {
  open = { update: onUpdate, complete: onComplete, fail: onError }
  return () => {}
})

let bulkCallback: ((u: unknown) => void) | null = null
const executeBulkAction = vi.fn((_req: unknown, cb: (u: unknown) => void) => {
  bulkCallback = cb
  return () => {}
})

let helmDone: ((v: unknown) => void) | null = null
let helmFail: ((e: Error) => void) | null = null
const runHelmOperation = vi.fn(() => new Promise((resolve, reject) => {
  helmDone = resolve
  helmFail = reject
}))

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    executeBulkAction,
    executeWorkloadAction: actionStream,
    executeJobAction: actionStream,
    executeCronJobAction: actionStream,
    executeNodeAction: actionStream,
    runHelmOperation,
    planHelmOperation: vi.fn(),
  }),
}))
vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({ success: vi.fn(), error: vi.fn() }),
}))

import { useBulkAction } from '../useBulkAction'
import { useWorkloadAction } from '../useWorkloadAction'
import { useJobAction } from '../useJobAction'
import { useCronJobAction } from '../useCronJobAction'
import { useNodeAction } from '../useNodeAction'
import { useHelmOperation } from '@/features/reports/helm/useHelmOperation'

const ref = (resourceType: string) => ({ uid: '', name: 'x', namespace: 'apps', resourceType, clusterId: 'c1' })
const summary = { totalTargets: 1, successful: 1, failed: 0, failedTargets: [], startedAt: new Date(), completedAt: new Date() }

describe('operations hold the reload guard while they run', () => {
  beforeEach(() => {
    open = null
    bulkCallback = null
  })

  it('bulk delete', async () => {
    const run = useBulkAction().executeDelete([ref('pods')])
    expect(reloadHeld()).toBe(true)
    bulkCallback!({ resourceName: '', success: true, message: '', completed: true, totalCount: 1, processedCount: 1 })
    await run
    expect(reloadHeld()).toBe(false)
  })

  it('workload action, also when the stream fails', async () => {
    const ok = useWorkloadAction().executeRestart([ref('apps.deployments')])
    expect(reloadHeld()).toBe(true)
    open!.update({ case: 'summary', value: summary })
    open!.complete()
    await ok
    expect(reloadHeld()).toBe(false)

    const failing = useWorkloadAction().executeRestart([ref('apps.deployments')])
    expect(reloadHeld()).toBe(true)
    open!.fail(new Error('stream reset'))
    await expect(failing).rejects.toThrow('stream reset')
    expect(reloadHeld()).toBe(false)
  })

  it('Job retrigger and CronJob trigger', async () => {
    const job = useJobAction().retrigger([ref('batch.jobs')])
    expect(reloadHeld()).toBe(true)
    open!.update({ case: 'summary', value: summary })
    open!.complete()
    await job
    expect(reloadHeld()).toBe(false)

    const cron = useCronJobAction().trigger([ref('batch.cronjobs')])
    expect(reloadHeld()).toBe(true)
    open!.update({ case: 'summary', value: summary })
    open!.complete()
    await cron
    expect(reloadHeld()).toBe(false)
  })

  it('cordon and drain', async () => {
    const nodes = useNodeAction()
    const cordon = nodes.cordon([ref('nodes')])
    expect(reloadHeld()).toBe(true)
    open!.update({ case: 'summary', value: summary })
    open!.complete()
    await cordon
    expect(reloadHeld()).toBe(false)

    nodes.executeDrain(ref('nodes'), {} as never)
    expect(reloadHeld()).toBe(true)
    open!.fail(new Error('gone'))
    expect(reloadHeld()).toBe(false)

    nodes.executeDrain(ref('nodes'), {} as never)
    expect(reloadHeld()).toBe(true)
    open!.complete()
    expect(reloadHeld()).toBe(false)
  })

  it('a node action whose adapter throws at once lets the guard go', async () => {
    actionStream.mockImplementationOnce(() => { throw new Error('no transport') })
    await expect(useNodeAction().cordon([ref('nodes')])).rejects.toThrow('no transport')
    expect(reloadHeld()).toBe(false)

    actionStream.mockImplementationOnce(() => { throw new Error('no transport') })
    useNodeAction().executeDrain(ref('nodes'), {} as never)
    expect(reloadHeld()).toBe(false)
  })

  it('a bulk run cancelled by its signal', async () => {
    const controller = new AbortController()
    const run = useBulkAction().executeDelete([ref('pods')], undefined, undefined, controller.signal)
    expect(reloadHeld()).toBe(true)
    controller.abort()
    await expect(run).rejects.toBeTruthy()
    expect(reloadHeld()).toBe(false)
  })

  it('a Helm operation, whether it ends or fails', async () => {
    const op = useHelmOperation()
    const target = { cluster: 'c1', namespace: 'apps', name: 'web' }
    const done = op.run(target, 'ROLLBACK' as never, 2)
    expect(reloadHeld()).toBe(true)
    helmDone!({ success: true, error: '', kept: [] })
    await done
    expect(reloadHeld()).toBe(false)

    const failed = op.run(target, 'ROLLBACK' as never, 2)
    expect(reloadHeld()).toBe(true)
    helmFail!(new Error('refused'))
    await failed
    expect(reloadHeld()).toBe(false)
  })
})
