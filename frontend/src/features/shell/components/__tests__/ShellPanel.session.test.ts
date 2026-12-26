/**
 * ShellPanel.session.test.ts — the local shell with the real session store: the
 * output goes on into the terminal while the panel is collapsed or moves, until
 * the tab is closed; a restart leaves the terminal alone once the panel has
 * moved; and a shell that was slow to start learns the size its terminal has got
 * meanwhile.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'

const backend = vi.hoisted(() => ({
  DetectShells: vi.fn(), CreateShell: vi.fn(), CloseShell: vi.fn(), SendShellInput: vi.fn(), ResizeShell: vi.fn(),
}))
const events = vi.hoisted(() => ({} as Record<string, (event: Record<string, unknown>) => void>))
const xterm = vi.hoisted(() => ({
  size: { rows: 14, cols: 226 },
  write: vi.fn(), attach: vi.fn(() => ({ isReconnect: true })), detach: vi.fn(), focus: vi.fn(), destroy: vi.fn(),
}))

vi.mock('../../../../../wailsjs/go/backend/ScoutBackend', () => backend)
vi.mock('../../../../../wailsjs/runtime/runtime', () => ({
  EventsOn: (name: string, handler: (event: Record<string, unknown>) => void) => { events[name] = handler },
  EventsOff: vi.fn(),
}))
vi.mock('@/stores/xtermStore', () => ({ useXtermStore: () => ({ ...xterm, getSize: () => xterm.size }) }))
vi.mock('@/stores/bottomPanelStore', () => ({ useBottomPanelStore: () => ({ collapse: vi.fn() }) }))
vi.mock('@/stores/settingsStore', () => ({ useSettingsStore: () => ({ defaultShell: '', setDefaultShell: vi.fn() }) }))
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm: async () => 'confirm' }) }))
// The panel looks for the desktop bridge when it is imported.
vi.hoisted(() => { (window as unknown as { go: unknown }).go = {} })

import { useShellSessionStore } from '@/stores/shellSessionStore'
import ShellPanel from '../ShellPanel.vue'

async function openPanel() {
  const wrapper = mount(ShellPanel, { props: { tabId: 't1', clusterId: 'c1', clusterName: 'C1', kubeContext: 'ctx' } })
  await flushPromises()
  return wrapper
}

const says = (text: string) => events['shell:output']({
  sessionId: backend.CreateShell.mock.calls[0][0].sessionId, data: Array.from(new TextEncoder().encode(text)),
})
const written = () => xterm.write.mock.calls.map(([, data]) => (typeof data === 'string' ? data : new TextDecoder().decode(data)))

describe('ShellPanel with its session', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.spyOn(console, 'log').mockImplementation(() => {})
    setActivePinia(createPinia())
    xterm.size = { rows: 14, cols: 226 }
    backend.DetectShells.mockResolvedValue([])
    backend.CreateShell.mockResolvedValue({ success: true })
    backend.CloseShell.mockResolvedValue(undefined)
    backend.ResizeShell.mockResolvedValue(undefined)
  })

  it('writes on into the terminal while the panel is collapsed, until the tab is closed', async () => {
    const panel = await openPanel()
    panel.unmount()
    says('while collapsed')
    expect(written()).toContain('while collapsed')

    await useShellSessionStore().destroySession('t1')
    says('after the tab')
    expect(written()).not.toContain('after the tab')
  })

  it('shows what a shell says that started while the panel moved', async () => {
    let started: (response: unknown) => void = () => {}
    backend.CreateShell.mockReturnValueOnce(new Promise(resolve => { started = resolve }))
    const old = await openPanel()
    old.unmount()
    await openPanel()
    started({ success: true })
    await flushPromises()
    says('prompt')
    expect(written()).toContain('prompt')
    expect(backend.CreateShell).toHaveBeenCalledTimes(1)
  })

  it('leaves the terminal to the new panel when it moves while the old shell closes for another one', async () => {
    let closed: () => void = () => {}
    const old = await openPanel()
    backend.CloseShell.mockReturnValueOnce(new Promise<void>(resolve => { closed = resolve }))
    void (old.vm as unknown as { onSelectShell: (value: string) => Promise<void> }).onSelectShell('/bin/zsh')
    await flushPromises()
    expect(backend.CloseShell).toHaveBeenCalledTimes(1)
    old.unmount()
    await openPanel()
    closed()
    await flushPromises()
    expect(xterm.destroy).not.toHaveBeenCalled()
    expect(backend.CreateShell).toHaveBeenCalledTimes(2) // the first shell and the new panel's
  })

  it('tells a slow shell the size its terminal has got meanwhile', async () => {
    let started: (response: unknown) => void = () => {}
    backend.CreateShell.mockReturnValueOnce(new Promise(resolve => { started = resolve }))
    await openPanel()
    xterm.size = { rows: 57, cols: 75 }
    started({ success: true })
    await flushPromises()
    expect(backend.ResizeShell).toHaveBeenLastCalledWith(expect.any(String), 57, 75)
  })
})
