/**
 * useYamlLoadSave.test.ts — edit-flow contracts.
 *
 * Covers the mode predicate (single existing resource → UPDATE; otherwise SSA),
 * same-mode dry-run, resourceVersion injection, Aborted→conflict-dialog routing,
 * honest UNCHANGED, and structured conflicts[] surfacing (empty manager →
 * "another controller").
 *
 * The real classifyDocuments / validateYamlSyntax run on the provided YAML; only
 * the Scout client, notifications, and dialog store are mocked.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { ref } from 'vue'

const applyManifest = vi.fn()
const getManifest = vi.fn()
const successSpy = vi.fn()
const showErrorSpy = vi.fn()
const warningSpy = vi.fn()
const confirmWithCheckbox = vi.fn()
const confirm = vi.fn()
const showDeployDryRunErrors = vi.fn()

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ applyManifest, getManifest }),
}))

vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({ success: successSpy, error: showErrorSpy, warning: warningSpy }),
}))

const releaseHold = vi.fn()
const holdNotices = vi.fn(() => releaseHold)
vi.mock('@/stores/actionDialogsStore', () => ({
  useActionDialogsStore: () => ({ confirm, confirmWithCheckbox, holdNotices }),
}))

const noticeUnseen = vi.fn()
vi.mock('@/composables/useApplyWarningsNotice', () => ({
  useApplyWarningsNotice: () => ({ noticeUnseen }),
}))

vi.mock('../useDeployValidation', () => ({
  useDeployValidation: () => ({
    checkNamespaceWarnings: () => [],
    showNamespaceWarnings: vi.fn(),
    showDeployDryRunErrors,
  }),
}))

import { useYamlLoadSave } from '../useYamlLoadSave'

const IDENTITY = { apiVersion: 'apps/v1', kind: 'deployments', namespace: 'default', name: 'web' }

const SINGLE_DOC = [
  'apiVersion: apps/v1',
  'kind: deployments',
  'metadata:',
  '  name: web',
  '  namespace: default',
  'spec:',
  '  replicas: 2',
].join('\n')

// A second doc with a different name → multi-doc (forces SSA).
const MULTI_DOC = `${SINGLE_DOC}\n---\n${SINGLE_DOC.replace('name: web', 'name: api')}`

function makeSave(manifest: string) {
  const state = {
    editedManifest: ref(manifest),
    originalManifest: ref(manifest),
    cleanSnapshot: ref('clean-snapshot'),
    resourceVersion: ref('123'),
    saving: ref(false),
    showConflictDialog: ref(false),
    conflictDetails: ref([]),
  } as unknown as Parameters<typeof useYamlLoadSave>[0]['state']

  const validation = {
    originalIdentity: ref(IDENTITY),
  } as unknown as Parameters<typeof useYamlLoadSave>[0]['validation']

  const ops = useYamlLoadSave({
    props: () => ({
      mode: 'edit',
      resource: { clusterId: 'c1', namespace: 'default', kind: 'deployments', name: 'web' },
    }) as never,
    state,
    validation,
    editor: {} as never,
    onSaved: vi.fn(),
  })
  return { ops, state }
}

describe('useYamlLoadSave — edit flow', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    applyManifest.mockReset()
    getManifest.mockReset()
    successSpy.mockReset()
    showErrorSpy.mockReset()
    warningSpy.mockReset()
    confirmWithCheckbox.mockReset()
    confirm.mockReset()
    showDeployDryRunErrors.mockReset()
    noticeUnseen.mockReset()
    holdNotices.mockClear()
    releaseHold.mockReset()
    // No conflict: getManifest returns the same string as cleanSnapshot.
    getManifest.mockResolvedValue({ manifest: 'clean-snapshot', resourceVersion: '123' })
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: false })
    confirm.mockResolvedValue('confirm') // classification warnings (multi-doc) proceed
    applyManifest.mockResolvedValue({ success: true, status: 'SUCCESS' })
  })

  it('edit of single existing resource selects mode:UPDATE', async () => {
    const { ops } = makeSave(SINGLE_DOC)
    await ops.saveManifest()
    expect(applyManifest).toHaveBeenCalledWith(expect.objectContaining({ mode: 'UPDATE' }))
  })

  it('create / multi-doc / identity-change stays SSA', async () => {
    const { ops } = makeSave(MULTI_DOC)
    await ops.saveManifest()
    expect(applyManifest).toHaveBeenCalledWith(
      expect.objectContaining({ mode: 'SERVER_SIDE_APPLY' })
    )
    expect(applyManifest).not.toHaveBeenCalledWith(expect.objectContaining({ mode: 'UPDATE' }))
  })

  // ── Conditional force-apply checkbox ──
  it('single existing edit (UPDATE) uses plain confirm, no force checkbox', async () => {
    const { ops } = makeSave(SINGLE_DOC)
    await ops.saveManifest()
    // Load-bearing: the UPDATE path must NOT show the force checkbox.
    expect(confirm).toHaveBeenCalled()
    expect(confirmWithCheckbox).not.toHaveBeenCalled()
    const real = applyManifest.mock.calls.find((c) => c[0].dryRun === false)![0]
    expect(real.force).toBe(false)
  })

  it('UPDATE edit: dry-run failure + Apply Anyway still sends force:false', async () => {
    const { ops } = makeSave(SINGLE_DOC)
    applyManifest
      .mockResolvedValueOnce({ success: false, failed: 1, status: 'FAILED' }) // dry-run fails
      .mockResolvedValueOnce({ success: true, status: 'SUCCESS' }) // real apply
    showDeployDryRunErrors.mockResolvedValue(true) // user clicks "Apply Anyway"
    await ops.saveManifest()
    const real = applyManifest.mock.calls.find((c) => c[0].dryRun === false)![0]
    expect(real.force).toBe(false)
  })

  it.each([
    [false, false],
    [true, true],
  ])('SSA edit: Apply Anyway, checkbox %s → apply with force %s', async (checked, force) => {
    const { ops } = makeSave(MULTI_DOC)
    applyManifest
      .mockResolvedValueOnce({ success: false, failed: 1, status: 'FAILED' }) // dry-run fails
      .mockResolvedValueOnce({ success: true, status: 'SUCCESS' }) // real apply
    showDeployDryRunErrors.mockResolvedValue(true) // user clicks "Apply Anyway"
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: checked })
    await ops.saveManifest()
    const real = applyManifest.mock.calls.find((c) => c[0].dryRun === false)![0]
    expect(real.force).toBe(force)
  })

  it('SSA edit: a dry-run conflict opens no error dialog and is listed in the confirm dialog', async () => {
    const { ops } = makeSave(MULTI_DOC)
    applyManifest.mockResolvedValueOnce({
      success: false,
      status: 'PARTIAL_SUCCESS',
      failed: 1,
      results: [{
        documentIndex: 1, apiVersion: 'apps/v1', kind: 'Deployment', name: 'api', namespace: 'default',
        status: 'FAILED', reason: 'Conflict', errorMessage: 'Apply failed with 1 conflict',
        conflicts: [{ fieldPath: '.spec.replicas', manager: 'kube-controller-manager' }],
      }],
    }) // dry-run
    await ops.saveManifest()
    expect(showDeployDryRunErrors).not.toHaveBeenCalled()
    expect(confirmWithCheckbox.mock.calls[0][0].notes).toContain(
      '⚠ Deployment/api: .spec.replicas is managed by kube-controller-manager')
    const real = applyManifest.mock.calls.find((c) => c[0].dryRun === false)![0]
    expect(real.force).toBe(false)
  })

  it('multi-doc (SSA) edit shows force checkbox defaulted OFF', async () => {
    const { ops } = makeSave(MULTI_DOC)
    await ops.saveManifest()
    expect(confirmWithCheckbox).toHaveBeenCalledWith(
      expect.objectContaining({
        checkbox: expect.objectContaining({ defaultChecked: false }),
      })
    )
  })

  it('dry-run uses the same mode as the real apply', async () => {
    const { ops } = makeSave(SINGLE_DOC)
    await ops.saveManifest()
    const dry = applyManifest.mock.calls.find((c) => c[0].dryRun === true)![0]
    const real = applyManifest.mock.calls.find((c) => c[0].dryRun === false)![0]
    expect(dry.mode).toBe(real.mode)
  })

  it('resourceVersion injected into metadata before UPDATE', async () => {
    const { ops } = makeSave(SINGLE_DOC)
    await ops.saveManifest()
    const real = applyManifest.mock.calls.find((c) => c[0].dryRun === false)![0]
    expect(real.manifest).toContain('resourceVersion')
    expect(real.manifest).toContain('123')
  })

  it('Aborted error routes to conflict dialog', async () => {
    const { ops, state } = makeSave(SINGLE_DOC)
    // dry-run OK, real apply throws Aborted.
    applyManifest
      .mockResolvedValueOnce({ success: true, status: 'SUCCESS' }) // dry-run
      .mockRejectedValueOnce(new Error('[aborted] the object has been modified')) // apply
    await ops.saveManifest()
    expect(state.showConflictDialog.value).toBe(true)
    expect(showErrorSpy).not.toHaveBeenCalled()
  })

  it('UNCHANGED reports honest neutral state (no fake success)', async () => {
    const { ops } = makeSave(SINGLE_DOC)
    applyManifest
      .mockResolvedValueOnce({ success: true, status: 'SUCCESS' }) // dry-run
      .mockResolvedValueOnce({ success: true, status: 'UNCHANGED' }) // apply
    await ops.saveManifest()
    expect(successSpy).not.toHaveBeenCalledWith('Resource updated')
    expect(warningSpy).toHaveBeenCalledWith('No changes', expect.any(String))
  })

  it('conflict surfacing reads structured conflicts[] (empty manager → another controller)', async () => {
    const { ops, state } = makeSave(SINGLE_DOC)
    applyManifest
      .mockResolvedValueOnce({ success: true, status: 'SUCCESS' }) // dry-run
      .mockResolvedValueOnce({
        success: false,
        status: 'FAILED',
        conflicts: [{ fieldPath: 'spec.replicas', manager: '' }], // empty manager
      }) // apply
    await ops.saveManifest()
    expect(state.showConflictDialog.value).toBe(true)
    expect(state.conflictDetails.value[0].fields[0].manager).toBe('another controller')
  })

  // ── forceApply honest-UNCHANGED branch ──
  it('forceApply on UNCHANGED reports honest neutral state', async () => {
    const { ops, state } = makeSave(SINGLE_DOC)
    state.showConflictDialog.value = true // simulate an open conflict dialog
    applyManifest.mockResolvedValueOnce({ success: true, status: 'UNCHANGED' })
    await ops.forceApply()
    expect(warningSpy).toHaveBeenCalledWith('No changes', expect.any(String))
    expect(successSpy).not.toHaveBeenCalledWith('Resource updated (forced)')
    expect(state.showConflictDialog.value).toBe(false) // dialog closed on resolve
  })

  it('forceApply on a real change reports "Resource updated (forced)"', async () => {
    const { ops } = makeSave(SINGLE_DOC)
    applyManifest.mockResolvedValueOnce({
      success: true,
      status: 'SUCCESS',
      resourceVersion: '456',
    })
    await ops.forceApply()
    expect(successSpy).toHaveBeenCalledWith('Resource updated (forced)')
    expect(applyManifest).toHaveBeenCalledWith(expect.objectContaining({ force: true }))
  })
})

describe('useYamlLoadSave — the API server\'s warnings', () => {
  const warned = (warnings: string[]) => ({
    success: true, status: 'SUCCESS',
    results: [{
      documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'default',
      status: 'SUCCESS', warnings,
    }],
  })

  beforeEach(() => {
    setActivePinia(createPinia())
    applyManifest.mockReset()
    confirm.mockReset()
    confirmWithCheckbox.mockReset()
    noticeUnseen.mockReset()
    holdNotices.mockClear()
    releaseHold.mockReset()
    getManifest.mockResolvedValue({ manifest: 'clean-snapshot', resourceVersion: '123' })
    confirm.mockResolvedValue('confirm')
  })

  it('the confirmation shows the dry-run\'s; the notice gets the dry-run\'s and the write\'s', async () => {
    const { ops } = makeSave(SINGLE_DOC)
    applyManifest
      .mockResolvedValueOnce(warned(['dry-run warns']))
      .mockResolvedValueOnce(warned(['dry-run warns', 'write warns']))
    await ops.saveManifest()
    expect(confirm.mock.calls[0][0].clusterWarnings).toEqual(['Deployment/web: dry-run warns'])
    expect(noticeUnseen).toHaveBeenCalledTimes(1)
    const { clusterId, title, before, after } = noticeUnseen.mock.calls[0][0]
    expect([clusterId, title]).toEqual(['c1', 'The cluster warned while applying'])
    expect(before.rows.map((r: { text: string }) => r.text)).toEqual(['dry-run warns'])
    expect(after.rows.map((r: { text: string }) => r.text)).toEqual(['dry-run warns', 'write warns'])
  })

  it('no warnings → no block in the confirmation', async () => {
    const { ops } = makeSave(SINGLE_DOC)
    applyManifest.mockResolvedValue({ success: true, status: 'SUCCESS' })
    await ops.saveManifest()
    expect(confirm.mock.calls[0][0].clusterWarnings).toBeUndefined()
  })

  it('forceApply: every warning of its write is new (no dry-run)', async () => {
    const { ops } = makeSave(SINGLE_DOC)
    applyManifest.mockResolvedValueOnce(warned(['forced warns']))
    await ops.forceApply()
    const { before, after } = noticeUnseen.mock.calls[0][0]
    expect(before).toBeUndefined()
    expect(after.rows.map((r: { text: string }) => r.text)).toEqual(['forced warns'])
  })

  it('the conflict dialog holds notices while open, and releases them once', async () => {
    const { state } = makeSave(SINGLE_DOC)
    expect(holdNotices).not.toHaveBeenCalled()
    state.showConflictDialog.value = true
    expect(holdNotices).toHaveBeenCalledTimes(1)
    state.showConflictDialog.value = false
    expect(releaseHold).toHaveBeenCalledTimes(1)
  })
})
