/**
 * ExecPanel.containers.test.ts — which container the panel opens its terminal
 * in: the one it was opened for even when the pod could not be read, never the
 * pod's default in its place, nor a pick of an earlier visit; a panel that moves
 * keeps its pick, its session and its terminal; an ended debug container is told about instead of
 * entered; a debug container next to a pod's only one does not stop the
 * automatic connect; and an image without a shell offers Debug.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { reactive, ref } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'

const session = reactive({ exists: true, status: 'idle' as string, error: undefined as string | undefined })
const exec = vi.hoisted(() => ({ ensureSession: vi.fn(), destroySession: vi.fn(), attach: vi.fn() }))
const xterm = vi.hoisted(() => ({ write: vi.fn(), attach: vi.fn(() => ({ isReconnect: false })) }))
const actions = vi.hoisted(() => ({ executeActionById: vi.fn() }))
const client = vi.hoisted(() => ({ getManifest: vi.fn() }))
const filters = vi.hoisted(() => ({
  saved: undefined as { selectedContainer?: string; selectedShell?: string } | undefined,
  update: vi.fn(),
}))

vi.mock('@/composables/useClusterSubscriptionGate', () => ({
  useClusterSubscriptionGate: () => ({ degraded: ref(false), degradedSummary: ref(undefined) }),
}))
vi.mock('@/stores/execSessionStore', async (original) => ({
  AUTO_SHELL: 'auto',
  isShellNotFoundError: (await original<typeof import('@/stores/execSessionStore')>()).isShellNotFoundError,
  useExecSessionStore: () => ({
    getSession: () => (session.exists ? session : undefined),
    sendData: vi.fn(), sendResize: vi.fn(), disconnectSession: vi.fn(), ...exec,
  }),
}))
vi.mock('@/stores/xtermStore', () => ({
  useXtermStore: () => ({
    detach: vi.fn(), focus: vi.fn(), destroy: vi.fn(), clear: vi.fn(),
    getSize: () => ({ rows: 24, cols: 80 }), ...xterm,
  }),
}))
vi.mock('@/stores/bottomPanelStore', () => ({
  useBottomPanelStore: () => ({ getTabFilters: () => filters.saved, updateTabFilters: filters.update, collapse: vi.fn() }),
}))
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => client }))
vi.mock('@/services/resourceActions', () => ({ useResourceActions: () => actions }))

import ExecPanel from '../ExecPanel.vue'

const slot = { template: '<div><slot /></div>' }
const stubs = { DropdownMenu: slot, DropdownMenuTrigger: slot, DropdownMenuContent: slot, DropdownMenuItem: slot }

type State = Record<string, unknown>
const RUNNING = { running: {} }
const ENDED = { terminated: { exitCode: 0 } }

/** A pod with its own containers and debug containers in the given states. */
function podIs(own: string[], debug: Record<string, State> = {}) {
  client.getManifest.mockResolvedValue({
    manifest: JSON.stringify({
      spec: { containers: own.map(name => ({ name })), ephemeralContainers: Object.keys(debug).map(name => ({ name })) },
      status: {
        containerStatuses: own.map(name => ({ name, state: RUNNING })),
        ephemeralContainerStatuses: Object.entries(debug).map(([name, state]) => ({ name, state })),
      },
    }),
  })
}

async function openFor(container?: string) {
  const resource = { clusterId: 'c', namespace: 'shop', name: 'web-0', kind: 'pods', container }
  const wrapper = mount(ExecPanel, { props: { tabId: 't1', resource }, global: { stubs } })
  await flushPromises()
  return wrapper
}
const entered = () => exec.ensureSession.mock.calls.map(([, resource]) => (resource as { container?: string }).container)

