/**
 * bulkGroups.cancel.test.ts — a bulk operation runs at most
 * MAX_PARALLEL_GROUPS of its namespace groups at once, starts none after
 * Cancel, waits for the other groups before reporting a group's failure, and
 * the composables pass Cancel on to the adapters (useWorkloadAction's signal,
 * useBulkAction's stream cancel) and tell a stream's error from a summary.
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import type {
  BulkActionCallback,
  BulkActionRequest,
  JobSummary,
  WorkloadActionCallback,
  WorkloadActionRequest,
} from '@/services/adapters/types'

const executeWorkloadAction = vi.fn()
const executeBulkAction = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ executeWorkloadAction, executeBulkAction }),
}))

import { MAX_PARALLEL_GROUPS, isBulkAbort, runBulkGroups } from '../bulkGroups'
import { useWorkloadAction } from '../useWorkloadAction'
import { useBulkAction } from '../useBulkAction'

const summaryOf = (n: number): JobSummary => ({
  totalTargets: n,
  successful: n,
  failed: 0,
  failedTargets: [],
  startedAt: new Date(),
  completedAt: new Date(),
})

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

const ref = (namespace: string, name: string, resourceType = 'deployments') => ({
  uid: '',
  clusterId: 'c1',
  namespace,
  name,
  resourceType,
})

describe('runBulkGroups', () => {
  it('runs at most MAX_PARALLEL_GROUPS groups at once and merges every summary', async () => {
    let inFlight = 0
    let peak = 0
    const summary = await runBulkGroups(Array.from({ length: 10 }, (_, i) => i), async () => {
      inFlight++
      peak = Math.max(peak, inFlight)
      await new Promise((r) => setTimeout(r, 1))
      inFlight--
      return summaryOf(2)
    })
    expect(peak).toBe(MAX_PARALLEL_GROUPS)
    expect(summary).toMatchObject({ totalTargets: 20, successful: 20 })
  })

  it('starts no group after abort and rejects with an abort error', async () => {
    const controller = new AbortController()
    const started: number[] = []
    const gates = Array.from({ length: 6 }, () => deferred<JobSummary>())
    const run = runBulkGroups([0, 1, 2, 3, 4, 5], (i) => {
      started.push(i)
      return gates[i].promise
    }, controller.signal)
    controller.abort()
    gates.forEach((g) => g.resolve(summaryOf(1)))
    const err = await run.catch((e) => e)
    expect(isBulkAbort(err)).toBe(true)
    expect(started).toEqual([0, 1, 2])
  })

  it('reports a group failure only after the other groups ended', async () => {
    const order: string[] = []
    const err = await runBulkGroups(['bad', 'slow'], async (g) => {
      if (g === 'bad') throw new Error('cluster unreachable')
      await new Promise((r) => setTimeout(r, 5))
      order.push('slow done')
      return summaryOf(1)
    }).catch((e) => e)
    expect(err).toEqual(new Error('cluster unreachable'))
    expect(order).toEqual(['slow done'])
  })
})

describe('useWorkloadAction — cancel and targets', () => {
  beforeEach(() => {
    executeWorkloadAction.mockReset()
  })

  it('passes the signal to the adapter, settles on abort and names each update\'s group', async () => {
    const signals: (AbortSignal | undefined)[] = []
    executeWorkloadAction.mockImplementation(
      (req: WorkloadActionRequest, onUpdate: WorkloadActionCallback, signal?: AbortSignal) => {
        signals.push(signal)
        onUpdate({
          case: 'workloadStatus',
          value: { workloadName: req.names[0], status: 'SUCCESS', currentReplicas: 1, targetReplicas: 0 },
        })
        // Never completes: only the abort can end it.
      }
    )
    const controller = new AbortController()
    const targets: string[] = []
    const run = useWorkloadAction().executeScale(
      [ref('team-a', 'web'), ref('team-b', 'web')],
      0,
      (_u, target) => targets.push(`${target.resourceType}/${target.namespace}`),
      controller.signal
    )
    await Promise.resolve()
    controller.abort()
    expect(isBulkAbort(await run.catch((e) => e))).toBe(true)
    expect(signals.every((s) => s === controller.signal)).toBe(true)
    expect(targets.sort()).toEqual(['deployments/team-a', 'deployments/team-b'])
  })

  it('a selection of several kinds runs one request per namespace and kind', async () => {
    const requests: string[] = []
    executeWorkloadAction.mockImplementation(
      (req: WorkloadActionRequest, onUpdate: WorkloadActionCallback, _s?: AbortSignal, onComplete?: () => void) => {
        requests.push(`${req.namespace}/${req.workloadType}/${req.names.join(',')}/${req.resumeParams?.defaultReplicas}`)
        onUpdate({ case: 'summary', value: summaryOf(req.names.length) })
        onComplete?.()
      }
    )
    await useWorkloadAction().executeResume(
      [ref('team-a', 'web'), ref('team-a', 'collector', 'daemonsets'), ref('team-a', 'api')],
      2
    )
    expect(requests.sort()).toEqual(['team-a/DAEMONSET/collector/2', 'team-a/DEPLOYMENT/web,api/2'])
  })
})

describe('useBulkAction — cancel and stream errors', () => {
  beforeEach(() => {
    executeBulkAction.mockReset()
  })

  it('cancels each group\'s stream on abort', async () => {
    const cancel = vi.fn()
    executeBulkAction.mockImplementation(() => cancel)
    const controller = new AbortController()
    const run = useBulkAction().executeDelete([ref('a', 'p1', 'pods'), ref('b', 'p2', 'pods')], undefined, undefined, controller.signal)
    await Promise.resolve()
    controller.abort()
    expect(isBulkAbort(await run.catch((e) => e))).toBe(true)
    expect(cancel).toHaveBeenCalledTimes(2)
  })

  it('a group past its timeout cancels its stream too', async () => {
    vi.useFakeTimers()
    try {
      const cancel = vi.fn()
      executeBulkAction.mockImplementation(() => cancel)
      const run = useBulkAction().executeDelete([ref('a', 'p1', 'pods')]).catch((e) => e)
      // 10 s base + 20 s for one resource.
      await vi.advanceTimersByTimeAsync(30_000)
      expect(String(await run)).toContain('timeout')
      expect(cancel).toHaveBeenCalledTimes(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('rejects with the error of a stream that ended without a summary', async () => {
    executeBulkAction.mockImplementation((req: BulkActionRequest, cb: BulkActionCallback) => {
      cb({
        resourceName: '',
        resourceNamespace: '',
        success: false,
        message: 'delete stopped: unreachable',
        completed: true,
        totalCount: req.resources.length,
        processedCount: 0,
        error: 'delete stopped: unreachable',
      })
      return () => {}
    })
    const err = await useBulkAction().executeDelete([ref('a', 'p1', 'pods')]).catch((e) => e)
    expect(err).toEqual(new Error('delete stopped: unreachable'))
  })
})
