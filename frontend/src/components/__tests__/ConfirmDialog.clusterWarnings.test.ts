// ConfirmDialog.clusterWarnings.test.ts — the API server's warnings in a
// confirmation: their own block, scrolled past a height, the dialog wide, the
// text interpolated (never HTML); and hideCancel leaves one button.
import { mount } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import ConfirmDialog from '../ConfirmDialog.vue'

vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({
  useDialogKeyboard: () => ({ dialogRef: ref(null) }),
}))

const passthrough = { template: '<div><slot /></div>' }
const stubs = {
  Dialog: passthrough, DialogDescription: passthrough, DialogFooter: passthrough,
  DialogHeader: passthrough, DialogTitle: passthrough, KeyboardHint: passthrough, KubectlEquivalent: passthrough,
  DialogContent: { template: '<div class="content"><slot /></div>' },
  Button: { template: '<button @click="$emit(\'click\')"><slot /></button>', emits: ['click'] },
}

function dialog(props: Record<string, unknown>) {
  return mount(ConfirmDialog, {
    props: { open: true, title: 'Deploy?', message: 'Apply 1 resource', resourceNames: ['web'], ...props },
    global: { stubs },
  })
}

describe('ConfirmDialog cluster warnings', () => {
  beforeEach(() => setActivePinia(createPinia()))

  test('a block of its own, scrolled, and the dialog wide', () => {
    const wrapper = dialog({ clusterWarnings: ['Deployment/web: would violate PodSecurity', '<b>raw</b>'] })
    const block = wrapper.get('[data-testid="confirm-cluster-warnings"]')
    expect(block.classes()).toContain('cluster-warnings')
    expect(block.text()).toContain('The cluster warns')
    expect(block.findAll('li').map((li) => li.text())).toEqual([
      'Deployment/web: would violate PodSecurity', '<b>raw</b>',
    ])
    expect(block.find('b').exists()).toBe(false)
    expect(wrapper.get('.content').classes()).toContain('max-w-2xl')
  })

  test('no warnings → no block, the usual width', () => {
    const wrapper = dialog({})
    expect(wrapper.find('[data-testid="confirm-cluster-warnings"]').exists()).toBe(false)
    expect(wrapper.get('.content').classes()).toContain('max-w-lg')
  })

  test('hideCancel leaves the one button, and it closes the dialog', async () => {
    const wrapper = dialog({ hideCancel: true, confirmLabel: 'OK' })
    const buttons = wrapper.findAll('button')
    expect(buttons.map((b) => b.text())).toEqual(['OK Enter'])
    await buttons[0].trigger('click')
    expect(wrapper.emitted('update:open')).toEqual([[false]])
  })
})
