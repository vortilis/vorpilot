/**
 * useMacroToolbar.builtin.test.ts — macro slot 1, the built-in templates
 * with the real useBuiltinPodSet and shellPodRender:
 * Shell waits for the session and a namespace (before the namespace warning),
 * is deployed under the person's name; a refused RoleBinding alone offers the
 * pod without access, with other refusals the standard dialog drops it; Node
 * gets the Shell advice once per run (dry-run or a partial apply); a Namespace
 * being deleted stops the deploy; ended Pods are recreated, an Invalid Pod only
 * when it passes as new; node targeting is Node-only; undeploy removes both
 * sets and warns only when it should; Free runs slot 1 in both modes.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { ref } from 'vue'

const applyManifest = vi.fn()
const getResource = vi.fn()
const executeDelete = vi.fn()
const confirm = vi.fn()
const confirmWithCheckbox = vi.fn()
const successSpy = vi.fn()
const errorSpy = vi.fn()
const warningSpy = vi.fn()
const showNamespaceWarnings = vi.fn()
const showDeployDryRunErrors = vi.fn()
const deleteManifestResources = vi.fn()
const identity = ref<'unknown' | 'anonymous' | 'user'>('user')
const context = { namespace: 'team-a' as string | null }
const session = { user: 'alice@corp.com' }
const mode = ref<'node' | 'shell'>('shell')

vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ applyManifest, getResource }) }))
vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({ success: successSpy, error: errorSpy, warning: warningSpy }),
}))
vi.mock('@/stores/actionDialogsStore', () => ({
  useActionDialogsStore: () => ({ confirm, confirmWithCheckbox, startBulkProgress: vi.fn(), updateBulkNodeStatus: vi.fn() }),
}))
// Warns about namespaced documents without a namespace, as the real check does
// with "All namespaces" selected — so the order test below would fail if the
// Shell set were prepared after this check.
vi.mock('@/composables/yamlEditor/useDeployValidation', () => ({
  useDeployValidation: () => ({
    checkNamespaceWarnings: (docs: Array<{ identity?: { kind: string; name: string; namespace?: string } }>) =>
      docs
        .filter((d) => d.identity && !d.identity.namespace && !['Namespace', 'ClusterRoleBinding'].includes(d.identity.kind))
        .map((d) => ({ kind: d.identity!.kind, name: d.identity!.name })),
    showNamespaceWarnings,
    showDeployDryRunErrors,
  }),
}))
vi.mock('@/composables/yamlEditor/useManifestDelete', () => ({ useManifestDelete: () => ({ deleteManifestResources }) }))
vi.mock('@/composables/keyboard', () => ({ useKeyboardLayer: vi.fn() }))
vi.mock('@/composables/usePlatform', () => ({ isMac: () => false, isDesktopMode: () => false }))
vi.mock('@/composables/useBulkAction', () => ({ useBulkAction: () => ({ executeDelete }) }))
vi.mock('@/composables/useIdentityState', () => ({ useIdentityState: () => identity }))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => context }))
vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => ({ isNamespaced: (rt: string) => !['namespaces', 'clusterrolebindings', 'nodes'].includes(rt) }),
}))
vi.mock('@/composables/useIdentity', () => ({ useIdentity: () => ({ get value() { return session } }) }))
const noticeUnseen = vi.fn()
vi.mock('@/composables/useApplyWarningsNotice', () => ({ useApplyWarningsNotice: () => ({ noticeUnseen }) }))

const SHELL = `apiVersion: v1
kind: ServiceAccount
metadata:
  name: vorp-shell
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: vorp-shell
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: edit }
subjects:
  - kind: ServiceAccount
    name: vorp-shell
---
apiVersion: v1
kind: Pod
metadata:
  name: vorp-shell
spec:
  serviceAccountName: vorp-shell
  containers: [{ name: shell, image: ghcr.io/vortilis/vorp-shell:1.35.9 }]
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
spec:
  containers: [{ name: debug, image: ghcr.io/vortilis/vorp-debug:1.35.9 }]
`
const builtins = {
  node: { shortName: 'debugPod', content: NODE, macroNumber: 1, isDefault: true },
  shell: { shortName: 'shellPod', content: SHELL, macroNumber: 1, isDefault: true },
}

vi.mock('@/stores/yamlTemplatesStore', () => ({
  useYamlTemplatesStore: () => ({
    templates: [],
    get effectiveBuiltinMode() { return mode.value },
    getByMacroNumber: (n: number) => (n === 1 ? builtins[mode.value] : undefined),
    getBuiltin: (m: 'node' | 'shell') => builtins[m],
  }),
  MACRO_NUMBERS: [2, 3, 4, 5, 6, 7, 8, 9] as const,
  DEFAULT_MACRO_NUMBER: 1,
}))

import { useMacroToolbar } from '../useMacroToolbar'
import { FORBIDDEN_HINT } from '../useBuiltinPodSet'
import { __resetShellPodIdForTests, shellPodId } from '@/features/resources/utils/shellPodRender'
import type { ResourceApplyResult } from '@/services/adapters/types'

const lossOf = (name: string, removedFields: string[] = []) => ({
  digest: `d-${name}`, removedFields, removedOmitted: 0, changedLists: [], keptFields: [], overriddenFields: [], overriddenOmitted: 0,
})
const doc = (kind: string, name: string, namespace: string, status: string, extra: Partial<ResourceApplyResult> = {}): ResourceApplyResult => ({
  documentIndex: 0, apiVersion: 'v1', kind, name, namespace, status, action: status === 'FAILED' ? 'ACTION_UNSPECIFIED' : 'CREATED',
  preview: status === 'FAILED' ? undefined : lossOf(name), ...extra,
})
const response = (results: ResourceApplyResult[]) => {
  const failed = results.filter((r) => r.status === 'FAILED').length
  return {
    success: failed < results.length,
    status: failed === 0 ? 'SUCCESS' : failed === results.length ? 'FAILED' : 'PARTIAL_SUCCESS',
    message: '',
    results,
    successful: results.length - failed,
    unchanged: 0,
  }
}
const notFound = () => Promise.reject(new Error('not found'))
const sentManifests = () => applyManifest.mock.calls.map((c) => c[0].manifest as string)

beforeEach(() => {
  for (const m of [applyManifest, getResource, executeDelete, confirm, confirmWithCheckbox, successSpy, errorSpy,
    warningSpy, showNamespaceWarnings, showDeployDryRunErrors, deleteManifestResources, noticeUnseen]) m.mockReset()
  identity.value = 'user'
  session.user = 'alice@corp.com'
  context.namespace = 'team-a'
  mode.value = 'shell'
  localStorage.clear()
  __resetShellPodIdForTests()
  getResource.mockImplementation(notFound)
  confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: false })
})

describe('Shell deploy', () => {
  it('waits for the session: nothing is read or applied', async () => {
    identity.value = 'unknown'
    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)
    expect(warningSpy).toHaveBeenCalledWith('Session is loading', expect.any(String))
    expect(applyManifest).not.toHaveBeenCalled()
  })

  it('asks for a namespace before any namespace warning dialog', async () => {
    context.namespace = null
    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)
    expect(warningSpy).toHaveBeenCalledWith('Select a namespace', expect.any(String))
    expect(showNamespaceWarnings).not.toHaveBeenCalled()
    expect(applyManifest).not.toHaveBeenCalled()
  })

  it('deploys the set under the person\'s name in the namespace', async () => {
    applyManifest.mockResolvedValue(response([doc('Pod', 'x', 'team-a', 'SUCCESS')]))
    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)
    const [dry, real] = sentManifests()
    expect(dry).toMatch(/name: vorp-shell-alice-corp-com-[0-9a-f]{6}/)
    expect(dry).toContain('namespace: team-a')
    expect(real).toBe(dry)
    expect(showNamespaceWarnings).not.toHaveBeenCalled() // rendered: every document has its namespace
    expect(successSpy).toHaveBeenCalledWith('Deployed "shellPod"', expect.any(String))
  })

  it('a shell pod still being deleted (Ctrl+Alt+1, then Alt+1) stops the deploy', async () => {
    getResource.mockImplementation(async (p: { resourceType: string }) =>
      p.resourceType === 'pods' ? { object: { metadata: { deletionTimestamp: 'now' } } } : notFound())
    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)
    expect(warningSpy).toHaveBeenCalledWith('Pod is still being deleted', expect.any(String))
    expect(applyManifest).not.toHaveBeenCalled()
  })

  it('a refused RoleBinding alone: confirm, then dry-run and apply without it', async () => {
    applyManifest
      .mockResolvedValueOnce(response([
        doc('ServiceAccount', 'sa', 'team-a', 'SUCCESS'),
        doc('RoleBinding', 'rb', 'team-a', 'FAILED', { reason: 'Forbidden', errorMessage: 'forbidden' }),
        doc('Pod', 'p', 'team-a', 'SUCCESS'),
      ]))
      .mockResolvedValue(response([doc('ServiceAccount', 'sa', 'team-a', 'SUCCESS'), doc('Pod', 'p', 'team-a', 'SUCCESS')]))
    confirm.mockResolvedValue('confirm')

    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)

    expect(confirm.mock.calls[0][0].title).toBe('Deploy without kubectl access?')
    const [first, second, real] = sentManifests()
    expect(first).toContain('kind: RoleBinding')
    expect(second).not.toContain('kind: RoleBinding')
    expect(real).not.toContain('kind: RoleBinding')
    expect(showDeployDryRunErrors).not.toHaveBeenCalled()
  })

  // The dry-run cannot see the set's own ServiceAccount: the Pod comes back
  // Forbidden "error looking up service account" (seen on a real cluster).
  const shellName = () => `vorp-shell-${shellPodId('user', 'alice@corp.com')}`
  const saLookup = () => doc('Pod', shellName(), 'team-a', 'FAILED', {
    reason: 'Forbidden',
    errorMessage: `failed to apply resource: pods "${shellName()}" is forbidden: error looking up service account `
      + `team-a/${shellName()}: serviceaccount "${shellName()}" not found`,
  })

  it('the Pod\'s service-account lookup on the dry-run is expected: no error dialog, an info line', async () => {
    applyManifest
      .mockResolvedValueOnce(response([doc('ServiceAccount', shellName(), 'team-a', 'SUCCESS'), saLookup()]))
      .mockResolvedValue(response([doc('Pod', shellName(), 'team-a', 'SUCCESS')]))

    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)

    expect(showDeployDryRunErrors).not.toHaveBeenCalled()
    // A note, not a resource: the dialog counts resourceNames only
    const opts = confirmWithCheckbox.mock.calls[0][0]
    expect(opts.notes).toEqual([`ℹ Pod/${shellName()} — validated after its ServiceAccount is created`])
    expect(opts.resourceNames).toHaveLength(2)
    expect(opts.resourceNames.some((n: string) => n.startsWith('ℹ'))).toBe(false)
    expect(applyManifest).toHaveBeenCalledTimes(2)
  })

  it('an edit user (RoleBinding refused, plus the lookup) gets the pod-without-access dialog', async () => {
    applyManifest
      .mockResolvedValueOnce(response([
        doc('ServiceAccount', shellName(), 'team-a', 'SUCCESS'),
        doc('RoleBinding', shellName(), 'team-a', 'FAILED', { reason: 'Forbidden' }),
        saLookup(),
      ]))
      .mockResolvedValueOnce(response([doc('ServiceAccount', shellName(), 'team-a', 'SUCCESS'), saLookup()]))
      .mockResolvedValue(response([doc('Pod', shellName(), 'team-a', 'SUCCESS')]))
    confirm.mockResolvedValue('confirm')

    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)

    expect(confirm.mock.calls[0][0].title).toBe('Deploy without kubectl access?')
    expect(showDeployDryRunErrors).not.toHaveBeenCalled()
    expect(sentManifests()[2]).not.toContain('kind: RoleBinding')
  })

  it('declining the pod without access deploys nothing', async () => {
    applyManifest.mockResolvedValueOnce(response([
      doc('RoleBinding', 'rb', 'team-a', 'FAILED', { reason: 'Forbidden' }),
      doc('Pod', 'p', 'team-a', 'SUCCESS'),
    ]))
    confirm.mockResolvedValue('cancel')
    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)
    expect(applyManifest).toHaveBeenCalledTimes(1)
  })

  it('RoleBinding and Pod both refused (view only): the standard dialog; Deploy Anyway drops the RoleBinding', async () => {
    applyManifest
      .mockResolvedValueOnce(response([
        doc('RoleBinding', 'rb', 'team-a', 'FAILED', { reason: 'Forbidden' }),
        doc('Pod', 'p', 'team-a', 'FAILED', { reason: 'Forbidden' }),
      ]))
      .mockResolvedValue(response([doc('Pod', 'p', 'team-a', 'FAILED', { reason: 'Forbidden', errorMessage: 'no' })]))
    showDeployDryRunErrors.mockResolvedValue(true)

    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)

    const titles = confirm.mock.calls.map((c) => c[0].title)
    expect(titles).not.toContain('Deploy without kubectl access?')
    expect(titles).toEqual(['Deploy failed']) // the refused Pod, after the apply
    expect(showDeployDryRunErrors).toHaveBeenCalledTimes(1)
    expect(showDeployDryRunErrors.mock.calls[0][3]).toBeUndefined() // no Shell advice in Shell mode
    expect(sentManifests()[1]).not.toContain('kind: RoleBinding')
  })

  it('a dropped RoleBinding\'s warnings go nowhere: not in the confirmation, not in the notice\'s base', async () => {
    applyManifest
      .mockResolvedValueOnce(response([
        doc('RoleBinding', 'rb', 'team-a', 'FAILED', { reason: 'Forbidden', warnings: ['rb warns'] }),
        doc('Pod', 'p', 'team-a', 'FAILED', { reason: 'Forbidden', warnings: ['pod warns'] }),
      ]))
      .mockResolvedValue(response([doc('Pod', 'p', 'team-a', 'SUCCESS', { warnings: ['pod warns', 'new'] })]))
    showDeployDryRunErrors.mockResolvedValue(true)

    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)

    expect(confirmWithCheckbox.mock.calls[0][0].clusterWarnings).toEqual(['Pod/p: pod warns'])
    const { before, after } = noticeUnseen.mock.calls[0][0]
    expect(before.rows.map((r: { text: string }) => r.text)).toEqual(['pod warns'])
    expect(after.rows.map((r: { text: string }) => r.text)).toEqual(['pod warns', 'new'])
  })

  it('a failures dialog comes first, the notice is asked for after it', async () => {
    applyManifest
      .mockResolvedValueOnce(response([doc('Pod', 'p', 'team-a', 'SUCCESS')]))
      .mockResolvedValue(response([doc('Pod', 'p', 'team-a', 'FAILED', { reason: 'Forbidden', warnings: ['w'] })]))
    const order: string[] = []
    confirm.mockImplementation(async () => { order.push('failures'); return 'confirm' })
    noticeUnseen.mockImplementation(() => order.push('notice'))

    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)

    expect(order).toEqual(['failures', 'notice'])
  })

  it('never targets a node', async () => {
    applyManifest.mockResolvedValue(response([doc('Pod', 'p', 'team-a', 'SUCCESS')]))
    await useMacroToolbar({
      clusterId: 'c1', resourceType: 'nodes', getFocusedItem: () => ({ name: 'node-1' }) as never,
    }).executeMacro(1)
    expect(confirm).not.toHaveBeenCalled()
    expect(sentManifests()[0]).not.toContain('nodeSelector')
  })
})

describe('Node deploy', () => {
  beforeEach(() => { mode.value = 'node' })

  it('stops while the namespace is being deleted', async () => {
    getResource.mockImplementation(async (p: { resourceType: string }) =>
      p.resourceType === 'namespaces' ? { object: { status: { phase: 'Terminating' } } } : notFound())
    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)
    expect(warningSpy).toHaveBeenCalledWith('Namespace is still being deleted', expect.any(String))
    expect(applyManifest).not.toHaveBeenCalled()
  })

  it('a Forbidden dry-run carries the Shell advice; shown once per run', async () => {
    applyManifest
      .mockResolvedValueOnce(response([doc('Namespace', 'vorp-debug', '', 'FAILED', { reason: 'Forbidden' })]))
      .mockResolvedValue(response([
        doc('Namespace', 'vorp-debug', '', 'SUCCESS'),
        doc('Pod', 'debug-pod', 'vorp-debug', 'FAILED', { reason: 'Forbidden', errorMessage: 'PodSecurity' }),
      ]))
    showDeployDryRunErrors.mockResolvedValue(true) // Deploy Anyway

    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)

    expect(showDeployDryRunErrors.mock.calls[0][3]).toBe(FORBIDDEN_HINT)
    const failures = confirm.mock.calls.map((c) => c[0]).find((o) => o.title === 'Deploy partially failed')
    expect(failures.message).not.toContain(FORBIDDEN_HINT)
    expect(successSpy).not.toHaveBeenCalled()
  })

  it('a partial apply is shown as failures with the advice, not as success', async () => {
    applyManifest
      .mockResolvedValueOnce(response([doc('Namespace', 'vorp-debug', '', 'SUCCESS'), doc('Pod', 'debug-pod', 'vorp-debug', 'SUCCESS')]))
      .mockResolvedValue(response([
        doc('Namespace', 'vorp-debug', '', 'SUCCESS'),
        doc('Pod', 'debug-pod', 'vorp-debug', 'FAILED', { reason: 'Forbidden', errorMessage: 'violates PodSecurity' }),
      ]))

    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)

    const failures = confirm.mock.calls.map((c) => c[0]).find((o) => o.title === 'Deploy partially failed')
    expect(failures.message).toContain(FORBIDDEN_HINT)
    expect(failures.resourceNames).toEqual(['Pod/debug-pod: violates PodSecurity'])
    expect(successSpy).not.toHaveBeenCalled()
  })

  it('targets the focused node from the Nodes table', async () => {
    confirm.mockResolvedValue('confirm')
    applyManifest.mockResolvedValue(response([doc('Pod', 'p', 'vorp-debug', 'SUCCESS')]))
    await useMacroToolbar({
      clusterId: 'c1', resourceType: 'nodes', getFocusedItem: () => ({ name: 'node-1' }) as never,
    }).executeMacro(1)
    expect(confirm.mock.calls[0][0].title).toBe('Target node "node-1"?')
    expect(sentManifests()[0]).toContain('kubernetes.io/hostname: node-1')
  })
})

describe('recreating a Pod', () => {
  beforeEach(() => { mode.value = 'node' })

  it('a node-targeted Pod is found and recreated under its node-suffixed name', async () => {
    let deleted = false
    let podAsked = ''
    getResource.mockImplementation(async (p: { resourceType: string; name: string }) => {
      if (p.resourceType !== 'pods' || deleted) return notFound()
      podAsked = p.name
      return { object: { status: { phase: 'Failed' } } }
    })
    executeDelete.mockImplementation(async () => { deleted = true; return { failed: 0, successful: 1, totalTargets: 1, failedTargets: [] } })
    confirm.mockResolvedValue('confirm') // inject the node targeting
    applyManifest.mockImplementation(async (req: { manifest: string }) => {
      const name = /name: (debug-pod-[0-9a-f]{5})/.exec(req.manifest)?.[1] ?? 'debug-pod'
      return response([doc('Pod', name, 'vorp-debug', 'SUCCESS', { action: 'UNCHANGED' })])
    })

    await useMacroToolbar({
      clusterId: 'c1', resourceType: 'nodes', getFocusedItem: () => ({ name: 'node-1' }) as never,
    }).executeMacro(1)

    expect(podAsked).toMatch(/^debug-pod-[0-9a-f]{5}$/)
    expect(executeDelete.mock.calls[0][0][0].name).toBe(podAsked)
    expect(confirmWithCheckbox.mock.calls[0][0].resourceNames).toContain(`Pod/${podAsked} (terminated, will be recreated)`)
  })

  it('an ended Pod is marked, deleted, waited for, then applied', async () => {
    let deleted = false
    getResource.mockImplementation(async (p: { resourceType: string }) =>
      p.resourceType === 'pods' && !deleted ? { object: { status: { phase: 'Failed' } } } : notFound())
    executeDelete.mockImplementation(async () => { deleted = true; return { failed: 0, successful: 1, totalTargets: 1, failedTargets: [] } })
    applyManifest.mockResolvedValue(response([
      doc('Namespace', 'vorp-debug', '', 'SUCCESS', { action: 'UNCHANGED', preview: lossOf('ns', ['metadata.labels.old']) }),
      doc('Pod', 'debug-pod', 'vorp-debug', 'SUCCESS', { action: 'UNCHANGED', preview: lossOf('pod', ['metadata.labels.old']) }),
    ]))

    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)

    const opts = confirmWithCheckbox.mock.calls[0][0]
    expect(opts.resourceNames).toContain('Pod/debug-pod (terminated, will be recreated)')
    expect(opts.message).toContain('1 to recreate')
    // What an update would take from the old Pod is nothing the new one loses
    expect(opts.deployPreview.removed.map((g: { resource: string }) => g.resource)).toEqual(['Namespace/vorp-debug'])
    expect(applyManifest.mock.calls[1][0].confirmed).toEqual([{ documentIndex: 0, digest: 'd-ns' }])
    expect(executeDelete.mock.calls[0][0][0]).toMatchObject({ name: 'debug-pod', namespace: 'vorp-debug', resourceType: 'pods' })
    expect(executeDelete.mock.calls[0][1]).toEqual({ gracePeriodSeconds: 1 })
    expect(executeDelete.mock.invocationCallOrder[0]).toBeLessThan(applyManifest.mock.invocationCallOrder[1])
  })

  it('an Invalid running Pod is recreated when it passes as new (spec changed)', async () => {
    let deleted = false
    getResource.mockImplementation(async (p: { resourceType: string }) =>
      p.resourceType === 'pods' && !deleted ? { object: { status: { phase: 'Running' } } } : notFound())
    executeDelete.mockImplementation(async () => { deleted = true; return { failed: 0, successful: 1, totalTargets: 1, failedTargets: [] } })
    applyManifest.mockImplementation(async (req: { manifest: string; dryRun: boolean }) => {
      if (req.manifest.includes('debug-pod-chk')) return response([doc('Pod', 'debug-pod-chk', 'vorp-debug', 'SUCCESS')])
      if (req.dryRun) {
        return response([
          doc('Namespace', 'vorp-debug', '', 'SUCCESS', { action: 'UNCHANGED' }),
          doc('Pod', 'debug-pod', 'vorp-debug', 'FAILED', { reason: 'Invalid', errorMessage: 'may not change fields' }),
        ])
      }
      return response([doc('Pod', 'debug-pod', 'vorp-debug', 'SUCCESS')])
    })

    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)

    expect(showDeployDryRunErrors).not.toHaveBeenCalled()
    expect(confirmWithCheckbox.mock.calls[0][0].resourceNames).toContain('Pod/debug-pod (spec changed, will be recreated)')
    expect(executeDelete).toHaveBeenCalledTimes(1)
  })

  it('an Invalid Pod that fails as new is a real error: shown, the running Pod kept', async () => {
    getResource.mockImplementation(async (p: { resourceType: string }) =>
      p.resourceType === 'pods' ? { object: { status: { phase: 'Running' } } } : notFound())
    applyManifest.mockImplementation(async (req: { manifest: string }) => {
      if (req.manifest.includes('debug-pod-chk')) return response([doc('Pod', 'debug-pod-chk', 'vorp-debug', 'FAILED', { reason: 'Invalid' })])
      return response([doc('Pod', 'debug-pod', 'vorp-debug', 'FAILED', { reason: 'Invalid', errorMessage: 'bad cpu' })])
    })
    showDeployDryRunErrors.mockResolvedValue(false) // Close

    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(1)

    expect(showDeployDryRunErrors).toHaveBeenCalledTimes(1)
    expect(showDeployDryRunErrors.mock.calls[0][2].map((r: ResourceApplyResult) => r.name)).toEqual(['debug-pod'])
    expect(executeDelete).not.toHaveBeenCalled()
  })
})

describe('undeploy', () => {
  it('passes both sets, the Shell one rendered', async () => {
    deleteManifestResources.mockResolvedValue({ checked: true, nothingFound: false })
    await useMacroToolbar({ clusterId: 'c1' }).undeployMacro(1)
    const [manifests, , , , options] = deleteManifestResources.mock.calls[0]
    expect(manifests[0]).toBe(NODE)
    expect(manifests[1]).toMatch(/name: vorp-shell-alice-corp-com-[0-9a-f]{6}/)
    expect(options).toEqual({ omitAbsentManifests: true, quietWhenNothing: true, deleteParams: { gracePeriodSeconds: 1 } })
  })

  it('Shell mode, no namespace, nothing found: asks for the namespace', async () => {
    context.namespace = null
    deleteManifestResources.mockResolvedValue({ checked: true, nothingFound: true })
    await useMacroToolbar({ clusterId: 'c1' }).undeployMacro(1)
    expect(deleteManifestResources.mock.calls[0][0]).toEqual([NODE])
    expect(warningSpy.mock.calls.map((c) => c[0])).toEqual(['Select a namespace'])
  })

  it('Node mode, no namespace, nothing found: just nothing to delete', async () => {
    mode.value = 'node'
    context.namespace = null
    deleteManifestResources.mockResolvedValue({ checked: true, nothingFound: true })
    await useMacroToolbar({ clusterId: 'c1' }).undeployMacro(1)
    expect(warningSpy.mock.calls.map((c) => c[0])).toEqual(['Nothing to delete'])
  })

  it('a check that did not run warns nothing more', async () => {
    deleteManifestResources.mockResolvedValue({ checked: false, nothingFound: false })
    await useMacroToolbar({ clusterId: 'c1' }).undeployMacro(1)
    expect(warningSpy).not.toHaveBeenCalled()
  })
})

describe('slot 1', () => {
  it('runs in both modes', async () => {
    applyManifest.mockResolvedValue(response([doc('Pod', 'p', 'team-a', 'SUCCESS')]))
    const toolbar = useMacroToolbar({ clusterId: 'c1' })
    await toolbar.executeMacro(1)
    mode.value = 'node'
    await toolbar.executeMacro(1)
    expect(applyManifest).toHaveBeenCalledTimes(4) // dry-run + apply, twice
    expect(toolbar.builtinMode.value).toBe('node')
  })
})
