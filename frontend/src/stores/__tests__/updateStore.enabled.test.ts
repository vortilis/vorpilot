/**
 * updateStore — a build without an updater (Binding.Enabled() false, the
 * default for a build of the open source) never checks for updates, so no
 * toast and no indicator appear; a build with one checks at start.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'

const binding = vi.hoisted(() => ({
  Enabled: vi.fn(),
  Check: vi.fn(),
  CurrentVersion: vi.fn(),
  Install: vi.fn(),
  IsUpdateInProgress: vi.fn(),
}))

vi.mock('@/../wailsjs/go/updater/Binding', () => binding)

import { useUpdateStore } from '../updateStore'

// The store imports the binding module lazily: give that import and the
// promise chain after it a few turns of the event loop.
async function settle() {
  for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r, 0))
}

describe('updateStore — updates on or off', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    binding.CurrentVersion.mockResolvedValue('1.2.3')
    binding.Check.mockResolvedValue({ hasUpdate: false })
  })
  afterEach(() => {
    useUpdateStore().stopPeriodicCheck()
  })

  it('never checks when the build has no updater', async () => {
    binding.Enabled.mockResolvedValue(false)
    const store = useUpdateStore()
    store.startPeriodicCheck()
    await settle()
    expect(binding.Enabled).toHaveBeenCalledOnce()
    expect(binding.Check).not.toHaveBeenCalled()
    expect(store.status).toBe('idle')
    expect(store.currentVersion).toBe('1.2.3')
  })

  it('checks at start when the build has an updater', async () => {
    binding.Enabled.mockResolvedValue(true)
    const store = useUpdateStore()
    store.startPeriodicCheck()
    await settle()
    expect(binding.Check).toHaveBeenCalledOnce()
  })

  it('start, stop, start before Enabled answers leaves one interval', async () => {
    const answers: ((v: boolean) => void)[] = []
    binding.Enabled.mockImplementation(() => new Promise<boolean>((r) => { answers.push(r) }))
    const setInterval = vi.spyOn(window, 'setInterval')
    const store = useUpdateStore()
    store.startPeriodicCheck()
    store.stopPeriodicCheck()
    store.startPeriodicCheck()
    await vi.waitFor(() => expect(answers).toHaveLength(2))
    answers.forEach((answer) => answer(true))
    await settle()
    expect(setInterval).toHaveBeenCalledOnce()
    setInterval.mockRestore()
  })

  it('a stop before Enabled answers starts nothing', async () => {
    let answer: (v: boolean) => void = () => {}
    binding.Enabled.mockReturnValue(new Promise<boolean>((r) => { answer = r }))
    const store = useUpdateStore()
    store.startPeriodicCheck()
    store.stopPeriodicCheck()
    answer(true)
    await settle()
    expect(binding.Check).not.toHaveBeenCalled()
  })
})
