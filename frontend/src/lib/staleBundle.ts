/**
 * staleBundle.ts — recovery from a bundle that a Server upgrade replaced.
 *
 * Views are separate chunks named by content hash, and an upgrade removes the
 * previous version's chunks. A tab opened before the upgrade still runs the old
 * bundle, so its next lazy view fails to load and the page stays empty. The fix
 * is a reload, which fetches the new index.html, at the view the user was
 * opening. Only for a chunk that could not be fetched, only while the server
 * answers (a network outage looks the same and a reload would only lose the
 * tab's state), and once per window of time: a chunk missing from the current
 * version too must not reload forever.
 *
 * Server only: Desktop serves the bundle from its binary, where a failed import
 * is a bug, not a stale chunk (main.ts does not install it there).
 */
import type { Router, RouteLocationNormalized } from 'vue-router'

const STORAGE_KEY = 'vorp:stale-bundle-reload'

/** A second failure within this window means the reload did not help. */
export const RELOAD_WINDOW_MS = 30_000

// A failed dynamic import in Chromium, WebKit and Firefox, and Vite's failure
// to load a chunk's stylesheet.
const CHUNK_ERROR = /Failed to fetch dynamically imported module|Importing a module script failed|error loading dynamically imported module|Unable to preload CSS/i

/** Whether an error is a lazy chunk, or its stylesheet, that could not be loaded. */
export function isChunkLoadError(error: unknown): boolean {
  return error instanceof Error && CHUNK_ERROR.test(error.message)
}

/** How long the server may take to answer before the reload is dropped. */
export const PROBE_TIMEOUT_MS = 5_000

/** What the recovery touches outside itself, injected so tests can drive it. */
export interface StaleBundleDeps {
  storage: () => Storage
  now: () => number
  online: () => boolean
  /** Whether the server serves the app now (not down, not restarting), within PROBE_TIMEOUT_MS. */
  serverAnswers: () => Promise<boolean>
  /** Put the navigation's target in the address bar, as a new history entry unless it is there. */
  showTarget: (fullPath: string) => void
  reload: () => void
  logError: (error: unknown) => void
}

/**
 * The recovery's decisions, apart from the router and window wiring.
 *
 * It never swallows the failure: the import still rejects, so the router and
 * async components see the error and can retry, and the reload runs alongside
 * it. Vite reports a failed chunk before the router does, while the address bar
 * still shows the page the user is leaving, so the target of the navigation in
 * progress is tracked here.
 */
export function createStaleBundleRecovery(deps: StaleBundleDeps) {
  let pending: string | null = null
  /** Finished navigations: one after a failure means the user moved on. */
  let navigations = 0
  let probing = false

  function mayReload(): boolean {
    if (!deps.online()) return false
    try {
      const last = Number(deps.storage().getItem(STORAGE_KEY))
      const elapsed = deps.now() - last
      // A clock that went back (elapsed < 0) allows it: one extra reload at most.
      return !last || elapsed < 0 || elapsed >= RELOAD_WINDOW_MS
    } catch {
      // No storage, no way to tell a second failure from the first.
      return false
    }
  }

  /** One probe at a time; the failures of one navigation share it. */
  async function recover(target: string | null): Promise<void> {
    if (probing || !mayReload()) return
    probing = true
    const navigationsAtFailure = navigations
    try {
      if (!(await deps.serverAnswers())) return
      // The user went elsewhere while the server was answering: reloading
      // would throw away what they are doing now.
      if (navigations !== navigationsAtFailure) return
      // Checked again: the slot may have been taken meanwhile.
      if (!mayReload()) return
      deps.storage().setItem(STORAGE_KEY, String(deps.now()))
    } catch {
      return
    } finally {
      probing = false
    }
    if (target) deps.showTarget(target)
    deps.reload()
  }

  return {
    beforeNavigation(to: RouteLocationNormalized): void {
      pending = to.fullPath
    },

    afterNavigation(): void {
      pending = null
      navigations++
    },

    /** A failure Vite reports, before it reaches the importer. */
    onPreloadError(error: unknown): void {
      if (isChunkLoadError(error)) void recover(pending)
    },

    /** A failed navigation. Chunk failures are the recovery's; the rest is logged. */
    onNavigationError(error: unknown, to: RouteLocationNormalized): void {
      pending = null
      if (isChunkLoadError(error)) {
        void recover(to.fullPath)
        return
      }
      // Any onError listener stops vue-router's own logging of the error.
      deps.logError(error)
    },
  }
}

/** Wire the recovery to the router and to Vite's preload errors. Server only. */
export function installStaleBundleRecovery(router: Router): void {
  const recovery = createStaleBundleRecovery({
    storage: () => window.sessionStorage,
    now: () => Date.now(),
    online: () => navigator.onLine,
    serverAnswers: async () => {
      try {
        const signal = AbortSignal.timeout(PROBE_TIMEOUT_MS)
        return (await fetch('/index.html', { cache: 'no-store', signal })).ok
      } catch {
        return false
      }
    },
    // A new entry, so Back returns to the page the user was on; none when the
    // address already shows it (the first navigation of the page).
    showTarget: (fullPath) => {
      if (window.location.hash !== `#${fullPath}`) window.history.pushState(null, '', `#${fullPath}`)
    },
    reload: () => window.location.reload(),
    logError: (error) => console.error(error),
  })

  router.beforeEach((to) => {
    recovery.beforeNavigation(to)
  })
  router.afterEach(() => recovery.afterNavigation())
  router.onError((error, to) => recovery.onNavigationError(error, to))
  // Not cancelled: the import must still reject, or an async component would
  // cache an empty result and stay blank if the reload does not happen.
  window.addEventListener('vite:preloadError', (event) => recovery.onPreloadError(event.payload))
}
