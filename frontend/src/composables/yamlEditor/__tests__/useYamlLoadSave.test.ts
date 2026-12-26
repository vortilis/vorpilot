/**
 * useYamlLoadSave.test.ts — edit-flow contracts.
 *
 * Covers the mode predicate (single existing resource → UPDATE; otherwise SSA),
 * same-mode dry-run, resourceVersion injection, Aborted→conflict-dialog routing,
 * honest UNCHANGED, and structured conflicts[] surfacing (empty manager →
 * "another controller"); "Overwrite with my changes" as a full replacement over
 * the current version; a deleted object or a cluster out of reach is no conflict,
 * nor is a new version that differs only in what the Clean view hides; after a
 * write the editor shows the object as the cluster has it.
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
const replaceValue = vi.fn()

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

function makeSave(manifest: string, viewMode: 'clean' | 'full' = 'clean') {
  const onSaved = vi.fn()
  const state = {
    viewMode: ref(viewMode),
    hasUnsavedChanges: ref(false),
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
    editor: { replaceValue, setValue: vi.fn(), showDiff: ref(false), focus: vi.fn() } as never,
    onSaved,
  })
  return { ops, state, onSaved }
}

const ABORTED = new Error('rpc error: code = Aborted desc = optimistic lock conflict')
/** The object as getManifest gives it. */
const read = (manifest: string, resourceVersion: string) => ({ manifest, resourceVersion })
/** The version each write went over. */
const versions = () => applyManifest.mock.calls.map((c) => /resourceVersion: "?(\d+)/.exec(c[0].manifest)?.[1])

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
    replaceValue.mockReset()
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
    // dry-run OK, real apply throws Aborted: someone changed what the view shows.
    getManifest
      .mockResolvedValueOnce(read('clean-snapshot', '123'))
      .mockResolvedValueOnce(read('changed by others', '124'))
    applyManifest
      .mockResolvedValueOnce({ success: true, status: 'SUCCESS' }) // dry-run
      .mockRejectedValueOnce(new Error('[aborted] the object has been modified')) // apply
    await ops.saveManifest()
    expect(state.showConflictDialog.value).toBe(true)
    expect(showErrorSpy).not.toHaveBeenCalled()
    expect(warningSpy).toHaveBeenCalledWith(
      'Conflict detected', 'The object changed in the cluster while you were editing. Nothing was written.')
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
    expect(successSpy).not.toHaveBeenCalled()
    expect(state.showConflictDialog.value).toBe(false) // dialog closed on resolve
  })

  it.each([['clean', true], ['full', false]] as const)(
    'both writes of a save from the %s view say so (fromExport %s)',
    async (viewMode, fromExport) => {
      const { ops } = makeSave(SINGLE_DOC, viewMode)
      await ops.saveManifest()
      expect(applyManifest.mock.calls.map((c) => c[0].fromExport)).toEqual([fromExport, fromExport])
    })

  it.each([['clean', true], ['full', false]] as const)(
    'forceApply replaces the object over the version the cluster has now (%s view)',
    async (viewMode, fromExport) => {
      const { ops } = makeSave(SINGLE_DOC, viewMode)
      getManifest.mockResolvedValue({ manifest: 'changed by others', resourceVersion: '455' })
      applyManifest.mockResolvedValueOnce({ success: true, status: 'SUCCESS', resourceVersion: '456' })
      await ops.forceApply()
      expect(applyManifest).toHaveBeenCalledTimes(1)
      const sent = applyManifest.mock.calls[0][0]
      expect(sent).toMatchObject({ clusterId: 'c1', mode: 'UPDATE', force: false, fromExport })
      expect(sent.manifest).toContain('resourceVersion: "455"')
      expect(sent.manifest).toContain('replicas: 2')
      expect(successSpy).toHaveBeenCalledWith('Resource overwritten')
    })

  describe('several documents: what they no longer have', () => {
    const result = (removedFields: string[]) => ({
      success: true, status: 'SUCCESS', total: 2, successful: 2, failed: 0,
      results: ['web', 'api'].map((name, documentIndex) => ({
        documentIndex, apiVersion: 'apps/v1', kind: 'deployments', name, namespace: 'default', status: 'SUCCESS', action: 'UPDATED',
        preview: {
          digest: `d-${name}`, removedFields: name === 'web' ? removedFields : [], removedOmitted: 0,
          changedLists: [], keptFields: [], overriddenFields: [], overriddenOmitted: 0,
        },
      })),
    })
    const sent = { clusterId: 'c1', manifest: MULTI_DOC, mode: 'SERVER_SIDE_APPLY', fromExport: true, removeMissing: true }
    const confirmed = [{ documentIndex: 0, digest: 'd-web' }, { documentIndex: 1, digest: 'd-api' }]
    const removed = [{ resource: 'deployments/web', lines: ['spec.paused'] }]

    it('forceApply asks before anything is removed, and writes what was agreed to', async () => {
      const { ops } = makeSave(MULTI_DOC)
      applyManifest.mockResolvedValue(result(['spec.paused']))
      await ops.forceApply()
      expect(confirm).toHaveBeenCalledTimes(1)
      expect(confirm.mock.calls[0][0]).toMatchObject({ confirmLabel: 'Overwrite', danger: true, deployPreview: { removed } })
      expect(applyManifest.mock.calls).toEqual([
        [{ ...sent, dryRun: true, force: true }],
        [{ ...sent, dryRun: false, force: true, confirmed }],
      ])
      expect(successSpy).toHaveBeenCalledWith('Applied', '2 resources applied with force')
    })

    it('forceApply: no → nothing is written, the text stays', async () => {
      const { ops, state } = makeSave(MULTI_DOC)
      applyManifest.mockResolvedValue(result(['spec.paused']))
      confirm.mockResolvedValue('cancel')
      await ops.forceApply()
      expect(applyManifest).toHaveBeenCalledTimes(1)
      expect(state.editedManifest.value).toBe(MULTI_DOC)
      expect(state.saving.value).toBe(false)
      expect(successSpy).not.toHaveBeenCalled()
    })

    it('forceApply over an older hub says that removed lines stay', async () => {
      const { ops } = makeSave(MULTI_DOC)
      const older = result([])
      applyManifest.mockResolvedValue({ ...older, results: older.results.map((r) => ({ ...r, preview: undefined })) })
      await ops.forceApply()
      expect(confirm.mock.calls[0][0].notes[0]).toContain('lines removed from the file stay in the cluster')
    })

    it('forceApply asks nothing when nothing is removed', async () => {
      const { ops } = makeSave(MULTI_DOC)
      applyManifest.mockResolvedValue(result([]))
      await ops.forceApply()
      expect(confirm).not.toHaveBeenCalled()
      expect(applyManifest).toHaveBeenCalledTimes(2)
    })

    it('saveManifest shows it in the confirmation, in red', async () => {
      const { ops } = makeSave(MULTI_DOC)
      applyManifest.mockResolvedValue(result(['spec.paused']))
      await ops.saveManifest()
      expect(confirmWithCheckbox.mock.calls[0][0]).toMatchObject({ danger: true, deployPreview: { removed } })
      expect(applyManifest).toHaveBeenLastCalledWith({ ...sent, dryRun: false, force: false, confirmed })
    })

    it('saveManifest says what the dry-run found: a second object that is there is updated, not created', async () => {
      const { ops } = makeSave(MULTI_DOC)
      const found = result([])
      for (const [actions, message] of [
        [['UPDATED', 'UPDATED'], 'Update 2 resource(s).'],
        [['UNCHANGED', 'CREATED'], 'Create 1 new resource(s), 1 unchanged.'],
      ] as const) {
        confirmWithCheckbox.mockClear()
        applyManifest.mockResolvedValue({ ...found, results: found.results.map((r, i) => ({ ...r, action: actions[i] })) })
        await ops.saveManifest()
        expect(confirmWithCheckbox.mock.calls[0][0].message).toBe(message)
      }
    })
  })

  it('forceApply: the object changed again → the conflict dialog again, no error', async () => {
    const { ops, state } = makeSave(SINGLE_DOC)
    getManifest
      .mockResolvedValueOnce(read('changed by others', '124'))
      .mockResolvedValueOnce(read('changed again', '125'))
    applyManifest.mockRejectedValueOnce(ABORTED)
    await ops.forceApply()
    expect(state.showConflictDialog.value).toBe(true)
    expect(showErrorSpy).not.toHaveBeenCalled()
    expect(successSpy).not.toHaveBeenCalled()
  })

  it('a deleted object is said to be deleted, not changed by someone else', async () => {
    const gone = 'This object no longer exists in the cluster. Your text is still in the editor.'
    const { ops, state } = makeSave(SINGLE_DOC)
    getManifest.mockRejectedValue(new Error(
      'rpc error: code = NotFound desc = get manifest failed: failed to get resource default/web: deployments.apps "web" not found'))
    await ops.saveManifest()
    expect(showErrorSpy).toHaveBeenLastCalledWith('Cannot save', gone)
    await ops.forceApply()
    expect(showErrorSpy).toHaveBeenLastCalledWith('Overwrite failed', gone)
    expect(state.showConflictDialog.value).toBe(false)
    expect(applyManifest).not.toHaveBeenCalled()
    expect(state.saving.value).toBe(false)
  })

  it.each([
    ['[unavailable] connection refused', 'Service unavailable: connection refused'],
    ['rpc error: code = NotFound desc = cluster context not found', 'Not found: cluster context not found'],
  ])('a cluster out of reach is no conflict and no deleted object: %s', async (raw, shown) => {
    const { ops, state } = makeSave(SINGLE_DOC)
    getManifest.mockRejectedValue(new Error(raw))
    await ops.saveManifest()
    expect(showErrorSpy).toHaveBeenCalledWith('Cannot save', shown)
    expect(state.showConflictDialog.value).toBe(false)
  })

  // ── Some documents written, some not ──
  const partial = (reason: string) => ({
    success: true, status: 'PARTIAL_SUCCESS', total: 2, successful: 1, failed: 1, resourceVersion: '456',
    results: [
      { documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'default', status: 'FAILED', reason, errorMessage: 'no luck' },
      { documentIndex: 1, apiVersion: 'apps/v1', kind: 'Deployment', name: 'api', namespace: 'default', status: 'SUCCESS' },
    ],
  })

  it.each(['saveManifest', 'forceApply'] as const)('%s: a document that failed is named; the text stays unsaved', async (call) => {
    const { ops, state, onSaved } = makeSave(MULTI_DOC)
    state.originalManifest.value = 'as loaded'
    applyManifest.mockImplementation(async (r) => (r.dryRun ? { success: true, status: 'SUCCESS' } : partial('Forbidden')))
    await ops[call]()
    expect(showErrorSpy).toHaveBeenCalledWith(
      call === 'forceApply' ? 'Overwrite failed' : 'Apply failed', '1 of 2 resources not applied. Deployment/web: no luck')
    expect(successSpy).not.toHaveBeenCalled()
    expect(onSaved).not.toHaveBeenCalled()
    expect(state.originalManifest.value).toBe('as loaded')
  })

  it('a document whose object changed in the cluster opens the conflict dialog', async () => {
    const { ops, state, onSaved } = makeSave(MULTI_DOC)
    applyManifest.mockImplementation(async (r) => (r.dryRun ? { success: true, status: 'SUCCESS' } : partial('Conflict')))
    await ops.saveManifest()
    expect(state.showConflictDialog.value).toBe(true)
    expect(warningSpy).toHaveBeenCalledWith('Resource changed on server', 'Deployment/web')
    expect(onSaved).not.toHaveBeenCalled()
  })

  it('large integers reach the cluster with every digit', async () => {
    const { ops } = makeSave(SINGLE_DOC.replace('replicas: 2', 'big: 9007199254740993'))
    await ops.forceApply()
    expect(applyManifest.mock.calls[0][0].manifest).toContain('big: 9007199254740993')
  })

  // ── A new version with nothing new in the Clean view (the status) ──
  it('a status changed since the load is no conflict: the save goes over the new version', async () => {
    const { ops, state } = makeSave(SINGLE_DOC)
    getManifest.mockResolvedValue(read('clean-snapshot', '150'))
    await ops.saveManifest()
    expect(versions()).toEqual(['150', '150'])
    expect(state.showConflictDialog.value).toBe(false)
    expect(successSpy).toHaveBeenCalledWith('Resource updated')
  })

  it('nor is one changed during the confirmation: the write is repeated', async () => {
    const { ops, state } = makeSave(SINGLE_DOC)
    getManifest
      .mockResolvedValueOnce(read('clean-snapshot', '123'))
      .mockResolvedValue(read('clean-snapshot', '124'))
    applyManifest
      .mockResolvedValueOnce({ success: true, status: 'SUCCESS' }) // dry-run
      .mockRejectedValueOnce(ABORTED)
    await ops.saveManifest()
    expect(versions()).toEqual(['123', '123', '124'])
    expect(applyManifest.mock.calls.map((c) => c[0].dryRun)).toEqual([true, false, false])
    expect(state.showConflictDialog.value).toBe(false)
  })

  it('a version that never stands still ends in the dialog', async () => {
    const { ops, state } = makeSave(SINGLE_DOC)
    applyManifest.mockRejectedValue(ABORTED)
    await ops.forceApply()
    expect(applyManifest).toHaveBeenCalledTimes(3)
    expect(state.showConflictDialog.value).toBe(true)
  })

  it('the Full view shows the status, and would write the old one: a conflict', async () => {
    const { ops, state } = makeSave(SINGLE_DOC, 'full')
    getManifest.mockResolvedValue(read('clean-snapshot', '150'))
    applyManifest.mockRejectedValue(ABORTED)
    await ops.saveManifest()
    expect(versions()).toEqual(['123'])
    expect(state.showConflictDialog.value).toBe(true)
  })

  // ── After a write ──
  const written = () => applyManifest.mockResolvedValue({ success: true, status: 'SUCCESS', resourceVersion: '200' })

  it.each(['saveManifest', 'forceApply'] as const)('%s: what others added since the write is shown, so the next save keeps it', async (call) => {
    const { ops, state } = makeSave(SINGLE_DOC)
    written()
    getManifest.mockResolvedValueOnce(read('clean-snapshot', '123')).mockResolvedValue(read('with a finalizer', '201'))
    await ops[call]()
    expect(replaceValue).toHaveBeenCalledWith('with a finalizer')
    expect(state.editedManifest.value).toBe('with a finalizer')
    expect(state.originalManifest.value).toBe('with a finalizer')
    expect(state.cleanSnapshot.value).toBe('with a finalizer')
    expect(state.resourceVersion.value).toBe('201')
  })

  it('an editor that shows the object as it is stays untouched', async () => {
    const { ops } = makeSave(SINGLE_DOC)
    written()
    getManifest.mockResolvedValueOnce(read('clean-snapshot', '123')).mockResolvedValue(read(SINGLE_DOC, '200'))
    await ops.saveManifest()
    expect(replaceValue).not.toHaveBeenCalled()
  })

  it('the Full view shows the version written, not the one before', async () => {
    const { ops, state } = makeSave(SINGLE_DOC, 'full')
    written()
    getManifest.mockImplementation(async (r) => (r.exportMode ? read('clean-snapshot', '200') : read('full text', '200')))
    await ops.saveManifest()
    expect(state.editedManifest.value).toBe('full text')
    expect(state.cleanSnapshot.value).toBe('clean-snapshot')
  })

  const REORDERED = 'kind: deployments\napiVersion: apps/v1\nspec: {replicas: 2}\nmetadata: {namespace: default, name: web}\n'
  const WITH_FINALIZER = `${SINGLE_DOC}\nfinalizers: [x]`

  // A webhook changes the object in our own write: its version alone tells nothing.
  it.each([
    ['saveManifest', 'the object is what was sent: the next save goes over it', REORDERED, REORDERED],
    ['forceApply', 'the object is what was sent: the next save goes over it', REORDERED, REORDERED],
    ['saveManifest', 'something was added: the next save finds the old snapshot and asks', WITH_FINALIZER, 'clean-snapshot'],
    ['forceApply', 'something was added: the next save finds the old snapshot and asks', WITH_FINALIZER, 'clean-snapshot'],
  ] as const)('%s: text typed during the write is kept, unsaved, its tab open; %s', async (call, _, now, snapshot) => {
    const { ops, state, onSaved } = makeSave(SINGLE_DOC)
    getManifest.mockResolvedValueOnce(read('clean-snapshot', '123')).mockResolvedValue(read(now, '200'))
    applyManifest.mockImplementation(async (r) => {
      if (!r.dryRun) state.editedManifest.value = 'typed on'
      return { success: true, status: 'SUCCESS', resourceVersion: '200' }
    })
    await ops[call]()
    expect(state.editedManifest.value).toBe('typed on')
    expect(state.originalManifest.value).toBe(SINGLE_DOC)
    expect(replaceValue).not.toHaveBeenCalled()
    expect(onSaved).not.toHaveBeenCalled()
    expect(state.cleanSnapshot.value).toBe(snapshot)
  })

  it('the edited object written, another not: the next save is over our own write', async () => {
    const { ops, state } = makeSave(MULTI_DOC)
    const result = partial('Forbidden')
    result.results[0] = { ...result.results[0], kind: 'deployments', status: 'SUCCESS' }
    result.results[1] = { ...result.results[1], status: 'FAILED', errorMessage: 'no luck' } as never
    getManifest.mockResolvedValueOnce(read('clean-snapshot', '123')).mockResolvedValue(read('ours', '201'))
    applyManifest.mockImplementation(async (r) => (r.dryRun ? { success: true, status: 'SUCCESS' } : result))
    await ops.saveManifest()
    expect([state.cleanSnapshot.value, state.resourceVersion.value]).toEqual(['ours', '201'])
    expect(state.editedManifest.value).toBe(MULTI_DOC)
  })

  // ── One write at a time ──
  it('the write is of the view and the version the save began with, whatever the editor shows by then', async () => {
    const { ops, state } = makeSave(SINGLE_DOC)
    confirm.mockImplementation(async () => {
      state.viewMode.value = 'full'
      state.cleanSnapshot.value = 'theirs'
      state.resourceVersion.value = '300'
      return 'confirm'
    })
    await ops.saveManifest()
    expect(versions()).toEqual(['123', '123'])
    expect(applyManifest.mock.calls.map((c) => c[0].fromExport)).toEqual([true, true])
  })

  it('during a save the view does not switch and no second save starts', async () => {
    const { ops, state } = makeSave(SINGLE_DOC)
    let answer: (result: string) => void = () => {}
    confirm.mockImplementation(() => new Promise((resolve) => { answer = resolve }))
    const save = ops.saveManifest()
    await vi.waitFor(() => expect(confirm).toHaveBeenCalledTimes(1))
    await ops.toggleViewMode('full')
    await ops.saveManifest()
    expect(state.viewMode.value).toBe('clean')
    expect(confirm).toHaveBeenCalledTimes(1)
    answer('confirm')
    await save
    expect(applyManifest).toHaveBeenCalledTimes(2)
  })

  it('text typed while another view is read is not thrown away', async () => {
    const { ops, state } = makeSave(SINGLE_DOC)
    getManifest.mockImplementation(async () => {
      state.editedManifest.value = 'typed on'
      return read('full text', '124')
    })
    await ops.toggleViewMode('full')
    expect([state.viewMode.value, state.editedManifest.value]).toEqual(['clean', 'typed on'])
    expect(warningSpy).toHaveBeenCalledWith('View not switched', expect.any(String))
  })

  it('several documents stay in the editor after a write', async () => {
    const { ops, state } = makeSave(MULTI_DOC)
    applyManifest.mockResolvedValue({ success: true, status: 'SUCCESS', total: 2, successful: 1, unchanged: 1, failed: 0 })
    getManifest.mockResolvedValueOnce(read('clean-snapshot', '123')).mockResolvedValue(read('now', '201'))
    await ops.saveManifest()
    expect(successSpy).toHaveBeenCalledWith('Applied', '1 resources applied, 1 unchanged')
    expect(state.editedManifest.value).toBe(MULTI_DOC)
    expect(state.cleanSnapshot.value).toBe('now')
  })

  it('a view that could not be switched stays: the save still says what its text lacks', async () => {
    const { ops, state } = makeSave(SINGLE_DOC)
    getManifest.mockRejectedValueOnce(new Error('[unavailable] x'))
    await ops.toggleViewMode('full')
    expect(state.viewMode.value).toBe('clean')
    await ops.saveManifest()
    expect(applyManifest.mock.calls.map((c) => c[0].fromExport)).toEqual([true, true])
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
