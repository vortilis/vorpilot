/**
 * MarkdownExportDialog.test.ts — shows the text as Markdown only while open,
 * copies it, saves it under its file name and says in the dialog where it
 * went (Show in folder on Desktop) or why it did not, and closes on Close.
 */
import { flushPromises, mount } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const { copyToClipboard, save, reveal, files } = vi.hoisted(() => ({
  copyToClipboard: vi.fn(async (_text: string) => true),
  save: vi.fn(async (_name: string, _text: () => string): Promise<{ ok: boolean; path?: string; error?: string }> =>
    ({ ok: true, path: '/Users/me/Downloads/upgrade.md' })),
  reveal: vi.fn((_path: string) => {}),
  files: { canReveal: true },
}))
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))
vi.mock('@/utils/clipboard', () => ({ copyToClipboard }))
vi.mock('@/composables/useFileExport', () => ({ useFileExport: () => ({ save, reveal, canReveal: files.canReveal }) }))

import MarkdownExportDialog from '../MarkdownExportDialog.vue'

const passthrough = { template: '<div><slot /></div>' }
const stubs = {
  Dialog: passthrough, DialogContent: passthrough, DialogDescription: passthrough,
  DialogFooter: passthrough, DialogHeader: passthrough, DialogTitle: passthrough, KeyboardHint: passthrough,
  Button: { template: '<button v-bind="$attrs"><slot /></button>' },
  ReadOnlyCode: { props: ['text', 'language'], template: '<pre data-testid="code" :data-language="language">{{ text }}</pre>' },
}

function dialog(open = true) {
  return mount(MarkdownExportDialog, {
    props: { open, title: 'Upgrade readiness report', text: '# Report\n', fileName: 'upgrade.md' },
    global: { stubs },
  })
}

describe('MarkdownExportDialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    copyToClipboard.mockClear()
    save.mockClear()
    reveal.mockClear()
    files.canReveal = true
  })

  it('shows the text as Markdown, and no editor while closed', () => {
    const code = dialog().get('[data-testid="code"]')
    expect(code.text()).toBe('# Report')
    expect(code.attributes('data-language')).toBe('markdown')
    expect(dialog(false).find('[data-testid="code"]').exists()).toBe(false)
  })

  it('copies the text, saves it under its name and says where it went', async () => {
    const wrapper = dialog()
    await wrapper.get('[data-testid="markdown-export-copy"]').trigger('click')
    expect(copyToClipboard).toHaveBeenCalledWith('# Report\n')
    await wrapper.get('[data-testid="markdown-export-save"]').trigger('click')
    await flushPromises()
    expect(save).toHaveBeenCalledWith('upgrade.md', expect.any(Function))
    expect(save.mock.calls[0][1]()).toBe('# Report\n')
    expect(wrapper.get('[data-testid="markdown-export-saved"]').text()).toContain('Saved to /Users/me/Downloads/upgrade.md')
    await wrapper.get('[data-testid="markdown-export-reveal"]').trigger('click')
    expect(reveal).toHaveBeenCalledWith('/Users/me/Downloads/upgrade.md')
  })

  it('names the download in a browser, which knows no path or folder', async () => {
    files.canReveal = false
    save.mockResolvedValueOnce({ ok: true })
    const wrapper = dialog()
    await wrapper.get('[data-testid="markdown-export-save"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="markdown-export-saved"]').text()).toContain('Downloaded as upgrade.md')
    expect(wrapper.find('[data-testid="markdown-export-reveal"]').exists()).toBe(false)
  })

  it('says why a save failed, and forgets it for a new text', async () => {
    save.mockResolvedValueOnce({ ok: false, error: 'disk full' })
    const wrapper = dialog()
    await wrapper.get('[data-testid="markdown-export-save"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="markdown-export-error"]').text()).toBe('Not saved: disk full')
    await wrapper.setProps({ text: '# Another\n' })
    expect(wrapper.find('[data-testid="markdown-export-error"]').exists()).toBe(false)
  })

  it('closes on Close', async () => {
    const wrapper = dialog()
    await wrapper.findAll('button')[0].trigger('click')
    expect(wrapper.emitted('update:open')).toEqual([[false]])
  })
})
