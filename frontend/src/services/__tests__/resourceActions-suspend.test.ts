/**
 * resourceActions-suspend.test.ts — Suspend and Resume of workloads:
 * - Suspend asks first, as a warning for workloads in a protected namespace;
 * - a row's note ("already at 0"…) shows on its progress row and, for one
 *   workload, in the notification; failures are named with their reason;
 * - the notification counts only the workloads changed, names those left as
 *   they were apart, and says so when nothing changed;
 * - Resume takes the dialog's count for workloads with nothing recorded, and a
 *   cancelled dialog runs nothing.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { BULK_PROGRESS_ID } from '@/composables/bulkProgressRun'
import { createSuspendActions, RESUME_WORKLOADS_DIALOG } from '../resourceActions-suspend'

const executeSuspend = vi.fn()
const executeResume = vi.fn()
const addNotification = vi.fn()

const resource = (name: string, namespace = 'web', kind = 'Deployment') => ({ name, namespace, kind, clusterId: 'c1' })

function actions() {
  const dialogStore = useActionDialogsStore()
  const confirm = vi.spyOn(dialogStore, 'confirm').mockResolvedValue('confirm')
  return {
    dialogStore,
    confirm,
    ...createSuspendActions({
      dialogStore,
      notifications: { addNotification } as never,
      workloadAction: { executeSuspend, executeResume } as never,
      toKeyboardRef: (r) => ({
        uid: '', clusterId: r.clusterId, namespace: r.namespace, name: r.name,
        resourceType: r.kind === 'DaemonSet' ? 'apps.daemonsets' : 'apps.deployments',
      }),
    }),
  }
}

const notices = () => addNotification.mock.calls.map((c) => [c[0].type, c[0].title, c[0].message])

describe('workload Suspend and Resume', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    executeSuspend.mockReset()
    executeResume.mockReset()
    addNotification.mockReset()
  })

  it('one workload left as it was: the note goes into the notification, nothing counts as suspended', async () => {
    executeSuspend.mockImplementation(async (_refs: unknown, onUpdate: (u: unknown, t: unknown) => void) => {
      onUpdate({ case: 'workloadStatus', value: { workloadName: 'api', status: 'SUCCESS', note: 'already at 0', change: 'NONE' } },
        { namespace: 'web', resourceType: 'apps.deployments' })
      return { totalTargets: 1, successful: 1, failed: 0, failedTargets: [] }
    })
    const { suspendWorkload, confirm } = actions()

    expect(await suspendWorkload([resource('api')] as never)).toEqual({ success: true })
    expect(confirm.mock.calls[0][0]).toMatchObject({ warning: true, danger: false, confirmLabel: 'Suspend' })
    expect(notices()).toEqual([['info', 'Nothing to suspend', 'api (already at 0)']])
  })

  it('counts only the workloads changed and names those left as they were', async () => {
    executeResume.mockImplementation(async (_refs: unknown, _n: number, onUpdate: (u: unknown, t: unknown) => void) => {
      const target = { namespace: 'web', resourceType: 'apps.deployments' }
      onUpdate({ case: 'workloadStatus', value: { workloadName: 'api', status: 'SUCCESS', change: 'APPLIED' } }, target)
      onUpdate({ case: 'workloadStatus', value: { workloadName: 'db', status: 'SUCCESS', note: 'nothing recorded; started with 2', change: 'APPLIED' } }, target)
      onUpdate({ case: 'workloadStatus', value: { workloadName: 'web', status: 'SUCCESS', note: 'already running', change: 'NONE' } }, target)
      return { totalTargets: 3, successful: 3, failed: 0, failedTargets: [] }
    })
    const { resumeWorkload, dialogStore } = actions()

    const resumed = resumeWorkload([resource('api'), resource('db'), resource('web')] as never)
    dialogStore.resolveCustomDialog(RESUME_WORKLOADS_DIALOG, { defaultReplicas: 2 })
    expect(await resumed).toEqual({ success: true })
    expect(notices()).toEqual([[
      'success', '2 workload(s) resumed',
      'api, db (nothing recorded; started with 2); left as they were: web (already running)',
    ]])
  })

  it('a protected namespace makes the question a warning naming it', async () => {
    executeSuspend.mockResolvedValue({ totalTargets: 1, successful: 1, failed: 0, failedTargets: [] })
    const { suspendWorkload, confirm } = actions()
    await suspendWorkload([resource('kube-proxy', 'kube-system', 'DaemonSet')] as never)

    const asked = confirm.mock.calls[0][0]
    expect(asked.danger).toBe(true)
    expect(asked.message).toContain('System workloads in kube-system')
    expect(asked.kubectlCommands?.[0]).toContain('never-match')
  })

  it('several workloads: notes on their rows, failures named with their reason', async () => {
    executeSuspend.mockImplementation(async (_refs: unknown, onUpdate: (u: unknown, t: unknown) => void) => {
      const target = { namespace: 'web', resourceType: 'apps.deployments' }
      onUpdate({ case: 'workloadStatus', value: { workloadName: 'api', status: 'SUCCESS', note: 'count not recorded', change: 'UNRECORDED' } }, target)
      onUpdate({ case: 'workloadStatus', value: { workloadName: 'db', status: 'FAILED', errorMessage: 'forbidden' } }, target)
      return { totalTargets: 2, successful: 1, failed: 1, failedTargets: ['db'] }
    })
    const { suspendWorkload, dialogStore } = actions()

    expect(await suspendWorkload([resource('api'), resource('db')] as never)).toEqual({ success: false })
    const rows = dialogStore.getBulkProgress(BULK_PROGRESS_ID)!.items!.map((i) => [i.name, i.status, i.message])
    expect(rows).toEqual([['api', 'done', 'count not recorded'], ['db', 'error', 'forbidden']])
    expect(notices()).toEqual([
      ['success', 'Workload suspended', 'api (count not recorded)'],
      ['error', '1 suspend(s) failed', 'db: forbidden'],
    ])
  })

  it('Resume passes the dialog count; a cancelled dialog runs nothing', async () => {
    executeResume.mockResolvedValue({ totalTargets: 1, successful: 1, failed: 0, failedTargets: [] })
    const { resumeWorkload, dialogStore } = actions()

    const cancelled = resumeWorkload([resource('api')] as never)
    expect(dialogStore.getCustomDialog(RESUME_WORKLOADS_DIALOG)?.open).toBe(true)
    dialogStore.closeCustomDialog(RESUME_WORKLOADS_DIALOG)
    expect(await cancelled).toEqual({ success: false, cancelled: true })
    expect(executeResume).not.toHaveBeenCalled()

    const resumed = resumeWorkload([resource('api')] as never)
    dialogStore.resolveCustomDialog(RESUME_WORKLOADS_DIALOG, { defaultReplicas: 3 })
    expect(await resumed).toEqual({ success: true })
    expect(executeResume.mock.calls[0][1]).toBe(3)
  })
})
