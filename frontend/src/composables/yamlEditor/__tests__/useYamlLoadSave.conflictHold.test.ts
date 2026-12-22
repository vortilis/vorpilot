/**
 * useYamlLoadSave.conflictHold.test.ts — the YAML editor's own conflict dialog
 * holds the action dialogs store's notices: a notice queued in the same tick
 * the conflict opens never shows over it, shows once it closes, and the hold
 * goes with the editor. The real store; only Scout and the notifier are mocked.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { effectScope, ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'

vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({}) }))
vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({ success: vi.fn(), error: vi.fn(), warning: vi.fn() }),
}))
vi.mock('../useDeployValidation', () => ({ useDeployValidation: () => ({}) }))
vi.mock('@/composables/useApplyWarningsNotice', () => ({ useApplyWarningsNotice: () => ({ noticeUnseen: vi.fn() }) }))

import { useYamlLoadSave } from '../useYamlLoadSave'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'

function editor() {
  const state = { showConflictDialog: ref(false) }
  const scope = effectScope()
  scope.run(() => useYamlLoadSave({
    props: () => ({}) as never,
    state: state as never,
    validation: {} as never,
    editor: {} as never,
    onSaved: vi.fn(),
  }))
  return { state, scope }
}

describe('useYamlLoadSave — conflict dialog holds notices', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('a notice queued as the conflict opens waits for it to close', () => {
    const store = useActionDialogsStore()
    const { state } = editor()
    state.showConflictDialog.value = true
    store.notice({ clusterId: 'c', title: 'warned', message: 'On c' })
    expect(store.visibleNotice).toBeNull()
    state.showConflictDialog.value = false
    expect(store.visibleNotice?.title).toBe('warned')
  })

  it('an editor closed with the conflict open releases the hold', () => {
    const store = useActionDialogsStore()
    const { state, scope } = editor()
    state.showConflictDialog.value = true
    store.notice({ clusterId: 'c', title: 'warned', message: 'On c' })
    scope.stop()
    expect(store.visibleNotice?.title).toBe('warned')
  })
})
