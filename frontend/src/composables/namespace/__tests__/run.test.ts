/**
 * Namespace Suspend / Resume on Scout's bulk actions (useNamespaceAction):
 * - Suspend marks the namespace, runs workload SUSPEND per kind with
 *   require_record, CronJob SUSPEND, bulk DELETE of Jobs and orphan pods, and
 *   counts only what changed; a Suspend of a namespace marked already keeps
 *   its time and adds its stats up;
 * - a group's failure lands on its rows, nothing throws once marked;
 * - Cancel stops before the next step; rows caught in progress are unsettled;
 *   a cancel after the last object is no cancel;
 * - Resume runs RESUME without a default and removes the mark only when all
 *   came back.
 */
import {
  mockListResources,
  mockGetManifest,
  mockApplyManifest,
  mockExecuteBulkAction,
  mockPatchResource,
  resetMocks,
} from './helpers'

import { vi } from 'vitest'

const mockExecuteWorkloadAction = vi.fn()
const mockExecuteCronJobAction = vi.fn()

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    listResources: mockListResources,
    getManifest: mockGetManifest,
    applyManifest: mockApplyManifest,
    executeBulkAction: mockExecuteBulkAction,
    patchResource: mockPatchResource,
    executeWorkloadAction: mockExecuteWorkloadAction,
    executeCronJobAction: mockExecuteCronJobAction,
  }),
}))

import { describe, test, expect, beforeEach } from 'vitest'
import { useNamespaceAction } from '../index'
import { emptyStats, type WorkloadItem } from '../types'
import { ANN_SUSPENDED, ANN_SUSPEND_STATS } from '@/constants/annotations'
import type { WorkloadActionRequest, CronJobActionRequest } from '@/services/adapters/types'

type Callback = (update: unknown) => void

const workload = (name: string, _type: WorkloadItem['_type'], replicas = 2): WorkloadItem =>
  ({ _type, metadata: { name }, spec: { replicas } })

const summary = (n: number, failed = 0) =>
  ({ case: 'summary', value: { totalTargets: n, successful: n - failed, failed, failedTargets: [] } })

/** Workload actions answer each name with SUCCESS (change per name), then the summary */
function workloadsAnswer(change: (name: string) => string = () => 'APPLIED', note?: string) {
  mockExecuteWorkloadAction.mockImplementation(
    (req: WorkloadActionRequest, onUpdate: Callback, _s?: AbortSignal, onComplete?: () => void) => {
      for (const name of req.names) {
        onUpdate({ case: 'workloadStatus', value: { workloadName: name, status: 'IN_PROGRESS' } })
        onUpdate({ case: 'workloadStatus', value: { workloadName: name, status: 'SUCCESS', change: change(name), note } })
      }
      onUpdate(summary(req.names.length))
      onComplete?.()
    })
}

function cronJobsAnswer() {
  mockExecuteCronJobAction.mockImplementation(
    (req: CronJobActionRequest, onUpdate: Callback, _s?: AbortSignal, onComplete?: () => void) => {
      for (const name of req.names) onUpdate({ case: 'cronjobStatus', value: { cronjobName: name, status: 'SUCCESS' } })
      onUpdate(summary(req.names.length))
      onComplete?.()
    })
}

const nsPatches = () => mockPatchResource.mock.calls
  .map((c) => c[0] as { resourceType: string; patch: string })
  .filter((c) => c.resourceType === 'namespaces')
  .map((c) => JSON.parse(c.patch).metadata.annotations as Record<string, string | null>)

