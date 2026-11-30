/**
 * useYamlKeyboard.test.ts — only a plain E leaves view mode. This layer is a
 * wildcard, so Shift+E reaches it from any text field, where it is a capital
 * letter: searching a manifest for "ENV" must not start editing the manifest.
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import type { HandlerContext } from '@/composables/keyboard/types'

type Handler = (event: KeyboardEvent, context: HandlerContext) => boolean | 'pass'

const layer = vi.hoisted(() => ({ handler: null as unknown }))

vi.mock('vue-router', () => ({ useRouter: () => ({ back: vi.fn() }) }))
vi.mock('@/composables/keyboard/useKeyboardManager', () => ({
  useKeyboardManager: () => ({
    registerLayer: ({ handlers }: { handlers: Map<string, unknown> }) => {
      layer.handler = handlers.get('*')
    },
    unregisterLayer: vi.fn(),
    setLayerEnabled: vi.fn(),
  }),
}))

import { useYamlKeyboard } from '../useYamlKeyboard'

function press(mode: 'view' | 'edit', init: KeyboardEventInit) {
  const switchToEditMode = vi.fn()
  useYamlKeyboard({
    props: { compact: false, mode, isActive: true, createMode: false },
    state: { hasUnsavedChanges: ref(false) },
    editor: {},
    operations: {},
    editorContainerRef: ref(null),
    isAnyDialogOpen: ref(false),
    discardAndSwitchToView: vi.fn(),
    switchToEditMode,
    handleNew: vi.fn(),
    saveToActiveTemplate: vi.fn(),
    showSaveAsDialog: vi.fn(),
    activeTemplateShortName: ref(''),
  } as never).register()
  const handled = (layer.handler as Handler)(
    new KeyboardEvent('keydown', { code: 'KeyE', ...init }),
    { isInputFocused: true } as HandlerContext,
  )
  return { handled, switchToEditMode }
}

describe('useYamlKeyboard — E', () => {
  beforeEach(() => {
    layer.handler = null
  })

  it('switches to edit mode on a plain E in view mode', () => {
    const { handled, switchToEditMode } = press('view', {})
    expect(switchToEditMode).toHaveBeenCalledOnce()
    expect(handled).toBe(true)
  })

  it.each([
    ['Shift', { shiftKey: true }],
    ['Cmd', { metaKey: true }],
    ['Ctrl', { ctrlKey: true }],
    ['Alt', { altKey: true }],
  ])('leaves %s+E alone, a character in a text field', (_name, init) => {
    const { handled, switchToEditMode } = press('view', init)
    expect(switchToEditMode).not.toHaveBeenCalled()
    expect(handled).toBe('pass')
  })

  it('does nothing in edit mode', () => {
    expect(press('edit', {}).switchToEditMode).not.toHaveBeenCalled()
  })
})
