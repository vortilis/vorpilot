/**
 * staleBundle.test.ts — a view of a replaced bundle reloads the page at that
 * view, once; other failures, an unreachable server, a user who moved on and a
 * chunk that stays missing do not reload it.
 */
import { describe, it, expect } from 'vitest'
import type { RouteLocationNormalized } from 'vue-router'
import {
  createStaleBundleRecovery,
  isChunkLoadError,
  RELOAD_WINDOW_MS,
  type StaleBundleDeps,
} from '../staleBundle'

const STALE = new TypeError('Failed to fetch dynamically imported module: https://hub/assets/YamlView-CKv0zkp8.js')
const route = (fullPath: string) => ({ fullPath }) as RouteLocationNormalized
const settle = () => new Promise((resolve) => setTimeout(resolve, 0))

function memoryStorage(): Storage {
  const values = new Map<string, string>()
  return {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => { values.set(key, value) },
    removeItem: (key: string) => { values.delete(key) },
    clear: () => values.clear(),
    key: () => null,
    get length() { return values.size },
  }
}

function setup(overrides: Partial<StaleBundleDeps> = {}) {
  const events: string[] = []
  const storage = memoryStorage()
  let now = 1_000_000
  const deps: StaleBundleDeps = {
    storage: () => storage,
    now: () => now,
    online: () => true,
    serverAnswers: async () => true,
    showTarget: (fullPath) => { events.push(`target ${fullPath}`) },
    reload: () => { events.push('reload') },
    logError: (error) => { events.push(`log ${(error as Error).message}`) },
    ...overrides,
  }
  const reloads = () => events.filter((event) => event === 'reload').length
  return { recovery: createStaleBundleRecovery(deps), events, reloads, advance: (ms: number) => { now += ms } }
}

describe('isChunkLoadError', () => {
  it.each([
    'Failed to fetch dynamically imported module: https://hub/assets/YamlView-CKv0zkp8.js',
    'Importing a module script failed.',
    'error loading dynamically imported module: https://hub/assets/YamlView.js',
    'Unable to preload CSS for /assets/YamlView-B1f13YTf.css',
  ])('recognises %s', (message) => {
    expect(isChunkLoadError(new TypeError(message))).toBe(true)
  })

  it('ignores other errors', () => {
    expect(isChunkLoadError(new ReferenceError('foo is not defined'))).toBe(false)
    expect(isChunkLoadError('Failed to fetch dynamically imported module')).toBe(false)
    expect(isChunkLoadError(null)).toBe(false)
  })
})

describe('createStaleBundleRecovery', () => {
  it('reloads at the view being opened, the target set before the reload', async () => {
    const { recovery, events } = setup()
    recovery.beforeNavigation(route('/c/x/deployments/coredns/yaml'))
    recovery.onPreloadError(STALE)
    await settle()
    expect(events).toEqual(['target /c/x/deployments/coredns/yaml', 'reload'])
  })

  it('reloads where the user is when no navigation is in progress', async () => {
    const { recovery, events } = setup()
    recovery.beforeNavigation(route('/c/x/pods'))
    recovery.afterNavigation()
    recovery.onPreloadError(STALE)
    await settle()
    expect(events).toEqual(['reload'])
  })

  it('leaves an error of the view itself alone', async () => {
    const { recovery, events } = setup()
    recovery.onPreloadError(new ReferenceError('foo is not defined'))
    await settle()
    expect(events).toEqual([])
  })

  it('does not reload offline', async () => {
    const { recovery, events } = setup({ online: () => false })
    recovery.onPreloadError(STALE)
    await settle()
    expect(events).toEqual([])
  })

  it('does not reload or move the address when the server does not answer', async () => {
    let answers = false
    const { recovery, events, reloads } = setup({ serverAnswers: async () => answers })
    recovery.beforeNavigation(route('/c/x/pods'))
    recovery.onPreloadError(STALE)
    await settle()
    expect(events).toEqual([])
    // The failed attempt took no slot: the next failure, with the server back, reloads.
    answers = true
    recovery.onPreloadError(STALE)
    await settle()
    expect(reloads()).toBe(1)
  })

  it('does not reload when the user moved on while the server was answering', async () => {
    let answer: (value: boolean) => void = () => {}
    const { recovery, events } = setup({ serverAnswers: () => new Promise((resolve) => { answer = resolve }) })
    recovery.beforeNavigation(route('/c/x/pods/p/yaml'))
    recovery.onPreloadError(STALE)
    recovery.onNavigationError(STALE, route('/c/x/pods/p/yaml'))
    recovery.beforeNavigation(route('/c/x/nodes'))
    recovery.afterNavigation()
    answer(true)
    await settle()
    expect(events).toEqual([])
  })

  it('probes once and reloads once for all failures of one navigation', async () => {
    let probes = 0
    const { recovery, reloads } = setup({ serverAnswers: async () => { probes++; return true } })
    recovery.beforeNavigation(route('/c/x/pods'))
    recovery.onPreloadError(new Error('Unable to preload CSS for /assets/PodsView.css'))
    recovery.onPreloadError(STALE)
    recovery.onNavigationError(STALE, route('/c/x/pods'))
    await settle()
    expect(probes).toBe(1)
    expect(reloads()).toBe(1)
  })

  it('does not reload again within the window, and does after it', async () => {
    const { recovery, reloads, advance } = setup()
    recovery.onPreloadError(STALE)
    await settle()
    advance(RELOAD_WINDOW_MS - 1)
    recovery.onPreloadError(STALE)
    await settle()
    expect(reloads()).toBe(1)
    advance(1)
    recovery.onPreloadError(STALE)
    await settle()
    expect(reloads()).toBe(2)
  })

  it('allows a reload after the clock went back', async () => {
    const { recovery, reloads, advance } = setup()
    recovery.onPreloadError(STALE)
    await settle()
    advance(-60_000)
    recovery.onPreloadError(STALE)
    await settle()
    expect(reloads()).toBe(2)
  })

  it('does not reload without storage', async () => {
    const { recovery, events } = setup({ storage: () => { throw new DOMException('denied', 'SecurityError') } })
    recovery.onPreloadError(STALE)
    await settle()
    expect(events).toEqual([])
  })

  it('reloads at the target of a navigation that failed on a chunk, without logging it', async () => {
    const { recovery, events } = setup()
    recovery.onNavigationError(STALE, route('/c/x/nodes'))
    await settle()
    expect(events).toEqual(['target /c/x/nodes', 'reload'])
  })

  it('logs every other navigation error', async () => {
    const { recovery, events } = setup()
    recovery.onNavigationError(new Error('guard bug'), route('/c/x/nodes'))
    await settle()
    expect(events).toEqual(['log guard bug'])
  })
})
