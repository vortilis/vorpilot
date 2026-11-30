/**
 * useMonacoEditor.models.test.ts — the two models createDiff()
 * makes with monaco.editor.createModel() belong to the composable and are
 * disposed in destroy(), after the diff editor (disposing them first lets the
 * editor's pending diff computation touch a disposed model). Covers every way
 * out of diff mode: destroy, toggleDiff, switching to view, and the auto-exit
 * when nothing is unsaved. Monaco is a mock; only ownership is under test.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { computed, effectScope, nextTick, ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'

const calls = vi.hoisted(() => ({
  order: [] as string[],
  models: 0,
  onKeyDown: (() => {}) as (listener: (event: object) => void) => void,
}))

function disposable(name: string) {
  return { dispose: vi.fn(() => { calls.order.push(`dispose:${name}`) }) }
}

vi.mock('@/lib/monacoWorker', () => ({
  monaco: {
    editor: {
      create: vi.fn(() => ({
        ...disposable('editor'),
        onDidChangeModelContent: vi.fn(),
        onKeyDown: calls.onKeyDown,
        updateOptions: vi.fn(),
        getValue: vi.fn(() => ''),
        getModel: vi.fn(() => null),
        focus: vi.fn(),
      })),
      createDiffEditor: vi.fn(() => ({
        ...disposable('diffEditor'),
        setModel: vi.fn(),
        getModifiedEditor: vi.fn(() => ({ onDidChangeModelContent: vi.fn(), getValue: vi.fn(() => ''), focus: vi.fn() })),
      })),
      createModel: vi.fn(() => disposable(`model${++calls.models}`)),
      setTheme: vi.fn(),
    },
  },
}))
vi.mock('@/lib/monacoThemes', () => ({ monacoThemeMap: {}, registerMonacoThemes: vi.fn() }))

import { monaco } from '@/lib/monacoWorker'
import { useMonacoEditor } from '../useMonacoEditor'

function setup() {
  const mode = ref<'view' | 'edit'>('edit')
  const unsaved = ref(true)
  const onEditRequest = vi.fn()
  const scope = effectScope()
  const editor = scope.run(() => useMonacoEditor({
    containerRef: ref(document.createElement('div')),
    editedManifest: ref('a: 2'),
    originalManifest: ref('a: 1'),
    mode: () => mode.value,
    hasUnsavedChanges: computed(() => unsaved.value),
    onContentChange: () => {},
    onSave: () => {},
    onEditRequest,
  }))!
  return { editor, mode, unsaved, scope, onEditRequest }
}

const modelDisposals = () => calls.order.filter(c => c.startsWith('dispose:model'))

describe('useMonacoEditor — keyboard input', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(monaco.editor.create).mockClear()
    vi.mocked(monaco.editor.createDiffEditor).mockClear()
  })

  it('keeps the textarea the keyboard layers recognise, in both editors', () => {
    const { editor } = setup()
    editor.create()
    editor.createDiff()
    expect(vi.mocked(monaco.editor.create).mock.calls[0][1]).toMatchObject({ editContext: false })
    expect(vi.mocked(monaco.editor.createDiffEditor).mock.calls[0][1]).toMatchObject({ editContext: false })
  })

  function pressInEditor(mode: 'view' | 'edit', init: object) {
    let listener: (event: object) => void = () => {}
    calls.onKeyDown = (registered) => { listener = registered }
    const context = setup()
    context.mode.value = mode
    context.editor.create()
    const preventDefault = vi.fn()
    listener({ code: 'KeyE', ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, preventDefault, ...init })
    return { preventDefault, onEditRequest: context.onEditRequest }
  }

  it('turns E into edit mode and keeps the letter out of the manifest', () => {
    const { preventDefault, onEditRequest } = pressInEditor('view', {})
    expect(onEditRequest).toHaveBeenCalledOnce()
    expect(preventDefault).toHaveBeenCalledOnce()
  })

  it('leaves E alone in edit mode, where it is a letter', () => {
    const { preventDefault, onEditRequest } = pressInEditor('edit', {})
    expect(onEditRequest).not.toHaveBeenCalled()
    expect(preventDefault).not.toHaveBeenCalled()
  })

  it('leaves other keys and combinations alone in view mode', () => {
    expect(pressInEditor('view', { code: 'KeyC' }).onEditRequest).not.toHaveBeenCalled()
    expect(pressInEditor('view', { metaKey: true }).onEditRequest).not.toHaveBeenCalled()
  })
})

describe('useMonacoEditor — diff models', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    calls.order = []
    calls.models = 0
  })

  it('disposes both models after the diff editor on destroy()', () => {
    const { editor } = setup()
    editor.createDiff()
    editor.destroy()
    expect(calls.order).toEqual(['dispose:diffEditor', 'dispose:model1', 'dispose:model2'])
  })

  it('disposes the models of every diff entered with toggleDiff', () => {
    const { editor } = setup()
    editor.create()
    for (let i = 0; i < 3; i++) {
      editor.toggleDiff() // → diff
      editor.toggleDiff() // → regular
    }
    expect(modelDisposals()).toHaveLength(6)
  })

  it('disposes the models when switching to view leaves diff mode', async () => {
    const { editor, mode } = setup()
    editor.toggleDiff()
    mode.value = 'view'
    await nextTick()
    expect(modelDisposals()).toEqual(['dispose:model1', 'dispose:model2'])
  })

  it('disposes the models when the diff auto-exits with nothing unsaved', async () => {
    const { editor, unsaved } = setup()
    editor.toggleDiff()
    unsaved.value = false
    await nextTick()
    expect(modelDisposals()).toEqual(['dispose:model1', 'dispose:model2'])
  })

  it('disposes nothing twice', () => {
    const { editor } = setup()
    editor.createDiff()
    editor.destroy()
    editor.destroy()
    expect(modelDisposals()).toHaveLength(2)
  })
})
