// SuspendConfirmDialog.test.ts — the namespace Suspend question shows a tile
// only for each kind it stops, and tells the Jobs and pods it deletes once
// (force cleanup adds its own warning).
import { mount } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import SuspendConfirmDialog from '../SuspendConfirmDialog.vue'
import { emptyStats } from '@/composables/namespace'

vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({
  useDialogKeyboard: () => ({ dialogRef: ref(null) }),
}))

const passthrough = { template: '<div><slot /></div>' }
const stubs = {
  Dialog: passthrough, DialogContent: passthrough, DialogDescription: passthrough,
  DialogFooter: passthrough, DialogHeader: passthrough, DialogTitle: passthrough, KeyboardHint: passthrough,
  Button: { template: '<button><slot /></button>' },
  Checkbox: {
    props: ['modelValue'], emits: ['update:modelValue'],
    template: '<input type="checkbox" :checked="modelValue" @change="$emit(\'update:modelValue\', $event.target.checked)" />',
  },
}

function dialog(stats: Partial<ReturnType<typeof emptyStats>>) {
  return mount(SuspendConfirmDialog, {
    props: { open: true, namespaceName: 'team', stats: { ...emptyStats(), ...stats } },
    global: { stubs },
  })
}

describe('SuspendConfirmDialog', () => {
  beforeEach(() => setActivePinia(createPinia()))

  test('a tile only for each kind it stops', () => {
    const wrapper = dialog({ deployments: 2, daemonsets: 1 })
    const tiles = wrapper.findAll('.stat-item').map((t) => t.text())
    expect(tiles).toEqual(['2Deploy', '1DS'])
  })

  test('only Jobs and pods to delete: no tiles, the cleanup told once', async () => {
    const wrapper = dialog({ jobs: 1, orphanPods: 2 })
    expect(wrapper.find('.stats-section').exists()).toBe(false)
    expect(wrapper.find('.cleanup-section').text()).toContain('1 running Job(s)')
    expect(wrapper.find('.warnings').exists()).toBe(false)

    await wrapper.get('input[type="checkbox"]').setValue(true)
    expect(wrapper.findAll('.warning').map((w) => w.text())).toEqual([
      'Pods will be killed immediately after scaling (no graceful termination)',
    ])
  })
})
