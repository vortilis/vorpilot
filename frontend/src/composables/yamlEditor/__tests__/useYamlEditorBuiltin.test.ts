/**
 * useYamlEditorBuiltin.test.ts — the YAML editor's Deploy and Delete on a
 * built-in template go through useBuiltinPodSet as macro slot 1 does:
 * Shell is prepared (or waits), the deploy runs runBuiltinDeploy (its steps are
 * tested in useBuiltinPodSet.test.ts and useMacroToolbar.builtin.test.ts), apply
 * failures show in one dialog with the Shell advice unless already shown, and
 * Delete of a built-in uses its rendered set and the short grace. A user template
 * keeps the old flow (toasts, raw manifest, default delete).
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { ref, computed } from 'vue'

const applyManifest = vi.fn()
const confirmWithCheckbox = vi.fn()
const errorSpy = vi.fn()
const successSpy = vi.fn()
const addEntry = vi.fn()
const deleteManifestResources = vi.fn()
const podSet = {
  prepare: vi.fn(),
  warnSkipped: vi.fn(),
  runBuiltinDeploy: vi.fn(),
  showApplyFailures: vi.fn(),
}

vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ applyManifest }) }))
vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({ success: successSpy, error: errorSpy, warning: vi.fn() }),
}))
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm: vi.fn(), confirmWithCheckbox }) }))
vi.mock('@/stores/discoveryStore', () => ({ useDiscoveryStore: () => ({ isNamespaced: (rt: string) => rt !== 'namespaces' }) }))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => ({ namespace: 'team-a' }) }))
vi.mock('@/stores/yamlEditorHistoryStore', () => ({ useYamlEditorHistoryStore: () => ({ addEntry }) }))
vi.mock('@/stores/yamlTemplatesStore', () => ({
  useYamlTemplatesStore: () => ({
    getBuiltinMode: (name: string) => (name === 'debugPod' ? 'node' : name === 'shellPod' ? 'shell' : null),
  }),
}))
vi.mock('../useDeployValidation', () => ({
  useDeployValidation: () => ({ checkNamespaceWarnings: () => [], showNamespaceWarnings: vi.fn(), showDeployDryRunErrors: vi.fn() }),
}))
vi.mock('../useManifestDelete', () => ({ useManifestDelete: () => ({ deleteManifestResources }) }))
const noticeUnseen = vi.fn()
vi.mock('@/composables/useApplyWarningsNotice', () => ({ useApplyWarningsNotice: () => ({ noticeUnseen }) }))
vi.mock('@/features/resources/composables/useBuiltinPodSet', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/resources/composables/useBuiltinPodSet')>()),
  useBuiltinPodSet: () => podSet,
}))

import { useYamlDeploy } from '../useYamlDeploy'
import { useYamlDelete } from '../useYamlDelete'
import { FORBIDDEN_HINT } from '@/features/resources/composables/useBuiltinPodSet'
import type { ResourceApplyResult } from '@/services/adapters/types'

const RAW = 'apiVersion: v1\nkind: Pod\nmetadata:\n  name: vorp-shell\n'
const RENDERED = 'apiVersion: v1\nkind: Pod\nmetadata:\n  name: vorp-shell-abc\n  namespace: team-a\n'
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

const doc = (kind: string, name: string, status: string, reason?: string): ResourceApplyResult => ({
  documentIndex: 0, apiVersion: 'v1', kind, name, namespace: 'ns', status, reason,
  action: status === 'FAILED' ? 'ACTION_UNSPECIFIED' : 'CREATED', errorMessage: status === 'FAILED' ? 'denied' : undefined,
})
const response = (results: ResourceApplyResult[]) => {
  const failed = results.filter((r) => r.status === 'FAILED').length
  return { success: failed < results.length, status: failed ? 'PARTIAL_SUCCESS' : 'SUCCESS', message: '', results,
    successful: results.length - failed, failed, unchanged: 0 }
}

function editor(active: string | null, manifest: string) {
  const state = {
    editedManifest: ref(manifest),
    originalManifest: ref(''),
    saving: ref(false),
  } as unknown as Parameters<typeof useYamlDeploy>[0]['state']
  const templates = {
    activeTemplateShortName: ref<string | null>(active),
    activeTemplate: computed(() => null),
  }
  return {
    deploy: useYamlDeploy({ props: () => ({ clusterId: 'c1', createMode: true }) as never, state, templates, onDeployed: vi.fn() }),
    remove: useYamlDelete({ props: () => ({ clusterId: 'c1' }) as never, state, templates }),
  }
}

beforeEach(() => {
  setActivePinia(createPinia())
  for (const m of [applyManifest, confirmWithCheckbox, errorSpy, successSpy, addEntry, deleteManifestResources, noticeUnseen, ...Object.values(podSet)]) m.mockReset()
  podSet.prepare.mockImplementation((mode: string, content: string) =>
    mode === 'shell' ? { ok: true, manifest: RENDERED } : { ok: true, manifest: content })
  confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: false })
})

describe('editor Deploy — built-in', () => {
  it('Shell: runs the shared flow on the prepared set with the editor\'s dialog', async () => {
    podSet.runBuiltinDeploy.mockResolvedValue({ status: 'applied', result: response([doc('Pod', 'p', 'SUCCESS')]), hintShown: false, planned: 1 })

    await editor('shellPod', RAW).deploy.deployManifest()

    expect(podSet.prepare).toHaveBeenCalledWith('shell', RAW)
    const input = podSet.runBuiltinDeploy.mock.calls[0][0]
    expect(input).toMatchObject({ mode: 'shell', clusterId: 'c1', confirm: { title: 'Deploy resources?', checkboxId: 'force-deploy' } })
    expect(input.manifest).toContain('vorp-shell-abc')
    expect(applyManifest).not.toHaveBeenCalled() // the flow owns the apply
    expect(successSpy).toHaveBeenCalledWith('Deployed 1 resource(s)')
    expect(addEntry).toHaveBeenCalledTimes(1)
  })

  it('Node: the content as written goes to the shared flow', async () => {
    podSet.runBuiltinDeploy.mockResolvedValue({ status: 'stopped' })
    await editor('debugPod', NODE).deploy.deployManifest()
    expect(podSet.runBuiltinDeploy.mock.calls[0][0]).toMatchObject({ mode: 'node' })
    expect(podSet.runBuiltinDeploy.mock.calls[0][0].manifest).toContain('debug-pod')
  })

  it('waits when the Shell set cannot be prepared', async () => {
    podSet.prepare.mockReturnValue({ ok: false, reason: 'namespace' })
    await editor('shellPod', RAW).deploy.deployManifest()
    expect(podSet.warnSkipped).toHaveBeenCalledWith('namespace')
    expect(podSet.runBuiltinDeploy).not.toHaveBeenCalled()
  })

  it('a stopped flow shows and records nothing more', async () => {
    podSet.runBuiltinDeploy.mockResolvedValue({ status: 'stopped' })
    await editor('shellPod', RAW).deploy.deployManifest()
    expect(successSpy).not.toHaveBeenCalled()
    expect(errorSpy).not.toHaveBeenCalled()
    expect(addEntry).not.toHaveBeenCalled()
  })

  it('apply failures show in one dialog with the Shell advice, unless already shown', async () => {
    const partial = response([doc('Namespace', 'vorp-debug', 'SUCCESS'), doc('Pod', 'debug-pod', 'FAILED', 'Forbidden')])
    podSet.runBuiltinDeploy.mockResolvedValue({ status: 'applied', result: partial, hintShown: false, planned: 2 })
    await editor('debugPod', NODE).deploy.deployManifest()
    expect(podSet.showApplyFailures).toHaveBeenCalledWith(partial, FORBIDDEN_HINT)
    expect(errorSpy).not.toHaveBeenCalled()

    podSet.showApplyFailures.mockReset()
    podSet.runBuiltinDeploy.mockResolvedValue({ status: 'applied', result: partial, hintShown: true, planned: 2 })
    await editor('debugPod', NODE).deploy.deployManifest()
    expect(podSet.showApplyFailures).toHaveBeenCalledWith(partial, undefined)
  })

  it('the notice compares the write with the warnings the flow\'s confirmation showed', async () => {
    const shownWarnings = { rows: [{ key: 'k', docKey: 'd', resource: 'Pod/p', text: 'shown' }], omitted: [] }
    const result = response([{ ...doc('Pod', 'p', 'SUCCESS'), warnings: ['shown', 'recreated pod warns'] }])
    podSet.runBuiltinDeploy.mockResolvedValue({ status: 'applied', result, hintShown: false, planned: 1, shownWarnings })
    await editor('shellPod', RAW).deploy.deployManifest()
    const { before, after } = noticeUnseen.mock.calls[0][0]
    expect(before).toBe(shownWarnings)
    expect(after.rows.map((r: { text: string }) => r.text)).toEqual(['shown', 'recreated pod warns'])
  })
})

describe('editor Deploy — a user template', () => {
  it('keeps the old flow: no preparation, failures as toasts', async () => {
    applyManifest
      .mockResolvedValueOnce(response([doc('Pod', 'p', 'SUCCESS')]))
      .mockResolvedValue(response([doc('Namespace', 'n', 'SUCCESS'), doc('Pod', 'p', 'FAILED', 'Forbidden')]))

    await editor('myTpl', NODE).deploy.deployManifest()

    expect(podSet.prepare).not.toHaveBeenCalled()
    expect(podSet.runBuiltinDeploy).not.toHaveBeenCalled()
    expect(podSet.showApplyFailures).not.toHaveBeenCalled()
    expect(errorSpy).toHaveBeenCalledWith('Pod/p', 'denied')
  })
})

describe('editor Delete', () => {
  it('the built-in Shell template deletes the rendered set with the short grace', async () => {
    deleteManifestResources.mockResolvedValue({ checked: true, nothingFound: false })
    await editor('shellPod', RAW).remove.deleteManifest()
    expect(deleteManifestResources.mock.calls[0][0]).toBe(RENDERED)
    expect(deleteManifestResources.mock.calls[0][4]).toEqual({ deleteParams: { gracePeriodSeconds: 1 } })
  })

  it('waits when the Shell set cannot be prepared', async () => {
    podSet.prepare.mockReturnValue({ ok: false, reason: 'session' })
    await editor('shellPod', RAW).remove.deleteManifest()
    expect(podSet.warnSkipped).toHaveBeenCalledWith('session')
    expect(deleteManifestResources).not.toHaveBeenCalled()
  })

  it('the Node template deletes its content as written (short grace); a user template as before', async () => {
    deleteManifestResources.mockResolvedValue({ checked: true, nothingFound: false })
    await editor('debugPod', NODE).remove.deleteManifest()
    await editor(null, RAW).remove.deleteManifest()
    expect(deleteManifestResources.mock.calls.map((c) => c[0])).toEqual([NODE, RAW])
    expect(deleteManifestResources.mock.calls.map((c) => c[4])).toEqual([{ deleteParams: { gracePeriodSeconds: 1 } }, undefined])
    expect(podSet.prepare).not.toHaveBeenCalled()
  })
})
