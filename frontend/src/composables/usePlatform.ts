/**
 * usePlatform - Platform detection and restart utilities
 *
 * Detects whether running in Wails desktop or web browser mode.
 * Provides platform-appropriate restart/reload functionality.
 *
 * In desktop mode:
 * - Saves current route to localStorage before restart (survives full process restart)
 * - Performs graceful cleanup of stores/subscriptions before restart
 * - Spawns new app process and quits current one via RestartApp() Go binding
 *
 * NOTE: Store imports are dynamic to avoid circular dependencies
 * (router imports usePlatform at module level)
 */

/** Storage key for preserving route across restart (localStorage survives process restart) */
const RELOAD_ROUTE_KEY = 'vorp-reload-route'

/** Delay before restart to allow graceful cleanup (ms) */
const RELOAD_CLEANUP_DELAY = 150

/**
 * Check if running in Wails desktop environment.
 * Wails injects `window.go` object for Go bindings.
 */
export function isDesktopMode(): boolean {
  return typeof window !== 'undefined' && 'go' in window
}

/**
 * Check if running on macOS.
 * Used for platform-specific keyboard shortcut display (⌥ vs Alt).
 */
export function isMac(): boolean {
  if (typeof navigator === 'undefined') return false
  return navigator.platform.toLowerCase().includes('mac')
}

/**
 * Check if running on Windows.
 * Used where printed shell commands differ (PowerShell quoting).
 */
export function isWindows(): boolean {
  if (typeof navigator === 'undefined') return false
  return navigator.platform.toLowerCase().startsWith('win')
}

/**
 * Save current route for restoration after restart.
 * Uses localStorage which survives full process restart (unlike sessionStorage).
 */
function saveCurrentRoute(): void {
  // Get current hash route (e.g., "#/c/minikube/pods?ns=default")
  const hash = window.location.hash
  if (hash && hash !== '#/' && hash !== '#') {
    localStorage.setItem(RELOAD_ROUTE_KEY, hash)
  }
}

/**
 * Get and clear saved route after restart.
 * Returns the saved route path or null if none.
 */
export function consumeSavedRoute(): string | null {
  const saved = localStorage.getItem(RELOAD_ROUTE_KEY)
  if (saved) {
    localStorage.removeItem(RELOAD_ROUTE_KEY)
    // Remove leading '#' for vue-router navigation
    return saved.startsWith('#') ? saved.slice(1) : saved
  }
  return null
}

/**
 * Perform graceful cleanup of stores before restart.
 * Unsubscribes from all watchers to prevent backend panic on rapid reconnect.
 * Uses dynamic imports to avoid circular dependencies.
 */
async function cleanupBeforeReload(): Promise<void> {
  try {
    // Dynamic imports to avoid circular dependencies (router imports usePlatform)
    const { useClustersStore } = await import('@/stores/clustersStore')
    const { useDiscoveryStore } = await import('@/stores/discoveryStore')

    // Cleanup clusters store (stops cluster watcher)
    const clustersStore = useClustersStore()
    clustersStore.cleanup()

    // Cleanup discovery store (stops discovery watcher)
    const discoveryStore = useDiscoveryStore()
    discoveryStore.unsubscribeFromCluster()

    console.log('[usePlatform] Cleanup completed before reload')
  } catch (e) {
    // Ignore errors during cleanup - we're reloading anyway
    console.warn('[usePlatform] Cleanup error (ignored):', e)
  }
}

/**
 * Restart/reload the application using platform-appropriate method.
 * - Desktop (Wails): Full process restart via RestartApp() Go binding
 * - Web: Uses location.reload() (browser preserves URL)
 */
export async function reloadApp(): Promise<void> {
  if (isDesktopMode()) {
    // Save route to localStorage (survives full process restart)
    saveCurrentRoute()

    // Graceful cleanup of subscriptions before restart
    await cleanupBeforeReload()

    // Small delay to allow cleanup to propagate to backend
    await new Promise((resolve) => setTimeout(resolve, RELOAD_CLEANUP_DELAY))

    // Full app restart: spawn new process + quit current
    const { RestartApp } = await import('../../wailsjs/go/backend/ScoutBackend')
    await RestartApp()

    // --- Previous webview-only reload (kept for rollback) ---
    // const { WindowReloadApp } = await import('../../wailsjs/runtime/runtime')
    // WindowReloadApp()
  } else {
    window.location.reload()
  }
}

/**
 * Composable for platform utilities
 */
export function usePlatform() {
  return {
    isDesktop: isDesktopMode(),
    isMac: isMac(),
    reloadApp,
  }
}
