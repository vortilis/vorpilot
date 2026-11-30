/**
 * AppLayout - Main grid-based application layout
 *
 * Structure:
 * ┌─────────────────────────────────────────────────────────────┐
 * │ COMMAND PALETTE HEADER (48px)                               │
 * ├──────────┬──────────────────────────────────────────────────┤
 * │          │ VIEW CONTENT                                     │
 * │ SIDEBAR  │ (router-view)                                    │
 * │          │                                                  │
 * │          ├──────────────────────────────────────────────────┤
 * │          │ QUICK INFO BAR (48px, conditional)               │
 * │          ├──────────────────────────────────────────────────┤
 * │          │ BOTTOM PANEL (collapsible, 30vh)                 │
 * ├──────────┴──────────────────────────────────────────────────┤
 * │ STATUS BAR (32px)                                           │
 * └─────────────────────────────────────────────────────────────┘
 *
 * Grid areas:
 * - header: CommandPaletteHeader
 * - sidebar: AppSidebar (via SidebarProvider)
 * - main: router-view (Views with their own ViewToolbar)
 * - quickinfo: QuickInfoBar (conditional, selection-based)
 * - bottom: BottomPanel (collapsible, tabs-based)
 * - status: StatusBar
 */
<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { storeToRefs } from 'pinia'
import { SidebarProvider, SidebarInset } from '@/components/ui/sidebar'
import AppSidebar from '@/components/layout/AppSidebar.vue'
import ClusterAuthOverlay from '@/components/ClusterAuthOverlay.vue'
import CommandPaletteHeader from '@/components/layout/CommandPaletteHeader.vue'
import PinnedViewsBar from '@/components/layout/PinnedViewsBar.vue'
import StatusBar from '@/components/layout/StatusBar.vue'
import QuickInfoBar from '@/components/layout/QuickInfoBar.vue'
import FilterBar from '@/components/filters/FilterBar.vue'
import BottomPanel from '@/components/layout/BottomPanel.vue'
import { useGlobalKeyboard, useQuickAccessKeyboard } from '@/composables/keyboard'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import { useFocusedResourceStore } from '@/stores/focusedResourceStore'
import { usePinnedViewsStore } from '@/stores/pinnedViewsStore'
import { useClusterSubscriptionGate } from '@/composables/useClusterSubscriptionGate'
import { dataViewEpoch } from '@/composables/useIdentityChange'
import { routeViewKey } from '@/lib/routeViewKey'
import ExtensionBanners from '@/components/layout/ExtensionBanners.vue'

// Register global keyboard layer (handles :, /, Ctrl+B, Ctrl+J, F1, Escape, Backspace)
useGlobalKeyboard()

// Register quick access keyboard layer (handles 0-8 for favorites navigation)
useQuickAccessKeyboard()

// Panel position for conditional placement
const panelStore = useBottomPanelStore()
const { position } = storeToRefs(panelStore)

// Focused resource for QuickInfoBar (from ResourceTable via Pinia store)
const focusedStore = useFocusedResourceStore()
const { resource: focusedResource, resourceType, isEnabled } = storeToRefs(focusedStore)

// Pinned views store for tab bar visibility
const pinnedStore = usePinnedViewsStore()
const { isEmpty: noPinnedViews } = storeToRefs(pinnedStore)

// Drives the app-wide warning banner AND the dimmed (frozen) content
// when the CURRENT cluster's sign-in has expired (reason=NEEDS_AUTH). Keyed on the
// route's cluster, so it auto-clears on HEALTHY re-sync and never fires on
// non-cluster routes (home/settings have no :cluster param → needsAuth false).
const route = useRoute()
const currentClusterId = computed(() => route.params.cluster as string | undefined)
const { needsAuth: clusterNeedsAuth } = useClusterSubscriptionGate(currentClusterId)

// A data view (reopenOnIdentity) remounts when the session's groups
// change, reopening its streams under the new groups. Exec, logs,
// yaml, files and deploy are keyed on their target instead: a new cluster,
// pod, namespace or container is a fresh mount, a new identity is not (they
// keep their shell, stream or edits). See routeViewKey.
// KeepAlive (:max="1") replaces the cached ResourceView with the newly keyed
// one; if the epoch moved while a detail route was shown, the stale cached
// list is replaced on the next visit of a list instead.
const viewKey = computed(() => routeViewKey(route, dataViewEpoch.value))

</script>

<template>
  <SidebarProvider>
    <AppSidebar />
    <SidebarInset class="flex flex-col h-screen overflow-hidden">
      <!-- An extension's banners: in-flow inside SidebarInset so they never
           overlay the fixed Sidebar (cluster selector at the top). -->
      <ExtensionBanners />
      <!-- Typed sign-in-expired warning banner. Mounted at the
           banners' level (ABOVE the header) so it is
           visible on EVERY cluster-scoped view, not only the resource table. -->
      <ClusterAuthOverlay />

      <!-- Command Palette Header -->
      <CommandPaletteHeader />

      <!-- Pinned Views Tab Bar (Transition wraps component for leave-animation support) -->
      <Transition name="slide-down">
        <PinnedViewsBar v-if="!noPinnedViews" />
      </Transition>

      <!-- Content area + optional right panel -->
      <div class="flex flex-1 overflow-hidden">
        <!-- Dim the routed content while the current cluster's sign-in
             is expired so the frozen data visibly reads as inert (not "alive").
             Opacity only (data stays readable/inspectable — "data may be stale"). -->
        <main class="flex-1 overflow-auto transition-opacity duration-200" :class="{ 'opacity-50': clusterNeedsAuth }">
          <router-view v-slot="{ Component }">
            <KeepAlive :include="['ResourceView']" :max="1">
              <component :is="Component" :key="viewKey" />
            </KeepAlive>
          </router-view>
        </main>

        <!-- Right-docked panel -->
        <BottomPanel v-if="position === 'right'" />
      </div>

      <!-- Filter Bar (shows when label filters are active) -->
      <FilterBar />

      <!-- Quick Info Bar (shows on focused resource in table, toggle with double Backquote) -->
      <QuickInfoBar v-if="isEnabled" :resource="focusedResource" :resource-type="resourceType" />

      <!-- Bottom-docked panel -->
      <BottomPanel v-if="position === 'bottom'" />

      <!-- Status Bar -->
      <StatusBar />
    </SidebarInset>
  </SidebarProvider>
</template>
