/**
 * Global Keyboard Layer
 *
 * Handles global keyboard shortcuts (Priority 0):
 * - `:` (Shift+;) → Open command mode
 * - `/` → Open filter mode
 * - Backspace → Router back
 * - Escape → Close/Cancel (context-dependent)
 * - F1 → Help modal
 * - Ctrl+B → Toggle sidebar
 * - Ctrl+J → Toggle bottom panel
 * - Cmd+S / Ctrl+S → Open cluster shell (Wails only; web build swallows to suppress browser "Save Page")
 * - ` (Backquote) → Quick action (single/double press)
 * - Ctrl+A → preventDefault fallback (higher-priority layers handle context-specific behavior)
 *
 * Uses provide/inject pattern - call in AppLayout or similar root component.
 */

import { useRouter, useRoute } from 'vue-router'
import { useKeyboardLayer } from './useKeyboardLayer'
import { clearDrilldownNavigation } from '@/composables/useDrilldown'
import { useCommandInputStore } from '@/stores/commandInputStore'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import { useHelpModalStore } from '@/stores/helpModalStore'
import { useFocusedResourceStore } from '@/stores/focusedResourceStore'
import { useClustersStore } from '@/stores/clustersStore'
import { useSidebar } from '@/components/ui/sidebar/utils'

// Wails detection (same pattern as scoutClient.ts)
const isWailsMode = typeof window !== 'undefined' && 'go' in window

// Double-tap detection for Backquote
const DOUBLE_TAP_THRESHOLD = 300 // ms
let lastBackquoteTime = 0

export interface UseGlobalKeyboardOptions {
  /** Whether global layer is enabled (default: true) */
  enabled?: boolean
}

/**
 * Register global keyboard layer.
 * Call in AppLayout to enable global shortcuts.
 */
