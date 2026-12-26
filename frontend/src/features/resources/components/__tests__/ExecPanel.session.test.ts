/**
 * ExecPanel.session.test.ts — the panel with the real session store: the output
 * goes on into the terminal while the panel is collapsed or moves, until the
 * tab is closed; and the shell learns the size of its terminal whenever a
 * session connects, one that went over to another shell included.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'

const client = vi.hoisted(() => ({
  getManifest: vi.fn(), createExecSession: vi.fn(), closeExecSession: vi.fn(), watchExecOutput: vi.fn(), sendExecInput: vi.fn(),
}))
const xterm = vi.hoisted(() => ({
  size: { rows: 14, cols: 226 },
  write: vi.fn(), attach: vi.fn(() => ({ isReconnect: false })), detach: vi.fn(), focus: vi.fn(), destroy: vi.fn(),
}))

vi.mock('@/composables/useClusterSubscriptionGate', () => ({
  useClusterSubscriptionGate: () => ({ degraded: ref(false), degradedSummary: ref(undefined) }),
}))
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => client, isWailsMode: false }))
vi.mock('@/services/resourceActions', () => ({ useResourceActions: () => ({ executeActionById: vi.fn() }) }))
vi.mock('@/stores/xtermStore', () => ({ useXtermStore: () => ({ ...xterm, getSize: () => xterm.size }) }))
vi.mock('@/stores/bottomPanelStore', () => ({
  useBottomPanelStore: () => ({ getTabFilters: () => undefined, updateTabFilters: vi.fn(), collapse: vi.fn() }),
}))

import { useExecSessionStore } from '@/stores/execSessionStore'
import ExecPanel from '../ExecPanel.vue'

const slot = { template: '<div><slot /></div>' }
const stubs = { DropdownMenu: slot, DropdownMenuTrigger: slot, DropdownMenuContent: slot, DropdownMenuItem: slot }

async function openPanel() {
  const resource = { clusterId: 'c', namespace: 'shop', name: 'web-0', kind: 'pods', container: 'app' }
  const wrapper = mount(ExecPanel, { props: { tabId: 't1', resource }, global: { stubs } })
  await flushPromises()
  return wrapper
}

/** What the stream of a session brings. */
function stream(sessionId: string): (output: Record<string, unknown>) => void {
  return client.watchExecOutput.mock.calls.find(([id]) => id === sessionId)![1]
}
const bytes = (text: string) => new TextEncoder().encode(text)
const written = () => xterm.write.mock.calls.map(([, data]) => (typeof data === 'string' ? data : new TextDecoder().decode(data)))
const sizesTold = (sessionId: string) => client.sendExecInput.mock.calls
  .map(([request]) => request).filter(r => r.sessionId === sessionId && r.resize).map(r => r.resize)

describe('ExecPanel with its session', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.spyOn(console, 'log').mockImplementation(() => {})
    setActivePinia(createPinia())
    xterm.size = { rows: 14, cols: 226 }
    client.getManifest.mockResolvedValue({
      manifest: '{"spec":{"containers":[{"name":"app"}]},"status":{"containerStatuses":[{"name":"app","state":{"running":{}}}]}}',
    })
    let opened = 0
    client.createExecSession.mockImplementation(async () => ({ sessionId: `s${++opened}`, status: 'READY' }))
    client.closeExecSession.mockResolvedValue({ success: true })
    client.watchExecOutput.mockReturnValue(() => {})
    client.sendExecInput.mockResolvedValue({ success: true })
  })

  it('writes on into the terminal while the panel is collapsed, until the tab is closed', async () => {
    const panel = await openPanel()
    panel.unmount()
    stream('s1')({ stdout: bytes('while collapsed') })
    expect(written()).toContain('while collapsed')

    await openPanel()
    stream('s1')({ stdout: bytes('open again') })
    expect(written().filter(text => text === 'open again')).toHaveLength(1)
    expect(client.createExecSession).toHaveBeenCalledTimes(1)

    await useExecSessionStore().destroySession('t1')
    stream('s1')({ stdout: bytes('after the tab') })
    expect(written()).not.toContain('after the tab')
  })

  it('does not lose what the shell says while the panel moves during the connect', async () => {
    let ready: (session: unknown) => void = () => {}
    client.createExecSession.mockReturnValueOnce(new Promise(resolve => { ready = resolve }))
    const old = await openPanel()
    old.unmount()
    client.getManifest.mockReturnValue(new Promise(() => {})) // the new panel still reads the pod
    await openPanel()
    ready({ sessionId: 'slow', status: 'READY' })
    await flushPromises()
    stream('slow')({ stdout: bytes('prompt') })
    expect(written()).toContain('prompt')
  })

  it('tells the size of the terminal to a session that went over to another shell', async () => {
    await openPanel()
    stream('s1')({ error: { errorCode: 'X', message: 'exec: "bash": no such file or directory', recoverable: false } })
    await flushPromises()
    expect(client.createExecSession).toHaveBeenCalledTimes(2)
    expect(sizesTold('s2').at(-1)).toEqual({ rows: 14, cols: 226 })
  })

  it('tells the size that came while the session was connecting', async () => {
    let ready: (session: unknown) => void = () => {}
    client.createExecSession.mockReturnValueOnce(new Promise(resolve => { ready = resolve }))
    await openPanel()
    xterm.size = { rows: 57, cols: 75 }
    ready({ sessionId: 'slow', status: 'READY' })
    await flushPromises()
    expect(sizesTold('slow').at(-1)).toEqual({ rows: 57, cols: 75 })
  })
})
