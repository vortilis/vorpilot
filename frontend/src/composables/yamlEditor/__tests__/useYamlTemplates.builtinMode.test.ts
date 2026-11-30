/**
 * useYamlTemplates.builtinMode.test.ts — the sidebar's Node | Shell choice in
 * the editor: with a built-in open the editor follows to the other one
 * (unsaved edits ask first; the choice is kept either way), nothing else open
 * stays put, the choice is refused while the identity is unknown, a mode that
 * changes without the person's click never switches the editor, and the header
 * learns when the open built-in is not the one Alt+1 deploys.
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { ref, computed } from 'vue'
import { setActivePinia, createPinia } from 'pinia'

const platform = vi.hoisted(() => ({ desktop: true }))
vi.mock('@/composables/usePlatform', () => ({ isDesktopMode: () => platform.desktop, isMac: () => false }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => ({ success: vi.fn(), error: vi.fn() }) }))
vi.mock('@/stores/yamlEditorSessionStore', () => ({
  useYamlEditorSessionStore: () => ({ clear: vi.fn(), save: vi.fn(), get: vi.fn(() => null) }),
}))

import { useYamlTemplates } from '../useYamlTemplates'
import { useYamlTemplatesStore } from '@/stores/yamlTemplatesStore'
import { installExtension, resetExtension } from '@/extensions/registry'
import { fakeIdentity } from '@/test/extension'

function setup() {
  const editedManifest = ref('')
  const originalManifest = ref('')
  const setEditorValue = vi.fn((v: string) => { editedManifest.value = v })
  const templates = useYamlTemplates({ editedManifest, originalManifest, isYamlValid: computed(() => true), setEditorValue })
  return { templates, editedManifest, setEditorValue, store: useYamlTemplatesStore() }
}

beforeEach(() => {
  localStorage.clear()
  setActivePinia(createPinia())
  platform.desktop = true // anonymous: the choice can be stored
})

describe('setBuiltinMode from the sidebar', () => {
  test('with a built-in open, the editor follows to the other one', () => {
    const { templates, store, editedManifest } = setup()
    templates.applyTemplate(store.getBuiltin('node'))
    expect(templates.activeTemplateShortName.value).toBe('debugPod')

    templates.setBuiltinMode('shell')

    expect(store.effectiveBuiltinMode).toBe('shell')
    expect(templates.activeTemplateShortName.value).toBe('shellPod')
    expect(editedManifest.value).toBe(store.getBuiltin('shell').content)
  })

  test('unsaved edits ask first; the choice is kept, cancelling keeps the editor', () => {
    const { templates, store, editedManifest } = setup()
    templates.applyTemplate(store.getBuiltin('node'))
    editedManifest.value = 'edited'

    templates.setBuiltinMode('shell')

    expect(templates.showDiscardDialog.value).toBe(true)
    expect(store.effectiveBuiltinMode).toBe('shell')
    templates.cancelSwitch()
    expect(templates.activeTemplateShortName.value).toBe('debugPod')
    expect(editedManifest.value).toBe('edited')
  })

  test('a user template or nothing open: the editor stays', () => {
    const { templates, store } = setup()
    templates.setBuiltinMode('shell')
    expect(templates.activeTemplateShortName.value).toBeNull()

    store.add('mine', 'kind: ConfigMap')
    templates.applyTemplate(store.getByShortName('mine')!)
    templates.setBuiltinMode('node')
    expect(templates.activeTemplateShortName.value).toBe('mine')
    expect(store.effectiveBuiltinMode).toBe('node')
  })

  test('refused while the identity is unknown: no mode change, no switch', () => {
    // A server that does not know yet whether it tells people apart: only an
    // extension's identity source leaves it unknown.
    installExtension({ identity: fakeIdentity({ perUser: null }).source })
    try {
      platform.desktop = false
      const { templates, store } = setup()
      templates.applyTemplate(store.getBuiltin('shell'))
      templates.setBuiltinMode('node')
      expect(store.canSetBuiltinMode).toBe(false)
      expect(store.effectiveBuiltinMode).toBe('shell')
      expect(templates.activeTemplateShortName.value).toBe('shellPod')
    } finally {
      resetExtension()
    }
  })
})

describe('activeBuiltinInactiveMode', () => {
  test('names the mode for an open built-in that Alt+1 does not deploy now; a mode change elsewhere never switches the editor', () => {
    const { templates, store } = setup()
    templates.applyTemplate(store.getBuiltin('node'))
    expect(templates.activeBuiltinInactiveMode.value).toBeNull()

    store.setBuiltinMode('shell') // not through the sidebar
    expect(templates.activeTemplateShortName.value).toBe('debugPod')
    expect(templates.activeBuiltinInactiveMode.value).toBe('Node')
  })

  test('is null for a user template', () => {
    const { templates, store } = setup()
    store.add('mine', 'kind: ConfigMap')
    templates.applyTemplate(store.getByShortName('mine')!)
    expect(templates.activeBuiltinInactiveMode.value).toBeNull()
  })
})