describe('namespace Suspend on Scout actions', () => {
  beforeEach(() => {
    resetMocks()
    mockExecuteWorkloadAction.mockReset()
    mockExecuteCronJobAction.mockReset()
  })

  test('marks, suspends each kind requiring a record, counts only what changed', async () => {
    workloadsAnswer((name) => (name === 'idle' ? 'NONE' : 'APPLIED'), undefined)
    cronJobsAnswer()
    const onProgress = vi.fn()

    const result = await useNamespaceAction().suspend('c1', 'team', [
      workload('web', 'deployments'), workload('idle', 'deployments'), workload('collector', 'daemonsets'),
      workload('nightly', 'cronjobs'),
    ], [], onProgress)

    expect(result).toMatchObject({ success: true, marked: true, cancelled: false, unsettled: 0 })
    expect(result.stats).toMatchObject({ deployments: 1, daemonsets: 1, cronjobs: 1 })
    const requests = mockExecuteWorkloadAction.mock.calls.map((c) => c[0] as WorkloadActionRequest)
    expect(requests.map((r) => [r.workloadType, r.names, r.suspendParams?.requireRecord]).sort()).toEqual([
      ['DAEMONSET', ['collector'], true],
      ['DEPLOYMENT', ['web', 'idle'], true],
    ])
    expect(mockExecuteCronJobAction.mock.calls[0][0]).toMatchObject({ action: 'SUSPEND', names: ['nightly'] })
    // Marked first, stats of what changed last
    expect(nsPatches()[0][ANN_SUSPENDED]).toBe('true')
    expect(JSON.parse(nsPatches().at(-1)![ANN_SUSPEND_STATS]!).deployments).toBe(1)
    expect(onProgress).toHaveBeenCalledWith({ resourceName: 'deployment/web', status: 'success', note: undefined })
  })

  test('a Suspend that continues an earlier one keeps its time and adds up its stats', async () => {
    workloadsAnswer((name) => (name === 'stuck' ? 'NONE' : 'APPLIED'))
    const earlier = { ...emptyStats(), deployments: 2, cronjobs: 1, failed: 1 }

    const result = await useNamespaceAction().suspend('c1', 'team',
      [workload('new', 'deployments'), workload('stuck', 'deployments')], [], vi.fn(), { continues: earlier })

    expect(result.stats).toMatchObject({ deployments: 1, failed: 0 })
    // The mark alone first: the earlier time and stats stay
    expect(nsPatches()[0]).toEqual({ [ANN_SUSPENDED]: 'true' })
    // Counts of both runs, failures of this one only
    expect(JSON.parse(nsPatches().at(-1)![ANN_SUSPEND_STATS]!)).toEqual(
      { ...emptyStats(), deployments: 3, cronjobs: 1, failed: 0 })
  })

  test("a group's failure lands on its rows; nothing throws", async () => {
    mockExecuteWorkloadAction.mockImplementation(
      (_req: WorkloadActionRequest, _onUpdate: Callback, _s?: AbortSignal, _done?: () => void, onError?: (e: Error) => void) =>
        onError?.(new Error('cluster unreachable')))
    const onProgress = vi.fn()

    const result = await useNamespaceAction().suspend('c1', 'team', [workload('web', 'deployments')], [], onProgress)

    expect(result).toMatchObject({ success: false, marked: true, cancelled: false })
    expect(result.errors).toEqual([{ resource: 'deployment/web', error: 'cluster unreachable' }])
    expect(onProgress).toHaveBeenCalledWith({ resourceName: 'deployment/web', status: 'error', error: 'cluster unreachable' })
  })

  test('a cancel stops before the next step; a row caught in progress is unsettled', async () => {
    const controller = new AbortController()
    mockExecuteWorkloadAction.mockImplementation((req: WorkloadActionRequest, onUpdate: Callback) => {
      onUpdate({ case: 'workloadStatus', value: { workloadName: req.names[0], status: 'IN_PROGRESS' } })
      controller.abort() // the stream never completes; the abort settles the group
    })
    cronJobsAnswer()

    const result = await useNamespaceAction().suspend('c1', 'team',
      [workload('web', 'deployments'), workload('nightly', 'cronjobs')], [], vi.fn(), { signal: controller.signal })

    expect(result).toMatchObject({ cancelled: true, marked: true, unsettled: 1 })
    expect(mockExecuteCronJobAction).not.toHaveBeenCalled()
  })

  test('a broken stream with a workload in progress: its row fails but stays unsettled', async () => {
    mockExecuteWorkloadAction.mockImplementation(
      (req: WorkloadActionRequest, onUpdate: Callback, _s?: AbortSignal, _done?: () => void, onError?: (e: Error) => void) => {
        onUpdate({ case: 'workloadStatus', value: { workloadName: req.names[0], status: 'IN_PROGRESS' } })
        onError?.(new Error('stream reset'))
      })

    const result = await useNamespaceAction().suspend('c1', 'team',
      [workload('web', 'deployments'), workload('api', 'deployments')], [], vi.fn())

    // web was in progress: its write may have gone through; api never started
    expect(result).toMatchObject({ success: false, cancelled: false, unsettled: 1 })
    expect(result.errors.map((e) => e.resource)).toEqual(['deployment/web', 'deployment/api'])
  })

  test('a cancel after the last object is no cancel', async () => {
    const controller = new AbortController()
    mockExecuteWorkloadAction.mockImplementation(
      (req: WorkloadActionRequest, onUpdate: Callback, _s?: AbortSignal, onComplete?: () => void) => {
        onUpdate({ case: 'workloadStatus', value: { workloadName: req.names[0], status: 'SUCCESS', change: 'APPLIED' } })
        onUpdate(summary(1))
        controller.abort()
        onComplete?.()
      })

    const result = await useNamespaceAction().suspend('c1', 'team', [workload('web', 'deployments')], [], vi.fn(),
      { signal: controller.signal })
    expect(result).toMatchObject({ success: true, cancelled: false })
  })

  test('a namespace that cannot be marked is not touched further', async () => {
    mockPatchResource.mockRejectedValue(new Error('forbidden'))
    const result = await useNamespaceAction().suspend('c1', 'team', [workload('web', 'deployments')], [], vi.fn())
    expect(result).toMatchObject({ success: false, marked: false })
    expect(mockExecuteWorkloadAction).not.toHaveBeenCalled()
  })
})

