// ShellPanel.spec.ts - shell selector contract
//
// Asserts the selector is populated from the DetectShells binding on every OS as
// resolved paths (so a non-existent shell can never appear); the persisted default
// is applied and validated on mount (stale default → Auto-detect); picking a shell
// while running confirms then restarts with the new RESOLVED path; a cancelled pick
// does nothing; and a successful start persists the shell as the default.

import { describe, it, expect, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const POWERSHELL_PATH = 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe'
const CMD_PATH = 'C:\\Windows\\System32\\cmd.exe'
const PROPS = { tabId: 't1', clusterId: 'c1', clusterName: 'C1', kubeContext: 'ctx-a' }

// Stable mock fns shared between the store mocks and the test bodies. Hoisted so
// the (also-hoisted) vi.mock factories can close over them, and so we control
// behavior per-test without re-registering mocks.
const h = vi.hoisted(() => ({
  detectShells: vi.fn(),
  getSession: vi.fn(),
  ensureSession: vi.fn(),
  destroySession: vi.fn(),
  confirm: vi.fn(),
  setDefaultShell: vi.fn(),
  xtermAttach: vi.fn((_tabId: string, _container: HTMLElement) => ({ isReconnect: false })),
  settings: { defaultShell: '' as string },
}))

vi.mock('../../../../../wailsjs/go/backend/ScoutBackend', () => ({
  DetectShells: h.detectShells,
}))

// Light store stubs — no real xterm / PTY / Wails IPC.
vi.mock('@/stores/shellSessionStore', () => ({
  useShellSessionStore: () => ({
    getSession: h.getSession,
    sendInput: vi.fn(),
    resize: vi.fn(),
    detach: vi.fn(),
    attach: vi.fn(),
    ensureSession: h.ensureSession,
    destroySession: h.destroySession,
  }),
}))
vi.mock('@/stores/xtermStore', () => ({
  useXtermStore: () => ({
    attach: h.xtermAttach,
    detach: vi.fn(),
    getSize: () => ({ rows: 24, cols: 80 }),
    write: vi.fn(),
    focus: vi.fn(),
    clear: vi.fn(),
    destroy: vi.fn(),
  }),
}))
vi.mock('@/stores/bottomPanelStore', () => ({
  useBottomPanelStore: () => ({ collapse: vi.fn() }),
}))
// settingsStore/actionDialogsStore are real defineStores — must be mocked or the
// component throws "no active Pinia" at mount. defaultShell is read via a getter
// so tests can set h.settings.defaultShell before mount.
vi.mock('@/stores/settingsStore', () => ({
  useSettingsStore: () => ({
    get defaultShell() {
      return h.settings.defaultShell
    },
    setDefaultShell: h.setDefaultShell,
  }),
}))
vi.mock('@/stores/actionDialogsStore', () => ({
  useActionDialogsStore: () => ({ confirm: h.confirm }),
}))

// Force Wails mode BEFORE ShellPanel evaluates its top-level `isWailsMode` const
// (hoisted above the component import).
vi.hoisted(() => {
  ;(globalThis as unknown as { go: unknown }).go = {}
  if (typeof window !== 'undefined') {
    ;(window as unknown as { go: unknown }).go = {}
  }
})

import ShellPanel from '../ShellPanel.vue'

type VM = {
  availableShells: { value: string; label: string }[]
  selectedShell: string
  onSelectShell: (value: string) => Promise<void>
}
const vm = (w: ReturnType<typeof mount>) => w.vm as unknown as VM

beforeEach(() => {
  // clearAllMocks (NOT resetAllMocks) — reset would wipe the mockResolvedValue
  // implementations below and collapse DetectShells to undefined. We still re-seed
  // explicitly so every test starts from a known baseline.
  vi.clearAllMocks()
  h.settings.defaultShell = ''
  h.detectShells.mockResolvedValue([
    { label: 'PowerShell', path: POWERSHELL_PATH },
    { label: 'CMD', path: CMD_PATH },
  ])
  h.getSession.mockReturnValue(undefined)
  h.ensureSession.mockResolvedValue(undefined)
  h.destroySession.mockResolvedValue(undefined)
  h.confirm.mockResolvedValue('confirm')
})

describe('ShellPanel terminal container', () => {
  // FitAddon sizes rows from the computed height of the terminal's parent,
  // which under border-box includes its padding: a padded parent got a row
  // too many and the last line was cut off at the bottom of the panel.
  it('hands xterm an unpadded container, with the padding on its wrapper', async () => {
    mount(ShellPanel, { props: PROPS, attachTo: document.body })
    await flushPromises()

    expect(h.xtermAttach).toHaveBeenCalled()
    const container = h.xtermAttach.mock.calls[0][1]
    expect(Array.from(container.classList).filter((c) => /^p[xytrbl]?-/.test(c))).toEqual([])
    expect(container.parentElement?.classList.contains('p-2')).toBe(true)
  })
})

describe('ShellPanel shell selector', () => {
  it('populates the selector from DetectShells with resolved paths (all OS)', async () => {
    const wrapper = mount(ShellPanel, { props: PROPS })
    await flushPromises()

    const shells = vm(wrapper).availableShells
    // Auto-detect is always first.
    expect(shells[0]).toEqual({ value: 'auto', label: 'Auto-detect' })
    // Entries mapped to their RESOLVED paths.
    expect(shells).toContainEqual({ value: POWERSHELL_PATH, label: 'PowerShell' })
    expect(shells).toContainEqual({ value: CMD_PATH, label: 'CMD' })
    // Never the literal 'pwsh'.
    expect(shells.some((s) => s.value === 'pwsh')).toBe(false)
    // Git Bash omitted when DetectShells does not return it.
    expect(shells.some((s) => s.label === 'Git Bash')).toBe(false)
  })

  it('applies the persisted default when it resolves', async () => {
    h.settings.defaultShell = CMD_PATH
    const wrapper = mount(ShellPanel, { props: PROPS })
    await flushPromises()

    expect(vm(wrapper).selectedShell).toBe(CMD_PATH)
  })

  it('falls back to Auto-detect when the stored default no longer resolves', async () => {
    h.settings.defaultShell = '/opt/homebrew/bin/fish' // not in DetectShells output
    const wrapper = mount(ShellPanel, { props: PROPS })
    await flushPromises()

    expect(vm(wrapper).selectedShell).toBe('auto')
  })

  it('confirms then restarts with the new resolved path while running', async () => {
    h.getSession.mockReturnValue({ status: 'running', sessionId: 's', tabId: 't1' })
    const wrapper = mount(ShellPanel, { props: PROPS })
    await flushPromises()

    // Drop the mount's own create/destroy so we assert only the pick's effect.
    h.ensureSession.mockClear()
    h.destroySession.mockClear()

    await vm(wrapper).onSelectShell(CMD_PATH)
    await flushPromises()

    expect(h.confirm).toHaveBeenCalledTimes(1)
    expect(h.destroySession).toHaveBeenCalled()
    expect(h.ensureSession).toHaveBeenCalled()
    // ensureSession(tabId, clusterName, kubeContext, size, shell) → shell is arg[4].
    expect(h.ensureSession.mock.calls.at(-1)?.[4]).toBe(CMD_PATH)
    expect(vm(wrapper).selectedShell).toBe(CMD_PATH)
  })

  it('does not restart when the restart confirm is cancelled', async () => {
    h.getSession.mockReturnValue({ status: 'running', sessionId: 's', tabId: 't1' })
    h.confirm.mockResolvedValue('cancel')
    const wrapper = mount(ShellPanel, { props: PROPS })
    await flushPromises()

    h.ensureSession.mockClear()
    h.destroySession.mockClear()

    await vm(wrapper).onSelectShell(CMD_PATH)
    await flushPromises()

    expect(h.confirm).toHaveBeenCalledTimes(1)
    expect(h.destroySession).not.toHaveBeenCalled()
    expect(h.ensureSession).not.toHaveBeenCalled()
    expect(vm(wrapper).selectedShell).toBe('auto') // unchanged
  })

  it('persists the shell that started as the default', async () => {
    h.settings.defaultShell = CMD_PATH
    const wrapper = mount(ShellPanel, { props: PROPS })
    await flushPromises()

    expect(h.setDefaultShell).toHaveBeenCalledWith(CMD_PATH)
  })
})
