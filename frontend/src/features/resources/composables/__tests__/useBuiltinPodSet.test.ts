/**
 * useBuiltinPodSet.test.ts — the deploy / undeploy helpers of the built-in
 * templates: prepare per mode and identity, the Terminating namespace
 * check, pod inspection, the `-chk` probe that guards recreation, recreation
 * with its wait and timeout, and the dialogs (no access, apply failures).
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { ref } from 'vue'

const getResource = vi.fn()
const applyManifest = vi.fn()
const executeDelete = vi.fn()
const confirm = vi.fn()
const warningSpy = vi.fn()
const identity = ref<'unknown' | 'anonymous' | 'user'>('anonymous')
const context = { namespace: 'team-a' as string | null }
const session = { user: '' }

vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ getResource, applyManifest }) }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => ({ warning: warningSpy }) }))
vi.mock('@/composables/useBulkAction', () => ({ useBulkAction: () => ({ executeDelete }) }))
vi.mock('@/composables/useIdentityState', () => ({ useIdentityState: () => identity }))
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm, confirmWithCheckbox }) }))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => context }))
vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => ({ isNamespaced: (rt: string) => !['namespaces', 'clusterrolebindings'].includes(rt) }),
}))
vi.mock('@/composables/useIdentity', () => ({ useIdentity: () => ({ get value() { return session } }) }))
const showDeployDryRunErrors = vi.fn()
const confirmWithCheckbox = vi.fn()
vi.mock('@/composables/yamlEditor/useDeployValidation', () => ({
  useDeployValidation: () => ({ checkNamespaceWarnings: () => [], showNamespaceWarnings: vi.fn(), showDeployDryRunErrors }),
}))

import {
  useBuiltinPodSet,
  rbOnlyForbidden,
  forbiddenHintLine,
  FORBIDDEN_HINT,
  BUILTIN_DELETE_PARAMS,
  type RecreatePlan,
} from '../useBuiltinPodSet'
import { __resetShellPodIdForTests } from '@/features/resources/utils/shellPodRender'
import type { ResourceApplyResult } from '@/services/adapters/types'

const SHELL = `apiVersion: v1
kind: ServiceAccount
metadata:
  name: vorp-shell
---
apiVersion: v1
kind: Pod
metadata:
  name: vorp-shell
spec:
  serviceAccountName: vorp-shell
`
const NODE = `apiVersion: v1
kind: Namespace
metadata:
  name: vorp-debug
---
apiVersion: v1
kind: Pod
metadata:
  name: debug-pod
  namespace: vorp-debug
`

const res = (kind: string, status: string, reason?: string): ResourceApplyResult => ({
  documentIndex: 0, apiVersion: 'v1', kind, name: kind.toLowerCase(), namespace: 'ns', status, reason, errorMessage: 'x',
})

const planOf = (pods: RecreatePlan['pods'], existing: string[]): RecreatePlan => ({ pods, existing: new Set(existing), deleting: [] })

beforeEach(() => {
  for (const m of [getResource, applyManifest, executeDelete, confirm, warningSpy, showDeployDryRunErrors, confirmWithCheckbox]) m.mockReset()
  identity.value = 'anonymous'
  context.namespace = 'team-a'
  session.user = ''
  localStorage.clear()
  __resetShellPodIdForTests()
})
afterEach(() => vi.useRealTimers())

describe('pure helpers', () => {
  it('rbOnlyForbidden: only RoleBinding Forbidden failures', () => {
    expect(rbOnlyForbidden([res('RoleBinding', 'FAILED', 'Forbidden')])).toBe(true)
    expect(rbOnlyForbidden([res('RoleBinding', 'FAILED', 'Forbidden'), res('Pod', 'FAILED', 'Forbidden')])).toBe(false)
    expect(rbOnlyForbidden([res('RoleBinding', 'FAILED', 'Invalid')])).toBe(false)
    expect(rbOnlyForbidden([])).toBe(false)
  })

  it('forbiddenHintLine: Node with a Forbidden failure only', () => {
    expect(forbiddenHintLine('node', [res('Pod', 'FAILED', 'Forbidden')])).toBe(FORBIDDEN_HINT)
    expect(forbiddenHintLine('node', [res('Pod', 'FAILED', 'Invalid')])).toBeUndefined()
    expect(forbiddenHintLine('shell', [res('Pod', 'FAILED', 'Forbidden')])).toBeUndefined()
  })
})

describe('prepare', () => {
  it('Node: the content as is', () => {
    expect(useBuiltinPodSet().prepare('node', NODE)).toEqual({ ok: true, manifest: NODE })
  })

  it('Shell: refused while the identity is unknown, before touching the namespace', () => {
    identity.value = 'unknown'
    context.namespace = null
    expect(useBuiltinPodSet().prepare('shell', SHELL)).toEqual({ ok: false, reason: 'session' })
  })

  it('Shell: refused without a namespace', () => {
    context.namespace = null
    expect(useBuiltinPodSet().prepare('shell', SHELL)).toEqual({ ok: false, reason: 'namespace' })
  })

  it('Shell: rendered under the user\'s name with the owner annotation', () => {
    identity.value = 'user'
    session.user = 'alice@corp.com'
    const out = useBuiltinPodSet().prepare('shell', SHELL)
    expect(out.ok).toBe(true)
    if (!out.ok) return
    expect(out.manifest).toMatch(/name: vorp-shell-alice-corp-com-[0-9a-f]{6}/)
    expect(out.manifest).toContain('namespace: team-a')
    expect(out.manifest).toContain('vorpilot.io/owner: alice@corp.com')
  })

  it('warnSkipped names the reason', () => {
    const set = useBuiltinPodSet()
    set.warnSkipped('namespace')
    set.warnSkipped('session')
    expect(warningSpy.mock.calls.map((c) => c[0])).toEqual(['Select a namespace', 'Session is loading'])
  })
})

describe('checkNamespacesNotTerminating', () => {
  it('stops with a warning while a Namespace of the set is being deleted', async () => {
    getResource.mockResolvedValue({ object: { status: { phase: 'Terminating' } } })
    expect(await useBuiltinPodSet().checkNamespacesNotTerminating(NODE, 'c1')).toBe(false)
    expect(warningSpy).toHaveBeenCalledWith('Namespace is still being deleted', expect.stringContaining('vorp-debug'))
  })

  it('passes an active, missing or unreadable namespace', async () => {
    const set = useBuiltinPodSet()
    getResource.mockResolvedValueOnce({ object: { status: { phase: 'Active' } } })
    expect(await set.checkNamespacesNotTerminating(NODE, 'c1')).toBe(true)
    getResource.mockRejectedValueOnce(new Error('forbidden: cannot get namespaces'))
    expect(await set.checkNamespacesNotTerminating(NODE, 'c1')).toBe(true)
    expect(warningSpy).not.toHaveBeenCalled()
  })

  it('reads nothing for a set without a Namespace', async () => {
    expect(await useBuiltinPodSet().checkNamespacesNotTerminating(SHELL, 'c1')).toBe(true)
    expect(getResource).not.toHaveBeenCalled()
  })
})

describe('inspectPods / terminated', () => {
  it('reports existence and phase; a failed read counts as absent', async () => {
    getResource.mockResolvedValueOnce({ object: { status: { phase: 'Failed' } } })
    const set = useBuiltinPodSet()
    const pods = await set.inspectPods(NODE, 'c1')
    expect(pods).toEqual([{ name: 'debug-pod', namespace: 'vorp-debug', exists: true, phase: 'Failed', deleting: false }])
    expect(set.terminated(pods)).toEqual([{ name: 'debug-pod', namespace: 'vorp-debug' }])

    getResource.mockRejectedValueOnce(new Error('pods "debug-pod" not found'))
    const gone = await set.inspectPods(NODE, 'c1')
    expect(gone[0].exists).toBe(false)
    expect(set.terminated(gone)).toEqual([])
  })

  it('a running pod is not terminated', () => {
    const set = useBuiltinPodSet()
    expect(set.terminated([{ name: 'p', namespace: 'n', exists: true, phase: 'Running' }])).toEqual([])
  })

  it('sees a pod being deleted, and does not plan to recreate it', async () => {
    getResource.mockResolvedValue({ object: { metadata: { deletionTimestamp: '2026-10-11T12:00:00Z' }, status: { phase: 'Failed' } } })
    const set = useBuiltinPodSet()
    const pods = await set.inspectPods(NODE, 'c1')
    expect(pods[0].deleting).toBe(true)
    expect(set.terminated(pods)).toEqual([])
    const plan = await set.planRecreation(NODE, 'c1')
    expect(plan.deleting).toEqual([{ name: 'debug-pod', namespace: 'vorp-debug' }])
    expect(plan.pods.size).toBe(0)
  })
})

describe('checkRecreatable', () => {
  it('dry-runs the Pod alone as a create under <name>-chk', async () => {
    applyManifest.mockResolvedValue({ results: [res('Pod', 'SUCCESS')] })
    expect(await useBuiltinPodSet().checkRecreatable(NODE, 'c1', 'debug-pod')).toBe(true)
    const req = applyManifest.mock.calls[0][0]
    expect(req).toMatchObject({ clusterId: 'c1', dryRun: true, force: false })
    expect(req.manifest).toContain('name: debug-pod-chk')
    expect(req.manifest).not.toContain('kind: Namespace')
  })

  it('a failing probe means a real error in the spec', async () => {
    applyManifest.mockResolvedValue({ results: [res('Pod', 'FAILED', 'Invalid')] })
    expect(await useBuiltinPodSet().checkRecreatable(NODE, 'c1', 'debug-pod')).toBe(false)
    applyManifest.mockRejectedValue(new Error('unavailable'))
    expect(await useBuiltinPodSet().checkRecreatable(NODE, 'c1', 'debug-pod')).toBe(false)
    expect(await useBuiltinPodSet().checkRecreatable(NODE, 'c1', 'missing')).toBe(false)
  })
})

describe('planRecreation / settleFailures', () => {
  const invalidPod = res('Pod', 'FAILED', 'Invalid')

  it('plans the ended Pods and remembers the existing ones', async () => {
    getResource.mockResolvedValue({ object: { status: { phase: 'Succeeded' } } })
    const plan = await useBuiltinPodSet().planRecreation(NODE, 'c1')
    expect([...plan.existing]).toEqual(['vorp-debug/debug-pod'])
    expect([...plan.pods.values()]).toEqual([{ name: 'debug-pod', namespace: 'vorp-debug', reason: 'terminated' }])
  })

  it('drops an Invalid of a Pod recreated anyway, keeps other failures', async () => {
    const set = useBuiltinPodSet()
    const plan = planOf(new Map([['ns/pod', { name: 'pod', namespace: 'ns', reason: 'terminated' as const }]]), ['ns/pod'])
    const forbidden = res('Pod', 'FAILED', 'Forbidden')
    expect(await set.settleFailures(plan, [invalidPod, forbidden], NODE, 'c1')).toEqual([forbidden])
    expect(applyManifest).not.toHaveBeenCalled()
  })

  it('an existing Invalid Pod joins the plan only when it passes as new', async () => {
    const set = useBuiltinPodSet()
    const manifest = NODE.replace('name: debug-pod', 'name: pod').replace('namespace: vorp-debug\n', 'namespace: ns\n')
    const plan = planOf(new Map(), ['ns/pod'])

    applyManifest.mockResolvedValueOnce({ results: [res('Pod', 'SUCCESS')] })
    expect(await set.settleFailures(plan, [invalidPod], manifest, 'c1')).toEqual([])
    expect(plan.pods.get('ns/pod')).toEqual({ name: 'pod', namespace: 'ns', reason: 'spec changed' })

    const fresh = planOf(new Map(), ['ns/pod'])
    applyManifest.mockResolvedValueOnce({ results: [res('Pod', 'FAILED', 'Invalid')] })
    expect(await set.settleFailures(fresh, [invalidPod], manifest, 'c1')).toEqual([invalidPod])
    expect(fresh.pods.size).toBe(0)
  })

  it('an Invalid Pod that does not exist yet is a plain failure', async () => {
    const plan = planOf(new Map(), [])
    expect(await useBuiltinPodSet().settleFailures(plan, [invalidPod], NODE, 'c1')).toEqual([invalidPod])
    expect(applyManifest).not.toHaveBeenCalled()
  })
})

describe('recreatePods', () => {
  it('deletes the pods and waits until they are gone', async () => {
    vi.useFakeTimers()
    executeDelete.mockResolvedValue({ failed: 0, successful: 1, totalTargets: 1, failedTargets: [] })
    getResource
      .mockResolvedValueOnce({ object: {} }) // still there
      .mockRejectedValueOnce(new Error('pods "debug-pod" not found'))

    const done = useBuiltinPodSet().recreatePods([{ name: 'debug-pod', namespace: 'vorp-debug' }], 'c1')
    await vi.advanceTimersByTimeAsync(1000)
    await done

    expect(executeDelete.mock.calls[0][0]).toEqual([
      { uid: '', name: 'debug-pod', namespace: 'vorp-debug', resourceType: 'pods', clusterId: 'c1' },
    ])
    // A short grace: Scout's default 30 s would outlast the wait for a Pod whose PID 1 ignores SIGTERM.
    expect(executeDelete.mock.calls[0][1]).toEqual(BUILTIN_DELETE_PARAMS)
    expect(getResource).toHaveBeenCalledTimes(2)
  })

  it('gives up after 60 s with the pod named', async () => {
    vi.useFakeTimers()
    executeDelete.mockResolvedValue({ failed: 0, successful: 1, totalTargets: 1, failedTargets: [] })
    getResource.mockResolvedValue({ object: {} })

    const done = useBuiltinPodSet().recreatePods([{ name: 'debug-pod', namespace: 'vorp-debug' }], 'c1')
    const caught = done.catch((e: Error) => e)
    await vi.advanceTimersByTimeAsync(61_000)
    expect(String(await caught)).toContain('pod/debug-pod')
  })

  it('a refused delete fails at once with its reason', async () => {
    executeDelete.mockImplementation(async (_refs: unknown, _p: unknown, onUpdate: (u: object) => void) => {
      onUpdate({ resourceName: 'debug-pod', resourceNamespace: 'vorp-debug', success: false, message: 'denied by webhook' })
      return { failed: 1, successful: 0, totalTargets: 1, failedTargets: ['debug-pod'] }
    })
    await expect(useBuiltinPodSet().recreatePods([{ name: 'debug-pod', namespace: 'vorp-debug' }], 'c1'))
      .rejects.toThrow('pod/debug-pod: denied by webhook')
    expect(getResource).not.toHaveBeenCalled()
  })

  it('a broken delete stream fails at once, without waiting for the Pods', async () => {
    executeDelete.mockRejectedValue(new Error('delete stopped: dial timeout'))
    await expect(useBuiltinPodSet().recreatePods([{ name: 'debug-pod', namespace: 'vorp-debug' }], 'c1'))
      .rejects.toThrow('delete stopped: dial timeout')
    expect(getResource).not.toHaveBeenCalled()
  })

  it('a read that fails is not taken for gone', async () => {
    vi.useFakeTimers()
    executeDelete.mockResolvedValue({ failed: 0, successful: 1, totalTargets: 1, failedTargets: [] })
    getResource
      .mockRejectedValueOnce(new Error('connection reset'))
      .mockRejectedValueOnce(new Error('pods "debug-pod" not found'))

    const done = useBuiltinPodSet().recreatePods([{ name: 'debug-pod', namespace: 'vorp-debug' }], 'c1')
    await vi.advanceTimersByTimeAsync(1000)
    await done
    expect(getResource).toHaveBeenCalledTimes(2)
  })

  it('does nothing for no pods', async () => {
    await useBuiltinPodSet().recreatePods([], 'c1')
    expect(executeDelete).not.toHaveBeenCalled()
  })
})

describe('runBuiltinDeploy', () => {
  const input = (mode: 'node' | 'shell', manifest: string) => ({
    mode, clusterId: 'c1', manifest, providedNamespaces: new Set<string>(),
    confirm: { title: 'Deploy?', checkboxId: 'force', emptyMessage: (n: number) => `Apply ${n}` },
  })
  const SHELL_RENDERED = `apiVersion: v1
kind: ServiceAccount
metadata:
  name: vorp-shell-abc
  namespace: team-a
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: vorp-shell-abc
  namespace: team-a
---
apiVersion: v1
kind: Pod
metadata:
  name: vorp-shell-abc
  namespace: team-a
`

  it('stops while a Pod of the set is still being deleted', async () => {
    getResource.mockResolvedValue({ object: { metadata: { deletionTimestamp: 'now' } } })
    const out = await useBuiltinPodSet().runBuiltinDeploy(input('shell', SHELL_RENDERED))
    expect(out).toEqual({ status: 'stopped' })
    expect(warningSpy).toHaveBeenCalledWith('Pod is still being deleted', expect.stringContaining('pod/vorp-shell-abc'))
    expect(applyManifest).not.toHaveBeenCalled()
  })

  it('after Deploy Anyway, the refused RoleBinding is neither listed nor sent', async () => {
    getResource.mockRejectedValue(new Error('not found'))
    applyManifest
      .mockResolvedValueOnce({
        success: true, status: 'PARTIAL_SUCCESS', message: '',
        results: [
          { ...res('RoleBinding', 'FAILED', 'Forbidden'), name: 'vorp-shell-abc' },
          { ...res('Pod', 'FAILED', 'Forbidden'), name: 'vorp-shell-abc' },
          { ...res('ServiceAccount', 'SUCCESS'), name: 'vorp-shell-abc', action: 'CREATED' },
        ],
      })
      .mockResolvedValue({ success: true, status: 'SUCCESS', message: '', results: [] })
    showDeployDryRunErrors.mockResolvedValue(true)
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: false })

    const out = await useBuiltinPodSet().runBuiltinDeploy(input('shell', SHELL_RENDERED))

    expect(out.status).toBe('applied')
    const lines: string[] = confirmWithCheckbox.mock.calls[0][0].resourceNames
    expect(lines.some((l) => l.startsWith('RoleBinding/'))).toBe(false)
    expect(applyManifest.mock.calls[1][0].manifest).not.toContain('kind: RoleBinding')
    // Deploy Anyway skips the errors only: force is the checkbox's (unchecked)
    expect(applyManifest.mock.calls[1][0].force).toBe(false)
  })

  it('force follows the confirm checkbox', async () => {
    getResource.mockRejectedValue(new Error('not found'))
    applyManifest.mockResolvedValue({ success: true, status: 'SUCCESS', message: '', results: [res('Pod', 'SUCCESS')] })
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: true })

    await useBuiltinPodSet().runBuiltinDeploy(input('node', NODE))

    expect(applyManifest.mock.calls[1][0]).toMatchObject({ dryRun: false, force: true })
  })

  it('a field-ownership conflict opens no error dialog and is listed in the confirm dialog', async () => {
    getResource.mockRejectedValue(new Error('not found'))
    applyManifest
      .mockResolvedValueOnce({
        success: false, status: 'FAILED', message: '',
        results: [{
          ...res('Pod', 'FAILED', 'Conflict'), name: 'debug-pod',
          conflicts: [{ fieldPath: '.spec.tolerations', manager: 'kubectl-client-side-apply' }],
        }],
      })
      .mockResolvedValue({ success: true, status: 'SUCCESS', message: '', results: [res('Pod', 'SUCCESS')] })
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: false })

    await useBuiltinPodSet().runBuiltinDeploy(input('node', NODE))

    expect(showDeployDryRunErrors).not.toHaveBeenCalled()
    expect(confirmWithCheckbox.mock.calls[0][0].notes).toContain(
      '⚠ Pod/debug-pod: .spec.tolerations is managed by kubectl-client-side-apply')
    expect(applyManifest.mock.calls[1][0].force).toBe(false)
  })

  it('declining at the confirm applies nothing', async () => {
    getResource.mockRejectedValue(new Error('not found'))
    applyManifest.mockResolvedValue({ success: true, status: 'SUCCESS', message: '', results: [res('Pod', 'SUCCESS')] })
    confirmWithCheckbox.mockResolvedValue({ result: 'cancel', checkboxValue: false })
    expect(await useBuiltinPodSet().runBuiltinDeploy(input('node', NODE))).toEqual({ status: 'stopped' })
    expect(applyManifest).toHaveBeenCalledTimes(1)
  })
})

describe('dialogs', () => {
  it('confirmDeployWithoutAccess names the namespace', async () => {
    confirm.mockResolvedValue('confirm')
    expect(await useBuiltinPodSet().confirmDeployWithoutAccess('team-a')).toBe(true)
    expect(confirm.mock.calls[0][0].message).toContain('"team-a"')
  })

  it('showApplyFailures lists the failed resources of a partial success, with the hint', async () => {
    confirm.mockResolvedValue('confirm')
    await useBuiltinPodSet().showApplyFailures(
      { success: true, status: 'PARTIAL_SUCCESS', message: '', results: [res('Namespace', 'SUCCESS'), res('Pod', 'FAILED', 'Forbidden')] },
      FORBIDDEN_HINT,
    )
    const opts = confirm.mock.calls[0][0]
    expect(opts.title).toBe('Deploy partially failed')
    expect(opts.message).toContain(FORBIDDEN_HINT)
    expect(opts.resourceNames).toEqual(['Pod/pod: x'])
  })

  it('showApplyFailures shows nothing when all succeeded', async () => {
    await useBuiltinPodSet().showApplyFailures({ success: true, status: 'SUCCESS', message: '', results: [res('Pod', 'SUCCESS')] })
    expect(confirm).not.toHaveBeenCalled()
  })
})
