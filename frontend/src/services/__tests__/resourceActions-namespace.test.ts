/**
 * resourceActions-namespace.test.ts — what namespace Suspend and Resume do
 * with the namespace mark and GitOps once their run ends:
 * - a Suspend that suspended nothing (cancelled first, or each one failed) is
 *   undone in full: the mark is cleared and GitOps comes back on;
 * - a Suspend that suspended something keeps GitOps off, cancelled or with
 *   failures; only a namespace that could not be marked restores it;
 * - Resume turns GitOps back on only with the mark cleared (run to its end
 *   without errors, or a stale mark cleared);
 * - a success's note shows on its row; a cancel that caught a workload in
 *   progress leaves the mark (its change may have gone through);
 * - a Suspend of a namespace marked already goes on with its stats; the Resume
 *   question lists only the kinds it brings back;
 * - the reload guard is held through the whole action, GitOps step included.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { BULK_PROGRESS_ID } from '@/composables/bulkProgressRun'
import { emptyGitOpsInfo, emptyStats, type SuspendResult, type SuspendUpdate } from '@/composables/namespace/types'
import { reloadHeld } from '@/lib/reloadGuard'
import { createNamespaceActions } from '../resourceActions-namespace'

const addNotification = vi.fn()
const ns = { name: 'team', namespace: '', kind: 'Namespace', clusterId: 'c1' }

const namespaceAction = {
  collectResources: vi.fn(),
  isNamespaceSuspended: vi.fn(),
  getSuspendedStats: vi.fn(),
  isGitOpsSuspended: vi.fn(),
  clearSuspendedState: vi.fn(),
  disableArgoCD: vi.fn(),
  disableFlux: vi.fn(),
  restoreGitOps: vi.fn(),
  suspend: vi.fn(),
  resume: vi.fn(),
}

function collected(withGitOps: boolean) {
  const gitops = emptyGitOpsInfo()
  if (withGitOps) {
    gitops.argocdApps = [{ name: 'app', namespace: 'argocd', autoSyncEnabled: true }]
    gitops.hasAnyGitOps = true
    gitops.hasActiveGitOps = true
  }
  return {
    stats: { ...emptyStats(), deployments: 2 },
    names: ['deployment/a', 'deployment/b'],
    workloads: [],
    cleanupItems: [],
    gitops,
    gitopsDetectionIssues: [],
  }
}

function result(over: Partial<SuspendResult> & { suspended?: number; failed?: number }): SuspendResult {
  const { suspended = 0, failed = 0, ...rest } = over
  return {
    success: failed === 0,
    stats: { ...emptyStats(), deployments: suspended, failed },
    errors: Array.from({ length: failed }, (_, i) => ({ resource: `deployment/x${i}`, error: 'conflict' })),
    cancelled: false,
    marked: true,
    ...rest,
  }
}

function actions(opts: { gitops?: boolean } = {}) {
  const dialogStore = useActionDialogsStore()
  vi.spyOn(dialogStore, 'confirm').mockResolvedValue('confirm')
  vi.spyOn(dialogStore, 'showCustomDialog').mockImplementation(async (type: string) =>
    (type === 'action.gitopsWarning' ? 'disable_argocd' : { forceCleanup: false }) as never)
  namespaceAction.collectResources.mockResolvedValue(collected(opts.gitops ?? true))
  return {
    dialogStore,
    ...createNamespaceActions({
      dialogStore,
      notifications: { addNotification } as never,
      toKeyboardRef: (() => {}) as never,
      namespaceAction: namespaceAction as never,
    }),
  }
}

const notified = () => addNotification.mock.calls.map((c) => [c[0].type, c[0].title])

describe('namespace Suspend: mark and GitOps after the run', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    for (const fn of Object.values(namespaceAction)) fn.mockReset()
    addNotification.mockReset()
    namespaceAction.disableArgoCD.mockResolvedValue({ disabled: ['app'], errors: [] })
    namespaceAction.restoreGitOps.mockResolvedValue(undefined)
    namespaceAction.clearSuspendedState.mockResolvedValue(undefined)
    namespaceAction.isNamespaceSuspended.mockResolvedValue(false) // not marked before this run
  })

  it('holds the reload guard from the GitOps step to the end of the run', async () => {
    let heldWhileDisabling = false
    namespaceAction.disableArgoCD.mockImplementation(async () => {
      heldWhileDisabling = reloadHeld()
      return { disabled: ['app'], errors: [] }
    })
    namespaceAction.suspend.mockResolvedValue(result({ suspended: 1 }))
    const { suspendNamespace } = actions()

    await suspendNamespace([ns] as never)
    expect(heldWhileDisabling).toBe(true)
    expect(reloadHeld()).toBe(false)
  })

  it('changed nothing on a namespace an earlier Suspend marked: its mark and GitOps stay', async () => {
    namespaceAction.isNamespaceSuspended.mockResolvedValue(true)
    namespaceAction.suspend.mockResolvedValue(result({ cancelled: true }))
    const { suspendNamespace } = actions()

    expect(await suspendNamespace([ns] as never)).toEqual({ success: false, cancelled: true })
    expect(namespaceAction.clearSuspendedState).not.toHaveBeenCalled()
    expect(namespaceAction.restoreGitOps).not.toHaveBeenCalled()
    const told = addNotification.mock.calls.find((c) => c[0].title === 'Suspend cancelled')![0]
    expect(told.message).toContain('nothing more was suspended; the namespace stays suspended')
  })

  it('a namespace marked already: the run goes on with its stats; a fresh one starts anew', async () => {
    const earlier = { ...emptyStats(), deployments: 5 }
    namespaceAction.suspend.mockResolvedValue(result({ suspended: 1 }))
    const { suspendNamespace } = actions()

    await suspendNamespace([ns] as never)
    expect(namespaceAction.suspend.mock.calls[0][5].continues).toBeUndefined()
    expect(namespaceAction.getSuspendedStats).not.toHaveBeenCalled()

    namespaceAction.isNamespaceSuspended.mockResolvedValue(true)
    namespaceAction.getSuspendedStats.mockResolvedValue(earlier)
    await suspendNamespace([ns] as never)
    expect(namespaceAction.suspend.mock.calls[1][5].continues).toEqual(earlier)
  })

  it('cancelled before any workload: the mark is cleared and GitOps comes back', async () => {
    namespaceAction.suspend.mockResolvedValue(result({ cancelled: true }))
    const { suspendNamespace } = actions()

    expect(await suspendNamespace([ns] as never)).toEqual({ success: false, cancelled: true })
    expect(namespaceAction.clearSuspendedState).toHaveBeenCalledWith('c1', 'team')
    expect(namespaceAction.restoreGitOps).toHaveBeenCalledWith('c1', 'team')
    expect(notified()).toContainEqual(['info', 'Suspend cancelled'])
  })

  it('each workload failed: undone in full too, and told as a failure with the errors', async () => {
    namespaceAction.suspend.mockResolvedValue(result({ failed: 2 }))
    const { suspendNamespace } = actions()

    expect(await suspendNamespace([ns] as never)).toEqual({ success: false })
    expect(namespaceAction.clearSuspendedState).toHaveBeenCalled()
    expect(namespaceAction.restoreGitOps).toHaveBeenCalled()
    const failure = addNotification.mock.calls.find((c) => c[0].title === 'Suspend failed')![0]
    expect(failure.message).toContain('deployment/x0: conflict')
  })

  it('cancelled with workloads suspended: they stay, GitOps stays off', async () => {
    namespaceAction.suspend.mockResolvedValue(result({ cancelled: true, suspended: 1 }))
    const { suspendNamespace } = actions()

    await suspendNamespace([ns] as never)
    expect(namespaceAction.clearSuspendedState).not.toHaveBeenCalled()
    expect(namespaceAction.restoreGitOps).not.toHaveBeenCalled()
    expect(notified()).toContainEqual(['warning', 'Suspend cancelled'])
  })

  it('a cancel with errors is told as an error naming them', async () => {
    namespaceAction.suspend.mockResolvedValue(result({ cancelled: true, suspended: 1, failed: 1 }))
    const { suspendNamespace } = actions()

    await suspendNamespace([ns] as never)
    const told = addNotification.mock.calls.find((c) => c[0].title === 'Suspend cancelled')![0]
    expect(told.type).toBe('error')
    expect(told.message).toContain('deployment/x0: conflict')
  })

  it('a partial failure keeps GitOps off with what was suspended', async () => {
    namespaceAction.suspend.mockResolvedValue(result({ suspended: 1, failed: 1 }))
    const { suspendNamespace } = actions()

    expect(await suspendNamespace([ns] as never)).toEqual({ success: false })
    expect(namespaceAction.restoreGitOps).not.toHaveBeenCalled()
    expect(namespaceAction.clearSuspendedState).not.toHaveBeenCalled()
    expect(notified()).toContainEqual(['warning', 'Partial suspend'])
  })

  it('a namespace that could not be marked restores GitOps', async () => {
    namespaceAction.suspend.mockResolvedValue(result({
      success: false, marked: false, errors: [{ resource: 'team', error: 'Failed to mark namespace: forbidden' }],
    }))
    const { suspendNamespace } = actions()

    await suspendNamespace([ns] as never)
    expect(namespaceAction.restoreGitOps).toHaveBeenCalled()
    expect(namespaceAction.clearSuspendedState).not.toHaveBeenCalled()
    expect(notified()).toContainEqual(['error', 'Suspend failed'])
  })

  it("a success's note shows on its row", async () => {
    namespaceAction.suspend.mockImplementation(async (...args: unknown[]) => {
      const onProgress = args[4] as (u: SuspendUpdate) => void
      onProgress({ resourceName: 'deployment/a', status: 'success', note: 'already at 0' })
      return result({ suspended: 2 })
    })
    const { dialogStore, suspendNamespace } = actions({ gitops: false })

    await suspendNamespace([ns] as never)
    const row = dialogStore.getBulkProgress(BULK_PROGRESS_ID)!.items!.find((i) => i.name === 'deployment/a')!
    expect([row.status, row.message]).toEqual(['done', 'already at 0'])
  })

  it('a cancel that caught a workload in progress is no empty Suspend: the mark stays', async () => {
    namespaceAction.suspend.mockResolvedValue(result({ cancelled: true, unsettled: 1 }))
    const { suspendNamespace } = actions()

    await suspendNamespace([ns] as never)
    expect(namespaceAction.clearSuspendedState).not.toHaveBeenCalled()
    expect(namespaceAction.restoreGitOps).not.toHaveBeenCalled()
    expect(notified()).toContainEqual(['warning', 'Suspend cancelled'])
  })
})

describe('namespace Resume: GitOps only with the mark cleared', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    for (const fn of Object.values(namespaceAction)) fn.mockReset()
    addNotification.mockReset()
    namespaceAction.restoreGitOps.mockResolvedValue(undefined)
    namespaceAction.isGitOpsSuspended.mockResolvedValue(true)
  })

  it('all came back but the mark stayed: told so, GitOps stays off', async () => {
    namespaceAction.resume.mockResolvedValue(result({
      suspended: 2, success: false, errors: [{ resource: 'team', error: "Failed to clear the namespace's mark: forbidden" }],
    }))
    const { resumeNamespace } = actions()

    expect(await resumeNamespace([ns] as never)).toEqual({ success: false })
    expect(namespaceAction.restoreGitOps).not.toHaveBeenCalled()
    const told = addNotification.mock.calls.find((c) => c[0].title === 'Namespace resumed')![0]
    expect([told.type, told.message]).toEqual([
      'warning', expect.stringContaining("the namespace's mark could not be cleared"),
    ])
  })

  it('the question lists only the kinds it brings back', async () => {
    namespaceAction.resume.mockResolvedValue(result({ suspended: 2 }))
    const { resumeNamespace, dialogStore } = actions()

    await resumeNamespace([ns] as never)
    const asked = vi.mocked(dialogStore.confirm).mock.calls[0][0].message
    expect(asked).toContain('• 2 Deployment(s)\n')
    expect(asked).not.toMatch(/StatefulSet|CronJob|DaemonSet|ReplicaSet/)
  })

  it('run to its end: GitOps comes back on', async () => {
    namespaceAction.resume.mockResolvedValue(result({ suspended: 2 }))
    const { resumeNamespace } = actions()

    expect(await resumeNamespace([ns] as never)).toEqual({ success: true })
    expect(namespaceAction.restoreGitOps).toHaveBeenCalledWith('c1', 'team')
  })

  it('with failures: GitOps stays off, the notification says so', async () => {
    namespaceAction.resume.mockResolvedValue(result({ suspended: 1, failed: 1 }))
    const { resumeNamespace } = actions()

    expect(await resumeNamespace([ns] as never)).toEqual({ success: false })
    expect(namespaceAction.restoreGitOps).not.toHaveBeenCalled()
    const told = addNotification.mock.calls.find((c) => c[0].title === 'Partial resume')![0]
    expect(told.message).toContain('GitOps stays off')
  })

  it('cancelled: GitOps stays off', async () => {
    namespaceAction.resume.mockResolvedValue(result({ cancelled: true, suspended: 1 }))
    const { resumeNamespace } = actions()

    expect(await resumeNamespace([ns] as never)).toEqual({ success: false, cancelled: true })
    expect(namespaceAction.restoreGitOps).not.toHaveBeenCalled()
  })

  it('a stale mark cleared brings GitOps back on', async () => {
    namespaceAction.isNamespaceSuspended.mockResolvedValue(true)
    const { resumeNamespace } = actions()
    // No suspended workload left (actions() collects two by default)
    namespaceAction.collectResources.mockResolvedValue({ ...collected(false), stats: emptyStats(), names: [] })

    expect(await resumeNamespace([ns] as never)).toEqual({ success: true })
    expect(namespaceAction.clearSuspendedState).toHaveBeenCalledWith('c1', 'team')
    expect(namespaceAction.restoreGitOps).toHaveBeenCalledWith('c1', 'team')
  })
})
