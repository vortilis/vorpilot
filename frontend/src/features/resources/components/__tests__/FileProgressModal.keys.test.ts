/**
 * FileProgressModal.keys.test.ts — no key ends a transfer: with the real
 * dialog keyboard handling, Esc, Enter and Space emit no `cancel`, and Cancel
 * gets no focus when the modal opens (Space would press a focused button).
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { provideKeyboardManager } from '@/composables/keyboard'
import FileProgressModal from '../FileProgressModal.vue'

const download = { sessionId: '', fileName: 'big.bin', bytesReceived: 5, totalBytes: 10, isComplete: false }

function press(code: string, key: string) {
  const target = document.activeElement ?? document.body
  target.dispatchEvent(new KeyboardEvent('keydown', { code, key, bubbles: true, cancelable: true }))
  target.dispatchEvent(new KeyboardEvent('keyup', { code, key, bubbles: true, cancelable: true }))
}

describe('FileProgressModal — keys', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    document.body.innerHTML = ''
  })

  it('gives Cancel no focus on open, and Esc, Enter or Space never cancel', async () => {
    const onCancel = vi.fn()
    const host = mount(defineComponent({
      setup() {
        provideKeyboardManager()
        return () => h(FileProgressModal, {
          operation: 'download', downloadProgress: download, uploadProgress: null, onCancel,
        })
      },
    }), { attachTo: document.body })
    await flushPromises()
    const cancel = document.querySelector('[data-testid="file-transfer-cancel"]')
    expect(cancel).not.toBeNull()
    expect(document.activeElement).not.toBe(cancel)

    press('Escape', 'Escape')
    press('Enter', 'Enter')
    press('Space', ' ')
    await flushPromises()
    expect(onCancel).not.toHaveBeenCalled()
    host.unmount()
  })
})
