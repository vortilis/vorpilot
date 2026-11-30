// ResumeWorkloadsDialog.test.ts — the Resume dialog asks for the replicas of
// workloads with nothing recorded (default 1) and resolves its store entry
// with them; with only DaemonSets selected there is no count to ask for.
import { mount, flushPromises } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import ResumeWorkloadsDialog from '../ResumeWorkloadsDialog.vue'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { RESUME_WORKLOADS_DIALOG } from '@/services/resourceActions-suspend'

vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({
  useDialogKeyboard: () => ({ dialogRef: ref(null) }),
}))

const passthrough = { template: '<div><slot /></div>' }
const stubs = {
  Dialog: passthrough, DialogContent: passthrough, DialogDescription: passthrough,
  DialogFooter: passthrough, DialogHeader: passthrough, DialogTitle: passthrough, KeyboardHint: passthrough,
  Button: { emits: ['click'], template: '<button @click="$emit(\'click\')"><slot /></button>' },
  Input: {
    props: ['modelValue'], emits: ['update:modelValue'],
    template: '<input :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
  },
}

const workload = (name: string, resourceType: string) =>
  ({ uid: '', clusterId: 'c1', namespace: 'web', name, resourceType })

describe('ResumeWorkloadsDialog', () => {
  beforeEach(() => setActivePinia(createPinia()))

  test('resolves with the typed count, 1 by default', async () => {
    const store = useActionDialogsStore()
    const wrapper = mount(ResumeWorkloadsDialog, { global: { stubs } })
    const choice = store.showCustomDialog<{ defaultReplicas: number }>(RESUME_WORKLOADS_DIALOG,
      { resources: [workload('api', 'apps.deployments'), workload('db', 'apps.statefulsets')] })
    await flushPromises()

    expect(wrapper.text()).toContain('Resume 2 workloads')
    expect((wrapper.get('input').element as HTMLInputElement).value).toBe('1')
    await wrapper.get('input').setValue('4')
    await wrapper.findAll('button').find((b) => b.text().includes('Resume'))!.trigger('click')
    expect(await choice).toEqual({ defaultReplicas: 4 })
  })

  test('DaemonSets only: no count to ask for', async () => {
    const store = useActionDialogsStore()
    const wrapper = mount(ResumeWorkloadsDialog, { global: { stubs } })
    void store.showCustomDialog(RESUME_WORKLOADS_DIALOG, { resources: [workload('collector', 'apps.daemonsets')] })
    await flushPromises()

    expect(wrapper.find('input').exists()).toBe(false)
    expect(wrapper.text()).toContain('Resume collector')
  })
})
