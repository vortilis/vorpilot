/**
 * useYamlDeploy.test.ts — force-apply contract of the deploy flow.
 *
 * Asserts the deploy flow never pre-resolves field-ownership conflicts:
 *  - the dry-run applyManifest call passes force:false (surface conflicts honestly)
 *  - the force-apply confirmation checkbox defaults to false
 *  - Deploy Anyway skips dry-run errors only: force comes from the checkbox alone
 *  - a field-ownership conflict is not an error: it opens no error dialog and
 *    is listed in the confirm dialog
 *
 * Drives the real useYamlDeploy.deployManifest() with capturing mocks for the
 * Scout client and the dialog store.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { ref, computed } from 'vue'

// ── Capturing spies (module scope so the factory mocks can close over them) ──
const applyManifest = vi.fn()
const confirmWithCheckbox = vi.fn()
const showDeployDryRunErrors = vi.fn()

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ applyManifest }),
}))

vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({ success: vi.fn(), error: vi.fn(), warning: vi.fn() }),
}))

vi.mock('@/stores/actionDialogsStore', () => ({
  useActionDialogsStore: () => ({ confirm: vi.fn(), confirmWithCheckbox }),
}))

vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => ({ isNamespaced: () => true }),
}))

vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({ namespace: '' }),
}))

vi.mock('@/stores/yamlEditorHistoryStore', () => ({
  useYamlEditorHistoryStore: () => ({ addEntry: vi.fn() }),
}))

vi.mock('../useDeployValidation', () => ({
  useDeployValidation: () => ({
    checkNamespaceWarnings: () => [],
    showNamespaceWarnings: vi.fn(),
    showDeployDryRunErrors,
  }),
}))

const noticeUnseen = vi.fn()
vi.mock('@/composables/useApplyWarningsNotice', () => ({
  useApplyWarningsNotice: () => ({ noticeUnseen }),
}))

// Import AFTER mocks
import { useYamlDeploy } from '../useYamlDeploy'

const VALID_MANIFEST = [
  'apiVersion: apps/v1',
  'kind: Deployment',
  'metadata:',
  '  name: web',
  '  namespace: default',
  'spec:',
  '  replicas: 1',
].join('\n')

const APPLIED = { success: true, status: 'SUCCESS', results: [], successful: 1 }

function failedDryRun(extra: Record<string, unknown> = {}) {
  return {
    success: false,
    status: 'FAILED',
    message: '',
    results: [{
      documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'default',
      status: 'FAILED', action: 'UPDATED', errorMessage: 'admission webhook denied the request', ...extra,
    }],
  }
}

function makeDeploy(manifest = VALID_MANIFEST) {
  const state = {
    editedManifest: ref(manifest),
    originalManifest: ref(''),
    saving: ref(false),
  } as unknown as Parameters<typeof useYamlDeploy>[0]['state']

  return useYamlDeploy({
    props: () => ({ clusterId: 'c1', createMode: true }) as never,
    state,
    templates: {
      activeTemplateShortName: ref<string | null>(null),
      activeTemplate: computed(() => null),
    },
    onDeployed: vi.fn(),
  })
}

describe('useYamlDeploy — force defaults', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    applyManifest.mockReset()
    confirmWithCheckbox.mockReset()
    showDeployDryRunErrors.mockReset()
    // Dry-run resolves clean; user cancels at the confirm so we only assert the
    // dry-run call + checkbox config (no real apply needed for these contracts).
    applyManifest.mockResolvedValue({ success: true, status: 'SUCCESS', results: [] })
    confirmWithCheckbox.mockResolvedValue({ result: 'cancel', checkboxValue: false })
  })

  it('dry-run uses force:false so conflicts surface honestly', async () => {
    const { deployManifest } = makeDeploy()
    await deployManifest()
    expect(applyManifest).toHaveBeenNthCalledWith(
      1,
      expect.objectContaining({ dryRun: true, force: false })
    )
  })

  it('force checkbox defaults to false', async () => {
    const { deployManifest } = makeDeploy()
    await deployManifest()
    expect(confirmWithCheckbox).toHaveBeenCalledTimes(1)
    const arg = confirmWithCheckbox.mock.calls[0][0]
    expect(arg.checkbox.defaultChecked).toBe(false)
  })

  it.each([
    [false, false],
    [true, true],
  ])('Deploy Anyway, checkbox %s → apply with force %s', async (checked, force) => {
    applyManifest.mockReset()
    applyManifest.mockResolvedValueOnce(failedDryRun()).mockResolvedValueOnce(APPLIED)
    showDeployDryRunErrors.mockResolvedValue(true)
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: checked })

    await makeDeploy().deployManifest()

    expect(showDeployDryRunErrors).toHaveBeenCalledTimes(1)
    expect(applyManifest).toHaveBeenNthCalledWith(2, expect.objectContaining({ dryRun: false, force }))
  })

  it('a field-ownership conflict opens no error dialog and is listed in the confirm dialog', async () => {
    applyManifest.mockReset()
    applyManifest.mockResolvedValueOnce(failedDryRun({
      reason: 'Conflict',
      errorMessage: 'Apply failed with 1 conflict',
      conflicts: [{ fieldPath: '.spec.replicas', manager: 'kube-controller-manager' }],
    })).mockResolvedValueOnce(APPLIED)
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: false })

    await makeDeploy().deployManifest()

    expect(showDeployDryRunErrors).not.toHaveBeenCalled()
    expect(confirmWithCheckbox.mock.calls[0][0].notes).toContain(
      '⚠ Deployment/web: .spec.replicas is managed by kube-controller-manager')
    expect(applyManifest).toHaveBeenNthCalledWith(2, expect.objectContaining({ dryRun: false, force: false }))
  })

  it('what the file no longer has is shown, and the write takes what was agreed to', async () => {
    const results = [{
      documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'default', status: 'SUCCESS', action: 'UPDATED',
      preview: {
        digest: 'd', removedFields: ['spec.paused'], removedOmitted: 0, changedLists: [], keptFields: [],
        overriddenFields: [], overriddenOmitted: 0,
      },
    }]
    applyManifest.mockReset()
    applyManifest.mockResolvedValueOnce({ success: true, status: 'SUCCESS', results }).mockResolvedValueOnce(APPLIED)
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: false })

    await makeDeploy().deployManifest()

    expect(applyManifest.mock.calls[0][0]).toMatchObject({ dryRun: true, removeMissing: true })
    const shown = confirmWithCheckbox.mock.calls[0][0]
    expect(shown.deployPreview.removed).toEqual([{ resource: 'Deployment/web', lines: ['spec.paused'] }])
    expect(shown).toMatchObject({ danger: true, notes: [] })
    expect(applyManifest.mock.calls[1][0]).toMatchObject({
      dryRun: false, removeMissing: true, confirmed: [{ documentIndex: 0, digest: 'd' }],
    })
  })
})

describe('useYamlDeploy — the API server\'s warnings', () => {
  const warned = (warnings: string[], status = 'SUCCESS') => ({
    success: true, status, successful: 1,
    results: [{
      documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'default',
      status, action: 'CREATED', warnings,
    }],
  })

  beforeEach(() => {
    setActivePinia(createPinia())
    applyManifest.mockReset()
    confirmWithCheckbox.mockReset()
    noticeUnseen.mockReset()
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: false })
  })

  it('the confirmation shows the dry-run\'s; the notice is asked with the dry-run\'s and the write\'s', async () => {
    applyManifest
      .mockResolvedValueOnce(warned(['would violate PodSecurity']))
      .mockResolvedValueOnce(warned(['would violate PodSecurity', 'new on write']))
    await makeDeploy().deployManifest()

    expect(confirmWithCheckbox.mock.calls[0][0].clusterWarnings).toEqual([
      'Deployment/web: would violate PodSecurity',
    ])
    const { clusterId, before, after } = noticeUnseen.mock.calls[0][0]
    expect(clusterId).toBe('c1')
    expect(before.rows.map((r: { text: string }) => r.text)).toEqual(['would violate PodSecurity'])
    expect(after.rows.map((r: { text: string }) => r.text)).toEqual(['would violate PodSecurity', 'new on write'])
  })

  it('declined → no write, no notice', async () => {
    applyManifest.mockResolvedValueOnce(warned(['x']))
    confirmWithCheckbox.mockResolvedValue({ result: 'cancel', checkboxValue: false })
    await makeDeploy().deployManifest()
    expect(applyManifest).toHaveBeenCalledTimes(1)
    expect(noticeUnseen).not.toHaveBeenCalled()
  })
})

describe('useYamlDeploy — lists', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    applyManifest.mockReset()
    confirmWithCheckbox.mockReset()
    applyManifest.mockResolvedValue({ success: true, status: 'SUCCESS', results: [] })
    confirmWithCheckbox.mockResolvedValue({ result: 'cancel', checkboxValue: false })
  })

  it('a kind List deploys as its items, one document each', async () => {
    const list = [
      'apiVersion: v1',
      'kind: List',
      'items:',
      '- {apiVersion: v1, kind: ConfigMap, metadata: {name: a, namespace: default}}',
      '- {apiVersion: v1, kind: ConfigMap, metadata: {name: b, namespace: default}}',
    ].join('\n')
    await makeDeploy(list).deployManifest()

    const sent: string = applyManifest.mock.calls[0][0].manifest
    expect(sent).not.toContain('kind: List')
    expect(sent.split(/^---$/m)).toHaveLength(2)
    expect(sent).toContain('name: a')
    expect(sent).toContain('name: b')
  })
})
