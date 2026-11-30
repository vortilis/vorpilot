/**
 * FileProgressModal.cancel.test.ts — the progress modal's Cancel: shown for a
 * download or an upload (the finalizing phase included), not for a delete;
 * pressing it emits `cancel`; while the transfer winds down it reads
 * "Cancelling…" and cannot be pressed again.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import FileProgressModal from '../FileProgressModal.vue'

vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))

const download = { sessionId: '', fileName: 'big.bin', bytesReceived: 5, totalBytes: 10, isComplete: false }
const finalizing = {
  fileName: 'a.bin', bytesUploaded: 0, totalBytes: 0, chunksUploaded: 0, totalChunks: 1,
  isComplete: false, isFinalizing: true,
}

function cancelButton(): HTMLButtonElement | null {
  return document.querySelector('[data-testid="file-transfer-cancel"]')
}

describe('FileProgressModal — Cancel', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    document.body.innerHTML = ''
  })

  it('offers Cancel for a download and emits cancel when pressed', async () => {
    const wrapper = mount(FileProgressModal, {
      props: { operation: 'download', downloadProgress: download, uploadProgress: null },
      attachTo: document.body,
    })
    await flushPromises()
    expect(cancelButton()?.textContent).toContain('Cancel')
    expect(cancelButton()?.disabled).toBe(false)
    cancelButton()?.click()
    expect(wrapper.emitted('cancel')).toHaveLength(1)
    wrapper.unmount()
  })

  it('offers Cancel while an upload is being written to the container', async () => {
    const wrapper = mount(FileProgressModal, {
      props: { operation: 'upload', downloadProgress: null, uploadProgress: finalizing },
      attachTo: document.body,
    })
    await flushPromises()
    expect(document.body.textContent).toContain('Writing file to container')
    expect(cancelButton()).not.toBeNull()
    wrapper.unmount()
  })

  it('reads Cancelling… and is disabled while the transfer winds down', async () => {
    const wrapper = mount(FileProgressModal, {
      props: { operation: 'download', downloadProgress: download, uploadProgress: null, cancelling: true },
      attachTo: document.body,
    })
    await flushPromises()
    expect(cancelButton()?.textContent).toContain('Cancelling…')
    expect(cancelButton()?.disabled).toBe(true)
    wrapper.unmount()
  })

  it('offers no Cancel for a delete', async () => {
    const wrapper = mount(FileProgressModal, {
      props: { operation: 'delete', downloadProgress: null, uploadProgress: null },
      attachTo: document.body,
    })
    await flushPromises()
    expect(document.body.textContent).toContain('Deleting Files')
    expect(cancelButton()).toBeNull()
    wrapper.unmount()
  })
})
