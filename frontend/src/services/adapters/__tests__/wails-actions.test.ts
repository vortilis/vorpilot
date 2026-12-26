/**
 * wails-actions.test.ts — Wails-half parity twin of grpcWeb-actions.test.ts.
 *
 * The grpcWeb half is locked by grpcWeb-actions.test.ts; this asserts the Wails
 * half of the same contract (Wails/gRPC-Web parity):
 *  - applyManifest threads the `mode` arg through the ScoutBackend.ApplyManifest
 *    binding (omitted → '' so Go defaults to SERVER_SIDE_APPLY) and surfaces the
 *    response conflicts[] aggregate.
 *  - patchResource forwards the request to ScoutBackend.PatchResource and maps the
 *    response to { object, resourceVersion } ONLY (no success/errorMessage).
 *
 * The Wails Go bindings + runtime are auto-generated (gitignored); they are mocked
 * here so the delegation/mapping logic can run in isolation.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'

const ApplyManifest = vi.fn()
const PatchResource = vi.fn()
const CancelWorkloadAction = vi.fn().mockResolvedValue(undefined)
const ExecuteCronJobAction = vi.fn<(...args: unknown[]) => Promise<void>>(() => new Promise<void>(() => {}))
const CancelCronJobAction = vi.fn().mockResolvedValue(undefined)
const ExecuteJobAction = vi.fn<(...args: unknown[]) => Promise<void>>(() => new Promise<void>(() => {}))
const CancelJobAction = vi.fn().mockResolvedValue(undefined)
const EventsOn = vi.fn((_name: string, _cb: unknown) => () => {})
// Never settles: the operation runs until it is cancelled.
const ExecuteWorkloadAction = vi.fn<(...args: unknown[]) => Promise<void>>(() => new Promise<void>(() => {}))

// EventsOn returns the listener's removal, as the runtime does.
vi.mock('../../../../wailsjs/runtime/runtime', () => ({
  EventsOn: (name: string, cb: unknown) => EventsOn(name, cb),
}))

vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  ExecuteNodeAction: vi.fn(),
  CancelNodeAction: vi.fn(),
  ExecuteCronJobAction: (...a: unknown[]) => ExecuteCronJobAction(...a),
  CancelCronJobAction: (...a: unknown[]) => CancelCronJobAction(...a),
  ExecuteJobAction: (...a: unknown[]) => ExecuteJobAction(...a),
  CancelJobAction: (...a: unknown[]) => CancelJobAction(...a),
  ExecuteBulkAction: vi.fn(),
  CancelBulkAction: vi.fn(),
  CancelWorkloadAction: (...a: unknown[]) => CancelWorkloadAction(...a),
  ExecuteWorkloadAction: (...a: unknown[]) => ExecuteWorkloadAction(...a),
  GetManifest: vi.fn(),
  ApplyManifest: (...a: unknown[]) => ApplyManifest(...a),
  PatchResource: (...a: unknown[]) => PatchResource(...a),
  GetResource: vi.fn(),
  ListResources: vi.fn(),
}))

import { applyManifest, executeCronJobAction, executeJobAction, executeWorkloadAction, patchResource } from '../wails-actions'

describe('wails-actions CronJob and Job sessions', () => {
  it('each CronJob call has a session of its own: its events, its cancel', () => {
    EventsOn.mockClear()
    const controller = new AbortController()
    executeCronJobAction({ clusterId: 'c1', namespace: 'a', action: 'SUSPEND', names: ['x'] }, () => {}, controller.signal)
    executeCronJobAction({ clusterId: 'c1', namespace: 'b', action: 'SUSPEND', names: ['y'] }, () => {})

    const sessions = ExecuteCronJobAction.mock.calls.slice(-2).map((c) => (c[0] as { sessionId: string }).sessionId)
    expect(new Set(sessions).size).toBe(2)
    const statusEvents = EventsOn.mock.calls.map((c) => c[0]).filter((n) => n.startsWith('cronjob-action-status:'))
    expect(statusEvents).toEqual(sessions.map((s) => `cronjob-action-status:${s}`))

    controller.abort()
    expect(CancelCronJobAction).toHaveBeenCalledWith(sessions[0])
    expect(CancelCronJobAction).not.toHaveBeenCalledWith(sessions[1])
  })

  it('a Job call aborted before it starts never reaches the backend', () => {
    ExecuteJobAction.mockClear()
    const controller = new AbortController()
    controller.abort()
    executeJobAction({ clusterId: 'c1', namespace: 'a', action: 'RETRIGGER', names: ['j'] }, () => {}, controller.signal)
    expect(ExecuteJobAction).not.toHaveBeenCalled()
  })

  it('a finished CronJob call leaves no listener on its signal', () => {
    EventsOn.mockClear()
    CancelCronJobAction.mockClear()
    const controller = new AbortController()
    const onComplete = vi.fn()
    executeCronJobAction({ clusterId: 'c1', namespace: 'a', action: 'TRIGGER', names: ['x'] }, () => {}, controller.signal, onComplete)
    const summary = EventsOn.mock.calls.find((c) => c[0].startsWith('cronjob-action-summary:'))!
    ;(summary[1] as (s: unknown) => void)({ totalTargets: 1, successful: 1, failed: 0, failedTargets: [] })
    expect(onComplete).toHaveBeenCalledTimes(1)

    // The signal lives on (the dialog's, for the other groups): its abort no
    // longer reaches this finished session.
    controller.abort()
    expect(CancelCronJobAction).not.toHaveBeenCalled()
  })

  it('a long Job call has no time limit of its own', () => {
    vi.useFakeTimers()
    try {
      const onError = vi.fn()
      executeJobAction({ clusterId: 'c1', namespace: 'a', action: 'RETRIGGER', names: ['j'] }, () => {}, undefined, undefined, onError)
      vi.advanceTimersByTime(10 * 60_000)
      expect(onError).not.toHaveBeenCalled()
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('wails-actions executeWorkloadAction cancel', () => {
  it('an abort cancels the operation in the backend under its session', async () => {
    const controller = new AbortController()
    executeWorkloadAction(
      { clusterId: 'c1', namespace: 'ns', workloadType: 'DEPLOYMENT', action: 'SCALE', names: ['web'], scaleParams: { replicas: 0 } },
      () => {},
      controller.signal
    )
    // The binding is imported lazily; let it run.
    await vi.waitFor(() => expect(ExecuteWorkloadAction).toHaveBeenCalledTimes(1))
    const sessionId = (ExecuteWorkloadAction.mock.calls[0][0] as { sessionId: string }).sessionId

    controller.abort()
    expect(CancelWorkloadAction).toHaveBeenCalledWith(sessionId)
  })

  it('passes the Suspend and Resume params to the backend', async () => {
    ExecuteWorkloadAction.mockClear()
    executeWorkloadAction(
      { clusterId: 'c1', namespace: 'ns', workloadType: 'DAEMONSET', action: 'SUSPEND', names: ['collector'], suspendParams: { requireRecord: true } },
      () => {}
    )
    executeWorkloadAction(
      { clusterId: 'c1', namespace: 'ns', workloadType: 'DEPLOYMENT', action: 'RESUME', names: ['web'], resumeParams: { defaultReplicas: 2 } },
      () => {}
    )
    executeWorkloadAction(
      { clusterId: 'c1', namespace: 'ns', workloadType: 'DEPLOYMENT', action: 'RESUME', names: ['web'], resumeParams: { defaultReplicas: 0 } },
      () => {}
    )
    await vi.waitFor(() => expect(ExecuteWorkloadAction).toHaveBeenCalledTimes(3))
    expect(ExecuteWorkloadAction.mock.calls[0][0]).toMatchObject({ action: 'SUSPEND', suspendParams: { requireRecord: true } })
    expect(ExecuteWorkloadAction.mock.calls[1][0]).toMatchObject({ action: 'RESUME', resumeParams: { defaultReplicas: 2 } })
    // 0 is a value, not "unset"
    expect(ExecuteWorkloadAction.mock.calls[2][0]).toMatchObject({ resumeParams: { defaultReplicas: 0 } })
  })

  it('an operation aborted before it starts never reaches the backend', () => {
    ExecuteWorkloadAction.mockClear()
    const controller = new AbortController()
    controller.abort()
    executeWorkloadAction(
      { clusterId: 'c1', namespace: 'ns', workloadType: 'DEPLOYMENT', action: 'SCALE', names: ['web'], scaleParams: { replicas: 0 } },
      () => {},
      controller.signal
    )
    expect(ExecuteWorkloadAction).not.toHaveBeenCalled()
  })
})

describe('wails-actions applyManifest mode threading', () => {
  beforeEach(() => {
    ApplyManifest.mockReset()
    localStorage.clear()
    ApplyManifest.mockResolvedValue({
      success: true,
      status: 'SUCCESS',
      conflicts: [{ fieldPath: 'spec.replicas', manager: 'hpa' }],
    })
  })

  it('threads mode:UPDATE into the ScoutBackend.ApplyManifest binding', async () => {
    await applyManifest({ clusterId: 'c', manifest: 'm', mode: 'UPDATE' })
    // positional binding signature: (clusterId, manifest, dryRun, force, mode, fromExport, removeMissing, confirmed)
    expect(ApplyManifest).toHaveBeenCalledWith('c', 'm', false, false, 'UPDATE', false, false, [])
    await applyManifest({ clusterId: 'c', manifest: 'm', mode: 'UPDATE', fromExport: true })
    expect(ApplyManifest).toHaveBeenLastCalledWith('c', 'm', false, false, 'UPDATE', true, false, [])
    const confirmed = [{ documentIndex: 0, digest: 'd' }]
    await applyManifest({ clusterId: 'c', manifest: 'm', removeMissing: true, confirmed })
    expect(ApplyManifest).toHaveBeenLastCalledWith('c', 'm', false, false, '', false, true, confirmed)
  })

  it('omitted mode → empty string (Go defaults to SERVER_SIDE_APPLY)', async () => {
    await applyManifest({ clusterId: 'c', manifest: 'm' })
    expect(ApplyManifest.mock.calls[0][4]).toBe('')
  })

  it('surfaces aggregate conflicts[] from the response', async () => {
    const res = await applyManifest({ clusterId: 'c', manifest: 'm', mode: 'UPDATE' })
    expect(res.conflicts).toEqual([{ fieldPath: 'spec.replicas', manager: 'hpa' }])
  })

  it('defaults conflicts[] to [] when the binding omits it', async () => {
    ApplyManifest.mockResolvedValueOnce({ success: true, status: 'UNCHANGED' })
    const res = await applyManifest({ clusterId: 'c', manifest: 'm' })
    expect(res.conflicts).toEqual([])
  })

  // Go puts "reason" into a result only when Scout set one, so a document
  // without a Kubernetes status reads undefined — as on the gRPC-Web path.
  it('passes the per-document reason through; absent stays undefined', async () => {
    ApplyManifest.mockResolvedValueOnce({
      success: true,
      status: 'PARTIAL_SUCCESS',
      results: [
        { documentIndex: 0, kind: 'Pod', name: 'a', status: 'FAILED', reason: 'Forbidden' },
        { documentIndex: 1, kind: 'Pod', name: 'b', status: 'FAILED' },
      ],
    })
    const res = await applyManifest({ clusterId: 'c', manifest: 'm' })
    expect(res.results?.[0].reason).toBe('Forbidden')
    expect(res.results?.[1].reason).toBeUndefined()
  })
})

describe('wails-actions patchResource', () => {
  beforeEach(() => {
    PatchResource.mockReset()
    localStorage.clear()
    PatchResource.mockResolvedValue({ object: { spec: { replicas: 3 } }, resourceVersion: '42' })
  })

  it('forwards the request to ScoutBackend.PatchResource and maps to {object,resourceVersion} only', async () => {
    const res = await patchResource({
      clusterId: 'c',
      namespace: 'n',
      resourceType: 'deployments',
      name: 'd',
      patchType: 'MERGE',
      patch: '{"spec":{"replicas":3}}',
    })

    // Response carries ONLY object + resourceVersion.
    expect(Object.keys(res).sort()).toEqual(['object', 'resourceVersion'])
    expect(res.object).toEqual({ spec: { replicas: 3 } })
    expect(res.resourceVersion).toBe('42')

    // patchType is forwarded as the string token (Go maps via mapPatchType).
    expect(PatchResource).toHaveBeenCalledWith(
      'c',
      'n',
      'deployments',
      'd',
      'MERGE',
      '{"spec":{"replicas":3}}',
      false,
    )
  })

  it('defaults object to {} when the binding returns no object', async () => {
    PatchResource.mockResolvedValueOnce({ resourceVersion: '7' })
    const res = await patchResource({
      clusterId: 'c',
      namespace: 'n',
      resourceType: 'deployments',
      name: 'd',
      patchType: 'MERGE',
      patch: '{}',
    })
    expect(res.object).toEqual({})
    expect(res.resourceVersion).toBe('7')
  })
})
