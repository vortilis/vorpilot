/**
 * ShellEnvBanner.test.ts — the Desktop's banner about the read of the login
 * shell: the text for each outcome (with the file and the shell named, and
 * the wait mentioned only while it lasts); shown only on Desktop and only when
 * PATH did not come from the interactive shell; hidden by a late answer
 * ("shellenv:changed"), updated by the end of the wait; closed for good once
 * closed; Restart restarts the app. The shared status (useShellEnv): asked
 * once for all its users; a late answer checks the clusters again at once.
 * The cloud wizard's wait line, only while the wait lasts.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { shellEnvMessage, type ShellEnvStatus } from '../shellEnvMessage'

enableAutoUnmount(afterEach)

const GetShellEnvStatus = vi.fn<() => Promise<ShellEnvStatus>>()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  GetShellEnvStatus: () => GetShellEnvStatus(),
}))

let changed: ((status: ShellEnvStatus) => void) | undefined
const listeners = vi.fn()
vi.mock('../../../../wailsjs/runtime/runtime', () => ({
  EventsOn: (name: string, callback: (status: ShellEnvStatus) => void) => {
    listeners(name)
    if (name === 'shellenv:changed') changed = callback
    return () => {}
  },
}))

const reloadApp = vi.fn()
vi.mock('@/composables/usePlatform', () => ({
  isDesktopMode: () => 'go' in window,
  reloadApp: () => reloadApp(),
}))

const forceRevalidate = vi.fn()
vi.mock('@/stores/clustersStore', () => ({ useClustersStore: () => ({ forceRevalidate }) }))

function status(over: Partial<ShellEnvStatus>): ShellEnvStatus {
  return { source: 'login', reason: 'timeout', shell: 'zsh', file: '~/.zshrc', waitedSeconds: 5, waiting: true, ...over }
}

describe('shellEnvMessage', () => {
  it('says nothing when the interactive shell answered, or on Windows', () => {
    expect(shellEnvMessage(status({ source: 'interactive', reason: '' }))).toBeNull()
    expect(shellEnvMessage(status({ source: 'not-applicable', reason: '' }))).toBeNull()
  })

  it('names the file that took too long, and the wait while it lasts', () => {
    expect(shellEnvMessage(status({}))).toBe(
      '~/.zshrc took longer than 5 seconds, so VorPilot started without the tools it adds to PATH.' +
        ' VorPilot keeps waiting for a minute. Fix ~/.zshrc, then restart VorPilot.',
    )
    expect(shellEnvMessage(status({ waiting: false }))).not.toContain('keeps waiting')
  })

  it('names the file that ended without answering', () => {
    expect(shellEnvMessage(status({ reason: 'no-answer', waiting: false, file: '~/.bashrc' }))).toBe(
      '~/.bashrc ended without answering (exec, exit or a broken PATH), so VorPilot started without the tools it adds to PATH.' +
        ' Fix ~/.bashrc, then restart VorPilot.',
    )
  })

  it('says the known folders are used when no shell answered', () => {
    expect(shellEnvMessage(status({ source: 'fallback', reason: 'no-answer', waiting: false }))).toBe(
      "Your shell's startup files did not answer, so VorPilot uses a fixed list of folders for PATH.",
    )
    expect(shellEnvMessage(status({ source: 'fallback' }))).toContain('keeps waiting for a minute')
  })

  it('names the shell that did not start', () => {
    expect(shellEnvMessage(status({ source: 'fallback', reason: 'not-started', shell: 'fish', waiting: false }))).toBe(
      'VorPilot could not start fish, so it uses a fixed list of folders for PATH.',
    )
  })
})

describe('ShellEnvBanner', () => {
  // A fresh module each test: the closed state lives in module scope.
  async function mountBanner() {
    const { default: ShellEnvBanner } = await import('../ShellEnvBanner.vue')
    const wrapper = mount(ShellEnvBanner)
    await flushPromises()
    return wrapper
  }

  beforeEach(() => {
    vi.resetModules()
    ;(window as unknown as { go?: object }).go = {}
    changed = undefined
    listeners.mockReset()
    forceRevalidate.mockReset()
    reloadApp.mockReset()
    GetShellEnvStatus.mockReset().mockResolvedValue(status({}))
  })

  afterEach(() => {
    delete (window as unknown as { go?: object }).go
  })

  it('shows the status on Desktop', async () => {
    const wrapper = await mountBanner()
    expect(wrapper.text()).toContain('~/.zshrc took longer than 5 seconds')
  })

  it('shows nothing when PATH came from the interactive shell', async () => {
    GetShellEnvStatus.mockResolvedValue(status({ source: 'interactive', reason: '', waiting: false }))
    const wrapper = await mountBanner()
    expect(wrapper.find('[data-testid="shell-env-banner"]').exists()).toBe(false)
  })

  it('asks nothing off Desktop', async () => {
    delete (window as unknown as { go?: object }).go
    const wrapper = await mountBanner()
    expect(GetShellEnvStatus).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="shell-env-banner"]').exists()).toBe(false)
  })

  it('goes on a late answer, and drops the wait when it ends', async () => {
    const wrapper = await mountBanner()
    changed?.(status({ waiting: false }))
    await flushPromises()
    expect(wrapper.text()).not.toContain('keeps waiting')
    changed?.(status({ source: 'interactive', reason: '', waiting: false }))
    await flushPromises()
    expect(wrapper.find('[data-testid="shell-env-banner"]').exists()).toBe(false)
  })

  it('keeps an event that came before the first answer', async () => {
    let answer: (s: ShellEnvStatus) => void = () => {}
    GetShellEnvStatus.mockReturnValue(new Promise((resolve) => (answer = resolve)))
    const { default: ShellEnvBanner } = await import('../ShellEnvBanner.vue')
    const wrapper = mount(ShellEnvBanner)
    await flushPromises()
    changed?.(status({ source: 'interactive', reason: '', waiting: false }))
    answer(status({}))
    await flushPromises()
    expect(wrapper.find('[data-testid="shell-env-banner"]').exists()).toBe(false)
  })

  it('stays closed once closed, also after a remount', async () => {
    const wrapper = await mountBanner()
    await wrapper.find('[data-testid="shell-env-close"]').trigger('click')
    expect(wrapper.find('[data-testid="shell-env-banner"]').exists()).toBe(false)
    wrapper.unmount()
    const { default: ShellEnvBanner } = await import('../ShellEnvBanner.vue')
    const again = mount(ShellEnvBanner)
    await flushPromises()
    expect(again.find('[data-testid="shell-env-banner"]').exists()).toBe(false)
  })

  it('restarts the app', async () => {
    const wrapper = await mountBanner()
    await wrapper.find('[data-testid="shell-env-restart"]').trigger('click')
    expect(reloadApp).toHaveBeenCalledTimes(1)
  })

  it('asks once for all users, and checks the clusters again on a late answer only', async () => {
    await mountBanner()
    const { default: CloudShellWait } = await import('@/features/cloud/CloudShellWait.vue')
    mount(CloudShellWait)
    await flushPromises()
    expect(GetShellEnvStatus).toHaveBeenCalledTimes(1)
    expect(listeners).toHaveBeenCalledTimes(1)
    changed?.(status({ waiting: false }))
    expect(forceRevalidate).not.toHaveBeenCalled()
    changed?.(status({ source: 'interactive', reason: '', waiting: false }))
    expect(forceRevalidate).toHaveBeenCalledTimes(1)
  })
})

describe('CloudShellWait', () => {
  beforeEach(() => {
    vi.resetModules()
    ;(window as unknown as { go?: object }).go = {}
    changed = undefined
    GetShellEnvStatus.mockReset().mockResolvedValue(status({}))
  })

  afterEach(() => {
    delete (window as unknown as { go?: object }).go
  })

  it('says what the cloud tools wait for, while they wait', async () => {
    const { default: CloudShellWait } = await import('@/features/cloud/CloudShellWait.vue')
    const wrapper = mount(CloudShellWait)
    await flushPromises()
    expect(wrapper.text()).toBe(
      'Waiting for ~/.zshrc to finish, for up to a minute after VorPilot started: the cloud tools need what it sets.',
    )
    changed?.(status({ waiting: false }))
    await flushPromises()
    expect(wrapper.find('[data-testid="cloud-shell-wait"]').exists()).toBe(false)
  })
})
