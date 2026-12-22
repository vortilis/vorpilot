<script setup lang="ts">
/**
 * App.vue - Root component
 *
 * Layout is handled by AppLayout in router.
 * This component is a simple router-view wrapper.
 *
 * Initializes global stores on mount:
 * - ClustersStore: loads cluster list and starts watch
 * - DiscoveryStore: subscribes to Discovery API when cluster is selected
 * - CatalogMembership: everything bound to a cluster goes away when
 *   the live catalog stops holding it
 * - ReloadGuard (Server only): the browser asks before a reload while an
 *   operation runs
 *
 * Provides:
 * - KeyboardManager: centralized keyboard handling
 * - NetworkState: tracks online/offline and dispatches reconnection events
 *
 * Error handling:
 * - AppErrorBoundary: catches uncaught errors and shows recovery UI
 *
 * The installed extension (extensions/types.ts) takes part here: its
 * appSetup runs in this setup (watchers, lifecycle hooks — its onMounted runs
 * before this component's own), and its appOverlays render at the end of the
 * tree. Desktop runs the core alone.
 *
 * Global modals:
 * - HelpModal: keyboard shortcuts (F1)
 * - NotificationCenter: toast notifications (outside ErrorBoundary)
 * - ActionDialogs: confirmation and progress dialogs for actions
 * - SubscriptionDebugModal: DEV-only debug panel (Ctrl+Shift+D)
 */
import { onMounted, onUnmounted, watch, defineAsyncComponent } from 'vue'
import { storeToRefs } from 'pinia'
import { useClustersStore } from '@/stores/clustersStore'
import { useContextStore } from '@/stores/contextStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { usePortForwardStore } from '@/stores/portForwardStore'
import { useNotificationStore } from '@/stores/notificationStore'
import { extension } from '@/extensions/registry'
import { isWailsMode, useScoutClient } from '@/services/scoutClient'
import { runtimeConfig } from '@/services/runtimeConfig'
import { provideKeyboardManager } from '@/composables/keyboard'
import { useNetworkState } from '@/composables/useNetworkState'
import { useCatalogMembership } from '@/composables/useCatalogMembership'
import { startupProbe } from '@/lib/startupTrace'
import { installLeakProbe } from '@/lib/leakProbe'
import { installReloadGuard } from '@/lib/reloadGuard'
import { mountedPanelTabs } from '@/components/layout/panelTabShell'
import HelpModal from '@/components/HelpModal.vue'
import NotificationCenter from '@/components/notifications/NotificationCenter.vue'
import ActionDialogs from '@/components/ActionDialogs.vue'
import AppErrorBoundary from '@/components/layout/AppErrorBoundary.vue'
// Wails-only auto-update wiring. The components render nothing in web
// mode (see isWailsMode guards below). Pinia store itself is inert
// until startPeriodicCheck() is called.
import { useUpdateStore } from '@/stores/updateStore'
import { useAutoUpdateNotifications } from '@/composables/useAutoUpdateNotifications'
import WhatsNewDialog from '@/components/updater/WhatsNewDialog.vue'

// DEV-only: conditional import for debug modal
const isDev = import.meta.env.DEV

// Lazy load SubscriptionDebugModal (DEV only, tree-shaken in production)
const SubscriptionDebugModal = isDev
  ? defineAsyncComponent(() => import('@/components/debug/SubscriptionDebugModal.vue'))
  : null

// Sync import - store handles DEV check internally
import { useSubscriptionDebugStore } from '@/stores/subscriptionDebugStore'

// Provide keyboard manager to all children
const keyboardManager = provideKeyboardManager()

// window.__vorpLeakProbe() — leak counters in every build
installLeakProbe({
  keyboardLayers: () => keyboardManager.getLayerCount(),
  mountedPanelTabs: () => mountedPanelTabs.size,
})

// Enable network state tracking (dispatches vorp:network-restored and
// vorp:connection-recover events consumed by the subscription stores)
useNetworkState()

// Initialize global stores
const clustersStore = useClustersStore()
const contextStore = useContextStore()
const discoveryStore = useDiscoveryStore()
const portForwardStore = usePortForwardStore()
const notificationStore = useNotificationStore()
const updateStore = useUpdateStore()
const scoutClient = useScoutClient()

// The single rule that keeps the UI inside the user's catalog.
useCatalogMembership()

// On Server a reload cuts a running bulk action and loses an operation's
// progress, so the browser asks first; Desktop keeps them going (lib/reloadGuard.ts).
if (!isWailsMode) installReloadGuard()

// On wake clustersStore revalidates the open cluster on its own; it
// cannot import contextStore (see clustersStore-openCluster.ts), so it gets it here.
clustersStore.setOpenClusterSource(() => contextStore.cluster)

// Auto-update notification handler — returns a teardown fn kept around
// for onUnmounted. Created regardless of mode (composable holds no
// subscriptions until its watchers see state changes from the store,
// which in turn only runs when updateStore.startPeriodicCheck() fires,
// which is Wails-guarded in onMounted below).
let stopUpdateNotifications: (() => void) | null = null

const { cluster } = storeToRefs(contextStore)

