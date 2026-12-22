/**
 * useYamlLoadSave.identity.test.ts — after a changed session
 * identity a YAML tab re-reads the manifest it shows, but never over unsaved
 * edits and never for a new manifest (create mode).
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { ref, computed } from 'vue'

const getManifest = vi.fn()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ getManifest }) }))
vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({ success: vi.fn(), error: vi.fn(), warning: vi.fn() }),
}))
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm: vi.fn() }) }))
vi.mock('../useDeployValidation', () => ({ useDeployValidation: () => ({}) }))
vi.mock('@/composables/useApplyWarningsNotice', () => ({ useApplyWarningsNotice: () => ({ noticeUnseen: vi.fn() }) }))

import { useYamlLoadSave } from '../useYamlLoadSave'

const resource = { clusterId: 'c1', namespace: 'default', name: 'web', kind: 'deployments' }

function setup(props: Record<string, unknown>, dirty: boolean) {
  const edited = ref('a: 1')
  const original = ref(dirty ? 'a: 0' : 'a: 1')
  const state = {
    loading: ref(false), loadError: ref<string | null>(null), viewMode: ref('clean'),
    originalManifest: original, editedManifest: edited, resourceVersion: ref(''), cleanSnapshot: ref(''),
    showConflictDialog: ref(false),
    hasUnsavedChanges: computed(() => edited.value !== original.value),
  }
  return useYamlLoadSave({
    props: () => props as never,
    state: state as never,
    validation: { setOriginalIdentity: vi.fn(), setValidationResult: vi.fn() } as never,
    editor: { setValue: vi.fn() } as never,
    onSaved: vi.fn(),
  })
}

describe('useYamlLoadSave.reloadForIdentity', () => {
  beforeEach(() => {
    getManifest.mockReset()
    getManifest.mockResolvedValue({ manifest: 'a: 2', resourceVersion: '2' })
  })

  it('re-reads an unedited manifest', () => {
    setup({ resource, mode: 'view' }, false).reloadForIdentity()
    expect(getManifest).toHaveBeenCalledTimes(1)
  })

  it('leaves unsaved edits alone', () => {
    setup({ resource, mode: 'edit' }, true).reloadForIdentity()
    expect(getManifest).not.toHaveBeenCalled()
  })

  it('does nothing for a new manifest', () => {
    setup({ createMode: true, clusterId: 'c1', mode: 'edit' }, false).reloadForIdentity()
    expect(getManifest).not.toHaveBeenCalled()
  })
})
