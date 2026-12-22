// ActionDialogs.notices.test.ts — the queued notices as ActionDialogs renders
// them: one at a time, and OK, Enter and Esc each close exactly the notice
// shown, so the next one opens. Every other dialog is stubbed; the keyboard
// composable is replaced by one that records the handlers it was given, so
// the test presses Enter and Esc by calling them.
import { flushPromises, mount } from '@vue/test-utils'
import { computed, ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import ActionDialogs from '../ActionDialogs.vue'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'

const keyboards: Array<{ open: { value: boolean }; onConfirm: () => void; onCancel: () => void }> = []

vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({
  useDialogKeyboard: (opts: (typeof keyboards)[number]) => {
    keyboards.push(opts)
    return { dialogRef: ref(null) }
  },
}))
// The route-change handler ActionDialogs registers, kept to run it.
const afterEachHooks: Array<() => void> = []
vi.mock('vue-router', () => ({ useRouter: () => ({ afterEach: (hook: () => void) => afterEachHooks.push(hook) }) }))
vi.mock('@/composables/useNodeAction', () => ({
  useNodeAction: () => ({ progress: ref(null), isExecuting: computed(() => false), executeDrain: vi.fn(), cancel: vi.fn() }),
}))
vi.mock('@/composables/useWorkloadAction', () => ({ useWorkloadAction: () => ({}) }))
vi.mock('@/composables/useBulkAction', () => ({ useBulkAction: () => ({}) }))

const passthrough = { template: '<div><slot /></div>' }
const empty = { template: '<div />' }
const stubs = {
  Dialog: passthrough, DialogContent: passthrough, DialogDescription: passthrough, DialogFooter: passthrough,
  DialogHeader: passthrough, DialogTitle: passthrough, KeyboardHint: empty, KubectlEquivalent: empty,
  Button: { template: '<button @click="$emit(\'click\')"><slot /></button>', emits: ['click'] },
  DrainConfirmDialog: empty, DrainProgressDialog: empty, BulkProgressDialog: empty, ScaleDialog: empty,
  ResumeWorkloadsDialog: empty, AffinityDialog: empty, SetImageDialog: empty, SetEnvDialog: empty,
  LabelDialog: empty, DeleteConfirmDialog: empty, PortForwardDialog: empty, CompareWithDialog: empty,
  ContainerSelectDialog: empty, SuspendConfirmDialog: empty, GitOpsWarningDialog: empty,
}

/** The keyboard handlers of the open notice dialog (the last one mounted) */
function openKeyboard() {
  const open = keyboards.filter((k) => k.open.value)
  return open[open.length - 1]
}

describe('ActionDialogs notices', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    keyboards.length = 0
    afterEachHooks.length = 0
  })

  test('a route change cancels a confirmation and keeps the queue: the notice shows after', async () => {
    const store = useActionDialogsStore()
    const answer = store.confirm({ title: 'Leave?', message: '', resourceNames: [] })
    store.notice({ clusterId: 'c', title: 'kept', message: 'On c' })
    mount(ActionDialogs, { global: { stubs } })
    await flushPromises()
    expect(store.visibleNotice).toBeNull()

    for (const hook of afterEachHooks) hook()
    expect(await answer).toBe('cancel')
    expect(store.visibleNotice?.title).toBe('kept')
  })

  test('OK, Enter and Esc each close exactly the notice shown', async () => {
    const store = useActionDialogsStore()
    for (const title of ['one', 'two', 'three']) {
      store.notice({ clusterId: 'c', title, message: 'On c', clusterWarnings: [`Pod/p: ${title}`] })
    }
    const wrapper = mount(ActionDialogs, { global: { stubs } })
    await flushPromises()
    expect(wrapper.text()).toContain('one')
    expect(wrapper.text()).toContain('Pod/p: one')

    await wrapper.get('button').trigger('click') // OK
    await flushPromises()
    expect(store.notices.map((n) => n.title)).toEqual(['two', 'three'])
    expect(wrapper.text()).toContain('two')

    openKeyboard().onConfirm() // Enter
    await flushPromises()
    expect(store.notices.map((n) => n.title)).toEqual(['three'])

    openKeyboard().onCancel() // Esc
    await flushPromises()
    expect(store.notices).toHaveLength(0)
    expect(wrapper.findAll('button')).toHaveLength(0)
  })
})
