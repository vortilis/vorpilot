/**
 * withSetup.ts — runs a composable inside a real component for a test.
 *
 * A composable called straight from a test has no component instance, so its
 * onMounted / onUnmounted hooks are dropped (Vue warns about each) and its
 * cleanup is never exercised. withSetup mounts a throwaway app whose setup()
 * calls the composable, returns what it returned, and registers the app: the
 * global afterEach in setup.ts unmounts every app a test left mounted, so a
 * subscription a test opened never outlives it. A test that checks the cleanup
 * calls the returned unmount() itself, then asserts.
 */
import { createApp, type App } from 'vue'

const mounted = new Set<App>()

export interface SetupResult<T> {
  result: T
  /** Unmounts the component: onUnmounted hooks and scope disposers run. */
  unmount: () => void
}

/**
 * Calls composable() inside the setup of a mounted component.
 * `install` adds plugins (a router, a provide) to the app before it mounts.
 */
export function withSetup<T>(composable: () => T, install?: (app: App) => void): SetupResult<T> {
  let result: T | undefined
  const app = createApp({
    setup() {
      result = composable()
      return () => null
    },
  })
  install?.(app)
  app.mount(document.createElement('div'))
  mounted.add(app)
  return {
    result: result as T,
    unmount: () => {
      if (mounted.delete(app)) app.unmount()
    },
  }
}

/** Unmounts every app withSetup mounted and the test did not unmount. */
export function unmountAllSetups(): void {
  for (const app of mounted) app.unmount()
  mounted.clear()
}