export function useGlobalKeyboard(options: UseGlobalKeyboardOptions = {}) {
  const { enabled = true } = options

  const router = useRouter()
  const route = useRoute()
  const commandInputStore = useCommandInputStore()
  const bottomPanelStore = useBottomPanelStore()
  const helpModalStore = useHelpModalStore()
  const focusedResourceStore = useFocusedResourceStore()
  const clustersStore = useClustersStore()

  // Sidebar context may not be available if called outside SidebarProvider
  let sidebarContext: ReturnType<typeof useSidebar> | null = null
  try {
    sidebarContext = useSidebar()
  } catch {
    // Sidebar not available (outside SidebarProvider)
    console.debug('[useGlobalKeyboard] Sidebar context not available')
  }

  useKeyboardLayer({
    id: 'global',
    enabled,
    handlers: {
      /**
       * `:` - Open command mode
       */
      'global.commandMode': () => {
        commandInputStore.activateCommandMode()
        return true
      },

      /**
       * `/` - Open filter mode
       * On detail page, navigates back to list first
       */
      'global.filterMode': () => {
        // On detail page (has :name param), navigate back to list first
        if (route.params.name) {
          const cluster = encodeURIComponent(route.params.cluster as string)
          const resourceType = route.params.resourceType as string
          const ns = route.query.ns as string | undefined
          const listPath = ns
            ? `/c/${cluster}/${resourceType}?ns=${ns}`
            : `/c/${cluster}/${resourceType}`
          router.push(listPath)
        }
        commandInputStore.activateFilterMode()
        return true
      },

      /**
       * Backspace - Router back (on detail pages and pages with explicit back nav)
       * Does NOT trigger on table/list views to avoid accidental navigation
       */
      'global.back': () => {
        // Navigate back on detail pages and pages with explicit back nav
        if (route.meta.isDetail || route.meta.hasBackNav) {
          router.back()
          return true
        }
        return false // Not handled - let other layers try (or do nothing)
      },

      /**
       * Shift+Backspace - Clear drilldown navigation
       * Returns to parent resource view when drilldown filter is active
       */
      'global.clearDrilldown': () => {
        if (!route.query.drilldownFrom) return false
        clearDrilldownNavigation(router, route)
        return true
      },

      /**
       * Escape - Context-dependent close/cancel
       *
       * Priority order:
       * 1. Close help modal if open
       * 2. Close command input if active
       * 3. Navigate back on detail pages or pages with explicit back nav
       *
       * NOTE: Panel close is handled by panel.close (priority 40) with double-tap logic.
       * Do NOT close panel here - it would bypass double-tap requirement for terminals.
       */
      'global.escape': () => {
        // If help modal open, close it
        if (helpModalStore.isOpen) {
          helpModalStore.close()
          return true
        }

        // If command input active, deactivate it
        if (commandInputStore.isActive) {
          commandInputStore.deactivate()
          return true
        }

        // Fallback: on detail pages or back-nav pages, escape navigates back
        if (route.meta.isDetail || route.meta.hasBackNav) {
          router.back()
          return true
        }

        // Let other layers handle (return false to continue propagation)
        return false
      },

      /**
       * F1 - Help modal
       */
      'global.help': () => {
        helpModalStore.toggle()
        return true
      },

      /**
       * Ctrl+B - Toggle sidebar
       */
      'global.toggleSidebar': () => {
        if (sidebarContext) {
          sidebarContext.toggleSidebar()
          return true
        }
        return false
      },

      /**
       * Ctrl+J - Toggle bottom panel
       */
      'global.togglePanel': () => {
        bottomPanelStore.toggle()
        return true
      },

      /**
       * ` (Backquote/IntlBackslash) - Toggle QuickInfoBar
       * Double-tap to toggle, single press ignored
       */
      'global.quickAction': () => {
        const now = Date.now()
        const timeSinceLastPress = now - lastBackquoteTime
        lastBackquoteTime = now

        if (timeSinceLastPress < DOUBLE_TAP_THRESHOLD) {
          // Double-tap: toggle QuickInfoBar
          lastBackquoteTime = 0 // Reset to prevent triple-tap
          focusedResourceStore.toggleEnabled()
          return true
        }

        // Single press: ignored (wait for potential double-tap)
        return true
      },

      /**
       * Cmd+S / Ctrl+S — Open local shell for selected cluster.
       * Desktop (Wails) only. Every branch returns `true` so
       * `useKeyboardManager` fires `preventDefault` even on no-op paths —
       * this suppresses the browser-default "Save Page" dialog in the web
       * build, where the hotkey is registered but disabled via `isWailsMode`.
       */
      'global.clusterShell': () => {
        // Guard: local shell only available in desktop mode.
        // Return true (not false) so preventDefault fires and Cmd+S doesn't
        // leak to the browser-default "Save Page" handler in web builds.
        if (!isWailsMode) return true

        // Get current cluster from route (same pattern as ClusterSwitcher.vue)
        const clusterId = route.params.cluster as string
        if (!clusterId) {
          // No cluster in route — swallow silently (no browser save dialog).
          return true
        }

        // Get cluster info from store
        const cluster = clustersStore.getCluster(clusterId)
        if (!cluster) {
          // Cluster vanished from store between route and handler — swallow.
          return true
        }

        // cluster.context = kubeconfig context name, cluster.name = display name
        bottomPanelStore.openClusterShell(
          cluster.context, // clusterId for tab uniqueness
          cluster.name, // display name for tab label
          cluster.context // kubeconfig context
        )
        return true
      },

      /**
       * Ctrl+Shift+N - Open deploy manifest view
       */
      'global.deployManifest': () => {
        const clusterId = route.params.cluster as string
        if (!clusterId) return false

        router.push(`/c/${encodeURIComponent(clusterId)}/deploy`)
        return true
      },

      /**
       * Ctrl+A - Prevent accidental select-all of entire page content.
       * Higher-priority layers (table, file browser) override this with context-specific behavior.
       */
      'global.preventSelectAll': () => true,
    },
  })
}