describe('ExecPanel — the container it enters', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    session.exists = true
    session.status = 'idle'
    session.error = undefined
    filters.saved = undefined
  })

  it('enters the debug container it was opened for', async () => {
    podIs(['app'], { 'debugger-a': RUNNING })
    await openFor('debugger-a')
    expect(entered()).toEqual(['debugger-a'])
  })

  it('still names it when the pod cannot be read', async () => {
    client.getManifest.mockRejectedValue(new Error('unavailable'))
    await openFor('debugger-a')
    expect(entered()).toEqual(['debugger-a'])
  })

  it('says that a debug container has ended instead of entering it or another one', async () => {
    podIs(['app'], { 'debugger-a': ENDED })
    await openFor('debugger-a')
    expect(entered()).toEqual([])
    expect(xterm.write).toHaveBeenCalledWith('t1', expect.stringContaining('debugger-a has ended'))
  })

  it('drops an earlier choice that has ended, and keeps one that has not', async () => {
    filters.saved = { selectedContainer: 'debugger-a' }
    podIs(['app'], { 'debugger-a': ENDED })
    await openFor()
    expect(entered()).toEqual(['app'])

    exec.ensureSession.mockClear()
    podIs(['app'], { 'debugger-a': RUNNING })
    await openFor()
    expect(entered()).toEqual(['debugger-a'])
  })

  // The full-screen view keeps the picks of an earlier visit, not its session.
  it('enters the container it was opened for, not an earlier pick', async () => {
    filters.saved = { selectedContainer: 'proxy' }
    podIs(['app', 'proxy'])
    session.exists = false
    await openFor('app')
    expect(entered()).toEqual(['app'])
  })

  it('keeps the pick of a panel that only moved: its session is still there', async () => {
    filters.saved = { selectedContainer: 'proxy' }
    podIs(['app', 'proxy'])
    session.status = 'connected'
    await openFor('app')
    expect(entered()).toEqual(['proxy'])
  })

  it('does not lose the pick when it moves again before the pod was read', async () => {
    filters.saved = { selectedContainer: 'proxy', selectedShell: '/bin/sh' }
    client.getManifest.mockReturnValue(new Promise(() => {}))
    const wrapper = await openFor()
    wrapper.unmount()
    for (const [, kept] of filters.update.mock.calls) expect(kept).toMatchObject({ selectedContainer: 'proxy' })
    expect(filters.update).toHaveBeenCalled()
  })

  it('leaves the session alone when it moved during Reconnect', async () => {
    podIs(['app'])
    const wrapper = await openFor('app')
    session.status = 'closed'
    await wrapper.vm.$nextTick()
    let read: (value: unknown) => void = () => {}
    client.getManifest.mockReturnValue(new Promise(resolve => { read = resolve }))
    exec.ensureSession.mockClear()
    await wrapper.findAll('button').find(b => b.text() === 'Reconnect')!.trigger('click')
    wrapper.unmount()
    read({ manifest: '{"spec":{"containers":[{"name":"app"}]}}' })
    await flushPromises()
    expect(exec.destroySession).not.toHaveBeenCalled()
    expect(exec.ensureSession).not.toHaveBeenCalled()
  })

  it('connects by itself to a pod with one container of its own, debug containers or not', async () => {
    podIs(['app'], { 'debugger-a': RUNNING })
    await openFor()
    expect(entered()).toEqual(['app'])
  })

  it('waits for a choice between several of the pod\'s own', async () => {
    podIs(['app', 'proxy'])
    await openFor()
    expect(entered()).toEqual([])
  })

  it('looks at the pod again on Reconnect, once however often it is pressed', async () => {
    podIs(['app'], { 'debugger-a': RUNNING })
    const wrapper = await openFor('debugger-a')
    exec.ensureSession.mockClear()
    session.status = 'closed'
    await wrapper.vm.$nextTick()
    podIs(['app'], { 'debugger-a': ENDED })

    client.getManifest.mockClear()
    const button = wrapper.findAll('button').find(b => b.text() === 'Reconnect')!
    await button.trigger('click')
    await button.trigger('click')
    await flushPromises()
    expect(client.getManifest).toHaveBeenCalledTimes(1)
    expect(entered()).toEqual([])
    expect(xterm.write).toHaveBeenCalledWith('t1', expect.stringContaining('debugger-a has ended'))
  })
})

describe('ExecPanel — moved to the other side with its session', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    session.exists = true
    session.error = undefined
    filters.saved = { selectedContainer: 'proxy' }
    podIs(['app', 'proxy'])
  })

  it('shows a live terminal at once, before the pod is read, and opens no second one', async () => {
    session.status = 'connected'
    let read: (value: unknown) => void = () => {}
    client.getManifest.mockReturnValue(new Promise(resolve => { read = resolve }))
    await openFor()
    expect(xterm.attach).toHaveBeenCalledTimes(1)
    expect(exec.attach).toHaveBeenCalledTimes(1)
    read({ manifest: '{"spec":{"containers":[{"name":"app"},{"name":"proxy"}]}}' })
    await flushPromises()
    expect(entered()).toEqual(['proxy'])
  })

  it.each(['idle', 'closed', 'error'])('keeps the output of an %s session in view; no container was named, so none is entered', async (status) => {
    session.status = status
    await openFor()
    expect(xterm.attach).toHaveBeenCalledTimes(1)
    expect(entered()).toEqual([])
  })

  it('goes on connecting when it moved meanwhile', async () => {
    session.status = 'connecting'
    exec.ensureSession.mockReturnValueOnce(new Promise<void>(() => {}))
    const old = await openFor()
    old.unmount()
    await openFor()
    expect(entered()).toEqual(['proxy', 'proxy'])
  })

  it('shows nothing for a tab that never connected: the choice is still open', async () => {
    session.exists = false
    filters.saved = undefined
    await openFor()
    expect(xterm.attach).not.toHaveBeenCalled()
  })
})

describe('ExecPanel — an image without a shell', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    session.exists = true
    session.status = 'idle'
    session.error = undefined
    filters.saved = undefined
    podIs(['app'])
  })

  it('offers Debug with the container as its target', async () => {
    const wrapper = await openFor()
    expect(wrapper.find('[data-testid="exec-debug"]').exists()).toBe(false)

    session.error = 'exec: "/bin/bash": stat /bin/bash: no such file or directory'
    session.status = 'error'
    await flushPromises()
    expect(xterm.write).toHaveBeenCalledWith('t1', expect.stringContaining('no shell'))
    await wrapper.find('[data-testid="exec-debug"]').trigger('click')
    expect(actions.executeActionById).toHaveBeenCalledWith('action.debug',
      [expect.objectContaining({ kind: 'pods', name: 'web-0', container: 'app' })])
  })

  it('does not for another error', async () => {
    const wrapper = await openFor()
    session.error = 'pods "web-0" is forbidden'
    session.status = 'error'
    await flushPromises()
    expect(wrapper.find('[data-testid="exec-debug"]').exists()).toBe(false)
  })
})
