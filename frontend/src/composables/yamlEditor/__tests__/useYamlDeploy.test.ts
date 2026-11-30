/**
 * useYamlDeploy.test.ts — force-apply defaults contract.
 *
 * Asserts the deploy flow no longer pre-resolves field-ownership conflicts by
 * default:
 *  - the dry-run applyManifest call passes force:false (surface conflicts honestly)
 *  - the force-apply confirmation checkbox defaults to false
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
    showDeployDryRunErrors: vi.fn(),
  }),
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

function makeDeploy() {
  const state = {
    editedManifest: ref(VALID_MANIFEST),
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
})
