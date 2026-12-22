/**
 * useMacroToolbar.test.ts — the macro toolbar: hasMacrosAssigned (the custom
 * macros grid, slots 2-9) and the deploy / undeploy flows. Macro #1 (debugPod)
 * is rendered separately in MacroToolbar.vue and is NOT covered by
 * hasMacrosAssigned. No licence tier gates any slot.
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { ref, computed } from 'vue'

// ─────────────────────────────────────────────────────────────────────────
// Mocks: stub the Scout client, notifications, dialog store, keyboard layer,
// and other heavy deps so the composable can be instantiated outside a real
// component setup.
// ─────────────────────────────────────────────────────────────────────────

// Capturing spies shared with the deploy-flow tests.
const applyManifest = vi.fn()
const confirmWithCheckbox = vi.fn()
const successSpy = vi.fn()
const showErrorSpy = vi.fn()
// Undeploy flow: the macro toolbar delegates to the shared delete core.
const deleteManifestResources = vi.fn()
const showDeployDryRunErrors = vi.fn()

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ applyManifest }),
}))

vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({
    success: successSpy,
    error: showErrorSpy,
    warning: vi.fn(),
  }),
}))

vi.mock('@/stores/actionDialogsStore', () => ({
  useActionDialogsStore: () => ({
    confirm: vi.fn(),
    confirmWithCheckbox,
    startBulkProgress: vi.fn(),
    updateBulkNodeStatus: vi.fn(),
  }),
}))

vi.mock('@/composables/yamlEditor/useDeployValidation', () => ({
  useDeployValidation: () => ({
    checkNamespaceWarnings: () => [],
    showNamespaceWarnings: vi.fn(),
    showDeployDryRunErrors,
  }),
}))

vi.mock('@/composables/keyboard', () => ({
  useKeyboardLayer: vi.fn(),
}))

vi.mock('@/composables/yamlEditor/useManifestDelete', () => ({
  useManifestDelete: () => ({ deleteManifestResources }),
}))

vi.mock('@/composables/usePlatform', () => ({
  isMac: () => false,
}))

vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({ namespace: '' }),
}))

vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => ({ isNamespaced: () => true }),
}))

const noticeUnseen = vi.fn()
vi.mock('@/composables/useApplyWarningsNotice', () => ({
  useApplyWarningsNotice: () => ({ noticeUnseen }),
}))

// Templates store is the central piece for this test — keep it reactive.
const mockTemplates = ref<Array<{ id: string; macroNumber?: number; shortName: string; description?: string; content: string }>>([])

vi.mock('@/stores/yamlTemplatesStore', () => ({
  useYamlTemplatesStore: () => ({
    templates: computed(() => mockTemplates.value).value,
    getByMacroNumber: (n: number) => mockTemplates.value.find(t => t.macroNumber === n),
    // Built-in slot: Node here; the Shell flows live in useMacroToolbar.builtin.test.ts.
    effectiveBuiltinMode: 'node',
    getBuiltin: (mode: string) => mode === 'node'
      ? mockTemplates.value.find(t => t.macroNumber === 1)
      : { shortName: 'shellPod', content: 'kind: Pod' },
  }),
  MACRO_NUMBERS: [2, 3, 4, 5, 6, 7, 8, 9] as const,
  DEFAULT_MACRO_NUMBER: 1,
}))

// The built-in set helpers: Node passes through, Shell has no namespace here.
vi.mock('../useBuiltinPodSet', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../useBuiltinPodSet')>()),
  useBuiltinPodSet: () => ({
    prepare: (mode: string, content: string) =>
      mode === 'node' ? { ok: true, manifest: content } : { ok: false, reason: 'namespace' },
    warnSkipped: vi.fn(),
    checkNamespacesNotTerminating: async () => true,
    inspectPods: async () => [],
    terminated: () => [],
    checkRecreatable: async () => false,
    planRecreation: async () => ({ pods: new Map(), existing: new Set() }),
    settleFailures: async (_plan: unknown, failures: unknown[]) => failures,
    recreatePods: vi.fn(),
    confirmDeployWithoutAccess: vi.fn(),
    showApplyFailures: vi.fn(),
  }),
}))

// ─────────────────────────────────────────────────────────────────────────
// Import AFTER mocks
// ─────────────────────────────────────────────────────────────────────────
import { useMacroToolbar } from '../useMacroToolbar'

// ─────────────────────────────────────────────────────────────────────────
// Tests
// ─────────────────────────────────────────────────────────────────────────

describe('useMacroToolbar — hasMacrosAssigned', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockTemplates.value = []
  })

  test('returns true when custom macros exist', () => {
    mockTemplates.value = [
      { id: 't1', macroNumber: 2, shortName: 'foo', content: 'apiVersion: v1' },
      { id: 't2', macroNumber: 3, shortName: 'bar', content: 'apiVersion: v1' },
    ]

    const { hasMacrosAssigned } = useMacroToolbar({ clusterId: 'c1' })
    expect(hasMacrosAssigned.value).toBe(true)
  })

  test('returns false when no custom macros assigned', () => {
    mockTemplates.value = [] // No macros at all

    const { hasMacrosAssigned } = useMacroToolbar({ clusterId: 'c1' })
    expect(hasMacrosAssigned.value).toBe(false)
  })

  test('returns false when only default template (macroNumber undefined) exists', () => {
    mockTemplates.value = [
      { id: 'default', shortName: 'debugPod', content: 'apiVersion: v1' }, // No macroNumber
    ]

    const { hasMacrosAssigned } = useMacroToolbar({ clusterId: 'c1' })
    expect(hasMacrosAssigned.value).toBe(false)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Honest-UNCHANGED + force-default-OFF deploy flow
// ─────────────────────────────────────────────────────────────────────────

const VALID_MACRO_MANIFEST = [
  'apiVersion: apps/v1',
  'kind: Deployment',
  'metadata:',
  '  name: web',
  '  namespace: default',
  'spec:',
  '  replicas: 1',
].join('\n')

describe('useMacroToolbar — deploy flow', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockTemplates.value = [
      { id: 't2', macroNumber: 2, shortName: 'web', content: VALID_MACRO_MANIFEST },
    ]
    applyManifest.mockReset()
    confirmWithCheckbox.mockReset()
    successSpy.mockReset()
    showErrorSpy.mockReset()
  })

  test('macro force checkbox defaults to false', async () => {
    applyManifest.mockResolvedValue({ success: true, status: 'SUCCESS', results: [] })
    confirmWithCheckbox.mockResolvedValue({ result: 'cancel', checkboxValue: false })

    const { executeMacro } = useMacroToolbar({ clusterId: 'c1' })
    await executeMacro(2)

    expect(confirmWithCheckbox).toHaveBeenCalledTimes(1)
    expect(confirmWithCheckbox.mock.calls[0][0].checkbox.defaultChecked).toBe(false)
    // Dry-run is honest too.
    expect(applyManifest).toHaveBeenNthCalledWith(
      1,
      expect.objectContaining({ dryRun: true, force: false })
    )
  })

  test('macro UNCHANGED reports honest state', async () => {
    // dry-run clean, confirm, then apply resolves UNCHANGED.
    applyManifest
      .mockResolvedValueOnce({ success: true, status: 'SUCCESS', results: [] }) // dry-run
      .mockResolvedValueOnce({
        success: true,
        status: 'UNCHANGED',
        successful: 0,
        unchanged: 1,
        results: [],
      }) // apply
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: false })

    const { executeMacro } = useMacroToolbar({ clusterId: 'c1' })
    await executeMacro(2)

    expect(successSpy).toHaveBeenCalledWith('No changes', expect.any(String))
    expect(successSpy).not.toHaveBeenCalledWith(
      expect.stringContaining('Deployed'),
      expect.anything()
    )
  })

  test.each([
    [false, false],
    [true, true],
  ])('Deploy Anyway, checkbox %s → apply with force %s', async (checked, force) => {
    applyManifest
      .mockResolvedValueOnce({
        success: false,
        status: 'FAILED',
        message: '',
        results: [{
          documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'default',
          status: 'FAILED', errorMessage: 'admission webhook denied the request',
        }],
      }) // dry-run
      .mockResolvedValueOnce({ success: true, status: 'SUCCESS', successful: 1, results: [] }) // apply
    showDeployDryRunErrors.mockResolvedValueOnce(true)
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: checked })

    const { executeMacro } = useMacroToolbar({ clusterId: 'c1' })
    await executeMacro(2)

    expect(applyManifest).toHaveBeenNthCalledWith(2, expect.objectContaining({ dryRun: false, force }))
  })

  test('a field-ownership conflict opens no error dialog and is listed in the confirm dialog', async () => {
    showDeployDryRunErrors.mockClear()
    applyManifest
      .mockResolvedValueOnce({
        success: false,
        status: 'FAILED',
        message: '',
        results: [{
          documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'default',
          status: 'FAILED', reason: 'Conflict', errorMessage: 'Apply failed with 1 conflict',
          conflicts: [{ fieldPath: '.spec.replicas', manager: 'kube-controller-manager' }],
        }],
      }) // dry-run
      .mockResolvedValueOnce({ success: true, status: 'SUCCESS', successful: 1, results: [] }) // apply
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: false })

    const { executeMacro } = useMacroToolbar({ clusterId: 'c1' })
    await executeMacro(2)

    expect(showDeployDryRunErrors).not.toHaveBeenCalled()
    expect(confirmWithCheckbox.mock.calls[0][0].notes).toContain(
      '⚠ Deployment/web: .spec.replicas is managed by kube-controller-manager')
  })

  test('a custom slot: the dry-run\'s warnings in the confirmation, the write\'s compared with them', async () => {
    noticeUnseen.mockReset()
    const warned = (warnings: string[]) => ({
      success: true, status: 'SUCCESS', successful: 1,
      results: [{
        documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'default',
        status: 'SUCCESS', action: 'CREATED', warnings,
      }],
    })
    applyManifest.mockResolvedValueOnce(warned(['dry'])).mockResolvedValueOnce(warned(['dry', 'write']))
    confirmWithCheckbox.mockResolvedValue({ result: 'confirm', checkboxValue: false })

    await useMacroToolbar({ clusterId: 'c1' }).executeMacro(2)

    expect(confirmWithCheckbox.mock.calls[0][0].clusterWarnings).toEqual(['Deployment/web: dry'])
    const { clusterId, before, after } = noticeUnseen.mock.calls[0][0]
    expect(clusterId).toBe('c1')
    expect(before.rows.map((r: { text: string }) => r.text)).toEqual(['dry'])
    expect(after.rows.map((r: { text: string }) => r.text)).toEqual(['dry', 'write'])
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Undeploy flow: delegates to the shared delete core.
// ─────────────────────────────────────────────────────────────────────────

describe('useMacroToolbar — undeploy flow', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockTemplates.value = [
      { id: 'default', macroNumber: 1, shortName: 'debugPod', content: 'kind: Namespace' },
      { id: 't2', macroNumber: 2, shortName: 'web', content: VALID_MACRO_MANIFEST },
    ]
    deleteManifestResources.mockReset()
  })

  test('undeployMacro(1) delegates to the delete core with the built-in sets + clusterId', async () => {
    deleteManifestResources.mockResolvedValue({ checked: true, nothingFound: false })

    const { undeployMacro } = useMacroToolbar({ clusterId: 'c1' })
    await undeployMacro(1)

    expect(deleteManifestResources).toHaveBeenCalledTimes(1)
    // Node set always; the Shell set is skipped here (no namespace).
    expect(deleteManifestResources.mock.calls[0][0]).toEqual(['kind: Namespace'])
    expect(deleteManifestResources.mock.calls[0][1]).toBe('c1') // clusterId
    expect(deleteManifestResources.mock.calls[0][4]).toEqual({
      omitAbsentManifests: true, quietWhenNothing: true, deleteParams: { gracePeriodSeconds: 1 },
    })
  })

  test('custom macro undeploy passes its template content as written', async () => {
    deleteManifestResources.mockResolvedValue({ checked: true, nothingFound: false })

    const { undeployMacro } = useMacroToolbar({ clusterId: 'c1' })
    await undeployMacro(2)

    expect(deleteManifestResources.mock.calls[0][0]).toBe(VALID_MACRO_MANIFEST)
    expect(deleteManifestResources.mock.calls[0]).toHaveLength(3)
  })

  test('debugPod (macro 1) undeploys', async () => {
    deleteManifestResources.mockResolvedValue({ checked: true, nothingFound: false })

    const { undeployMacro } = useMacroToolbar({ clusterId: 'c1' })
    await undeployMacro(1)

    expect(deleteManifestResources).toHaveBeenCalledTimes(1)
  })

  test('a custom macro (2-9) undeploys too — no tier gate', async () => {
    deleteManifestResources.mockResolvedValue({ checked: true, nothingFound: false })

    const { undeployMacro } = useMacroToolbar({ clusterId: 'c1' })
    await undeployMacro(2)

    expect(deleteManifestResources).toHaveBeenCalledTimes(1)
  })

  test('undeployMacro on an unassigned macro warns and does not call the core', async () => {
    const { undeployMacro } = useMacroToolbar({ clusterId: 'c1' })
    await undeployMacro(7) // no template for slot 7

    expect(deleteManifestResources).not.toHaveBeenCalled()
  })

  test('undeployMacro on an empty-content template does not call the core', async () => {
    mockTemplates.value = [{ id: 't3', macroNumber: 3, shortName: 'blank', content: '   ' }]

    const { undeployMacro } = useMacroToolbar({ clusterId: 'c1' })
    await undeployMacro(3)

    expect(deleteManifestResources).not.toHaveBeenCalled()
  })

  test('undeployMacro without a clusterId is a no-op', async () => {
    const { undeployMacro } = useMacroToolbar({ clusterId: '' })
    await undeployMacro(1)

    expect(deleteManifestResources).not.toHaveBeenCalled()
  })
})