// Fetch Scout version at startup and show in notification
async function fetchScoutVersion(): Promise<void> {
  try {
    const version = await scoutClient.getSystemVersion?.()
    if (version) {
      notificationStore.addNotification({
        id: crypto.randomUUID(),
        type: 'info',
        title: 'Scout Connected',
        message: `Version: ${version.version}${version.goVersion ? ` (${version.goVersion})` : ''}`,
        createdAt: Date.now(),
        dismissed: false,
      })
    }
  } catch (err) {
    console.error('[App] Failed to get Scout version:', err)
  }
}

// Subscribe to Discovery API when cluster changes
watch(
  cluster,
  (clusterId) => {
    if (clusterId) {
      discoveryStore.subscribeToCluster(clusterId)
    } else {
      discoveryStore.unsubscribeFromCluster()
    }
  },
  { immediate: true }
)

// The installed extension's part of the app: its watchers and
// lifecycle hooks are registered here, in this component's setup, so they live
// and die with the app. Desktop runs the core alone.
const ext = extension()
const extensionOverlays = ext.appOverlays ?? []
ext.appSetup?.({ scoutClient, clustersStore })

// DEV-only: Hotkey handler for debug panel (Ctrl+Shift+D / Cmd+Shift+D)
const handleGlobalKeyDown = (e: KeyboardEvent) => {
  if (!isDev) return
  // Ctrl+Shift+D or Cmd+Shift+D
  if ((e.ctrlKey || e.metaKey) && e.shiftKey && e.key.toLowerCase() === 'd') {
    e.preventDefault()
    const debug = useSubscriptionDebugStore()
    debug.toggle()
  }
}

onMounted(async () => {
  // D4 — root component mounted; everything below is the first wave of startup
  // work (see lib/startupTrace.ts).
  startupProbe('D4', 'app-onmounted')

  // Web mode: fetch runtime config FIRST so consumers (e.g. SCOUT_FIELD_MANAGER
  // in apply flows) have values when later code starts data RPCs.
  // GetConfig must answer whatever an extension's interceptors refuse.
  if (!isWailsMode) {
    await runtimeConfig.init(scoutClient)
  }

  // Init clusters store with retry - loads cluster list and starts watch.
  // Uses exponential backoff on connection errors.
  // Note: no separate connect() call -- initWithRetry() -> doInit()
  // calls listClusters() which lazily creates the cluster client.
  clustersStore.initWithRetry()

  // Ask Scout to run its first validation pass. Embedded Scout is
  // configured with InitialValidationOnDemand, so it deliberately validates nothing
  // until we say so — that is what keeps the exec-plugin storm off the machine while
  // the window comes up. Without this call Scout falls back to its periodic tick and
  // cluster statuses arrive a full minute after launch.
  //
  // Double rAF so the request lands AFTER the first real frame is on screen: a single
  // rAF callback still runs before that frame is painted, and the whole point is to
  // not compete with it. No-op outside Wails (the store guards it).
  requestAnimationFrame(() => {
    requestAnimationFrame(() => clustersStore.forceRevalidate())
  })

  // Restore port-forward sessions and start lifecycle polling for both transports.
  // Desktop uses embedded sessions; a server with an extension's port-forward, remote helper sessions.
  await portForwardStore.initialize()

  // Auto-update: desktop-only. Hooks toast pipeline to store state,
  // then starts the 24h periodic check loop. Both sides are idempotent —
  // startPeriodicCheck() returns if already running.
  if (isWailsMode) {
    stopUpdateNotifications = useAutoUpdateNotifications()
    updateStore.startPeriodicCheck()
  }

  // Fetch Scout version at startup (gRPC-Web only - shows standalone Scout server version)
  // In Wails mode, Scout is embedded and version matches the app build
  if (!isWailsMode) {
    fetchScoutVersion()
    // NOTE: runtimeConfig.init() already called above -- no duplicate call here
  }

  // DEV-only: register global hotkey for debug panel
  if (isDev) {
    window.addEventListener('keydown', handleGlobalKeyDown)
  }
})

onUnmounted(() => {
  // Cleanup auto-update: stop the 24h timer and detach toast watchers.
  // Both no-ops when not started (web mode).
  updateStore.stopPeriodicCheck()
  stopUpdateNotifications?.()
  stopUpdateNotifications = null

  // Cleanup port-forward store
  portForwardStore.cleanup()

  // DEV-only: cleanup global hotkey listener
  if (isDev) {
    window.removeEventListener('keydown', handleGlobalKeyDown)
  }
})
</script>

<template>
  <!-- An extension's layout banners render inside AppLayout's SidebarInset
       (ExtensionBanners), so they never overlay the fixed Sidebar. Trade-off:
       if AppErrorBoundary trips, they disappear with the rest of the tree. -->
  <AppErrorBoundary>
    <router-view />
    <HelpModal />
    <ActionDialogs />
  </AppErrorBoundary>
  <!-- NotificationCenter outside ErrorBoundary to show notifications even on error -->
  <NotificationCenter />
  <!-- An extension's overlays (e.g. a screen that blocks the app), in its order. -->
  <component :is="overlay" v-for="(overlay, index) in extensionOverlays" :key="index" />
  <!-- Desktop only: What's new since the last version the user was told
       about, checked once at start (features/whatsnew). The notes of every
       release are in Settings → About. -->
  <WhatsNewDialog v-if="isWailsMode" />
  <!-- DEV-only debug modal - use :is to handle null component in production -->
  <component
    v-if="isDev && SubscriptionDebugModal"
    :is="SubscriptionDebugModal"
  />
</template>
