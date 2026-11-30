/**
 * Vitest global setup: a fresh Pinia per test, the apps withSetup mounted
 * unmounted after it, and a test failed by any Vue warning it caused.
 *
 * console.warn is wrapped once for the whole run rather than spied on per
 * test: tests call vi.restoreAllMocks(), which would remove a spy. A test that
 * stubs console.warn itself replaces the wrapper for its duration and so sees
 * its own warnings; the wrapper is back once it restores the stub.
 */
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach } from 'vitest'
import { unmountAllSetups } from './withSetup'

const vueWarnings: string[] = []
const passWarn = console.warn.bind(console)
console.warn = (...args: unknown[]) => {
  if (typeof args[0] === 'string' && args[0].startsWith('[Vue warn]')) {
    vueWarnings.push(args[0])
  }
  passWarn(...args)
}

beforeEach(() => {
  setActivePinia(createPinia())
  vueWarnings.length = 0
})

afterEach(() => {
  unmountAllSetups()
  if (vueWarnings.length > 0) {
    const warnings = vueWarnings.splice(0)
    throw new Error(
      `the test caused ${warnings.length} Vue warning(s); fix the cause:\n  ${warnings.join('\n  ')}`,
    )
  }
})