describe('namespace Resume on Scout actions', () => {
  beforeEach(() => {
    resetMocks()
    mockExecuteWorkloadAction.mockReset()
    mockExecuteCronJobAction.mockReset()
  })

  test('resumes without a default and removes the mark when all came back', async () => {
    workloadsAnswer(() => 'APPLIED')
    cronJobsAnswer()

    const result = await useNamespaceAction().resume('c1', 'team',
      [workload('web', 'deployments', 0), workload('nightly', 'cronjobs')], vi.fn())

    expect(result).toMatchObject({ success: true, cancelled: false })
    const request = mockExecuteWorkloadAction.mock.calls[0][0] as WorkloadActionRequest
    expect(request).toMatchObject({ action: 'RESUME', resumeParams: { defaultReplicas: undefined } })
    expect(mockExecuteCronJobAction.mock.calls[0][0]).toMatchObject({ action: 'RESUME' })
    expect(nsPatches().at(-1)).toEqual({
      [ANN_SUSPENDED]: null, 'vortilis.com/suspended-at': null, [ANN_SUSPEND_STATS]: null,
    })
  })

  test('a cancelled Resume keeps the mark and starts no CronJob', async () => {
    const controller = new AbortController()
    mockExecuteWorkloadAction.mockImplementation((req: WorkloadActionRequest, onUpdate: Callback) => {
      onUpdate({ case: 'workloadStatus', value: { workloadName: req.names[0], status: 'IN_PROGRESS' } })
      controller.abort()
    })
    cronJobsAnswer()

    const result = await useNamespaceAction().resume('c1', 'team',
      [workload('web', 'deployments', 0), workload('nightly', 'cronjobs')], vi.fn(), { signal: controller.signal })

    expect(result).toMatchObject({ cancelled: true, unsettled: 1 })
    expect(mockExecuteCronJobAction).not.toHaveBeenCalled()
    expect(nsPatches()).toHaveLength(0)
  })

  test('a failure keeps the mark', async () => {
    mockExecuteWorkloadAction.mockImplementation(
      (req: WorkloadActionRequest, onUpdate: Callback, _s?: AbortSignal, onComplete?: () => void) => {
        onUpdate({ case: 'workloadStatus', value: { workloadName: req.names[0], status: 'FAILED', errorMessage: 'conflict' } })
        onUpdate(summary(1, 1))
        onComplete?.()
      })

    const result = await useNamespaceAction().resume('c1', 'team', [workload('web', 'deployments', 0)], vi.fn())
    expect(result.success).toBe(false)
    expect(nsPatches()).toHaveLength(0)
  })
})
