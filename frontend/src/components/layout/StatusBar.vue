/**
 * StatusBar - Bottom status bar with action buttons and notification bell
 *
 * Left side: Cluster Shell (Cmd+S, Wails only), Toggle Panel (Ctrl+J), Toggle Info Bar (double-tap `)
 * Center: Bulk sync progress indicator (when active)
 * Right side: NotificationBell
 */
<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { storeToRefs } from 'pinia'
import { Terminal, PanelBottom, Loader2, Check, Info, AlertTriangle } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import { useClustersStore } from '@/stores/clustersStore'
import { useFocusedResourceStore } from '@/stores/focusedResourceStore'
import { useConnectionStatusStore } from '@/stores/connectionStatusStore'
import { getHotkeyById, formatHotkey } from '@/composables/keyboard/hotkeyRegistry'
import { useBulkSyncProgress, formatSyncProgressShort } from '@/composables/useBulkSyncProgress'
import NotificationBell from '@/components/notifications/NotificationBell.vue'
import FilterStatusBadges from '@/components/layout/FilterStatusBadges.vue'

// Wails detection (same pattern as useGlobalKeyboard.ts)
const isWailsMode = typeof window !== 'undefined' && 'go' in window

const route = useRoute()
const panelStore = useBottomPanelStore()
const clustersStore = useClustersStore()
const { isExpanded, hasAnyTabs } = storeToRefs(panelStore)

// QuickInfoBar toggle
const focusedResourceStore = useFocusedResourceStore()
const { isEnabled: isQuickInfoEnabled } = storeToRefs(focusedResourceStore)


// Bulk sync progress tracking
const { activeSyncs, hasActiveSyncs } = useBulkSyncProgress()

// Connection-loss signal published by the active page. Shown only for the
// cluster currently in the route, so a stale value never bleeds across a cluster switch.
const connectionStatusStore = useConnectionStatusStore()
const connectionAlert = computed(() => {
  const s = connectionStatusStore.current
  if (!s || s.clusterId !== (route.params.cluster as string)) return null
  return s
})

// Current cluster from route (reactive)
const currentCluster = computed(() => {
  const clusterId = route.params.cluster as string
  if (!clusterId) return null
  return clustersStore.getCluster(clusterId) ?? null
})

// Shell button enabled only when cluster is available
// (isWailsMode check not needed here - button is hidden via v-if in template)
const canOpenShell = computed(() => currentCluster.value !== null)

// Hotkey definitions from registry (single source of truth)
const shellHotkey = getHotkeyById('global.clusterShell')!
const panelHotkey = getHotkeyById('global.togglePanel')!

// Open cluster shell (same logic as useGlobalKeyboard.ts)
function openClusterShell(): void {
  const cluster = currentCluster.value
  if (!cluster) return
  panelStore.openClusterShell(cluster.context, cluster.name, cluster.context)
}
</script>

<template>
  <footer
    class="h-9 shrink-0 border-t px-4 flex items-center justify-between"
    :class="connectionAlert ? 'is-connection-alert' : 'border-border bg-muted/30'"
  >
    <!-- Left side: action buttons -->
    <div class="flex items-center gap-1">
      <!-- Cluster Shell button (Wails only, disabled without cluster) -->
      <Tooltip v-if="isWailsMode">
        <TooltipTrigger as-child>
          <Button
            variant="ghost"
            class="h-7 gap-1.5 px-2"
            :disabled="!canOpenShell"
            @click="openClusterShell"
          >
            <Terminal class="size-4" />
            <kbd class="text-[10px] font-mono text-muted-foreground">{{ formatHotkey(shellHotkey) }}</kbd>
          </Button>
        </TooltipTrigger>
        <TooltipContent side="top" :side-offset="4">
          Open cluster shell
        </TooltipContent>
      </Tooltip>

      <!-- Toggle Panel button -->
      <Tooltip>
        <TooltipTrigger as-child>
          <Button
            variant="ghost"
            class="h-7 gap-1.5 px-2"
            :class="{ 'text-primary': isExpanded }"
            :disabled="!hasAnyTabs && !isExpanded"
            @click="panelStore.toggle()"
          >
            <PanelBottom class="size-4" />
            <kbd class="text-[10px] font-mono text-muted-foreground">{{ formatHotkey(panelHotkey) }}</kbd>
          </Button>
        </TooltipTrigger>
        <TooltipContent side="top" :side-offset="4">
          {{ isExpanded ? 'Hide panel' : 'Show panel' }}
        </TooltipContent>
      </Tooltip>

      <!-- Toggle QuickInfoBar button -->
      <Tooltip>
        <TooltipTrigger as-child>
          <Button
            variant="ghost"
            class="h-7 gap-1.5 px-2"
            :class="{ 'text-primary': isQuickInfoEnabled }"
            @click="focusedResourceStore.toggleEnabled()"
          >
            <Info class="size-4" />
            <kbd class="text-[10px] font-mono text-muted-foreground">`</kbd>
          </Button>
        </TooltipTrigger>
        <TooltipContent side="top" :side-offset="4">
          double tap ` — {{ isQuickInfoEnabled ? 'Hide info bar' : 'Show info bar' }}
        </TooltipContent>
      </Tooltip>

      <!-- Divider between action buttons and filter badges -->
      <span class="h-4 w-px bg-border mx-1" aria-hidden="true" />

      <!-- Filter status badges -->
      <FilterStatusBadges />
    </div>

    <!-- Center: connection-loss alert (priority) — else bulk sync progress -->
    <div
      v-if="connectionAlert"
      role="status"
      aria-live="polite"
      class="flex items-center gap-1.5 text-xs font-medium min-w-0"
    >
      <AlertTriangle class="size-3.5 shrink-0" />
      <span class="truncate">{{ connectionAlert.message }}</span>
    </div>
    <div v-else-if="hasActiveSyncs" class="flex items-center gap-2 text-xs text-muted-foreground">
      <div class="flex items-center gap-1.5">
        <template v-for="(sync, index) in activeSyncs" :key="sync.slotKey">
          <span v-if="index > 0" class="text-border">|</span>
          <Tooltip>
            <TooltipTrigger as-child>
              <span class="flex items-center gap-1 cursor-default">
                <Check v-if="sync.isCompleted" class="size-3.5 text-status-success" />
                <Loader2 v-else class="size-3.5 animate-spin text-primary" />
                {{ formatSyncProgressShort(sync) }}
              </span>
            </TooltipTrigger>
            <TooltipContent side="top" :side-offset="4">
              <div class="text-xs">
                <div class="font-medium">{{ sync.resourceType }}</div>
                <div v-if="sync.isCompleted">
                  {{ sync.loaded.toLocaleString() }} objects synced
                </div>
                <div v-else-if="sync.hasTotal">
                  {{ sync.loaded.toLocaleString() }} / {{ sync.total.toLocaleString() }} objects
                </div>
                <div v-else>
                  {{ sync.loaded.toLocaleString() }} objects loaded
                </div>
                <div v-if="!sync.isCompleted" class="text-muted-foreground">
                  {{ Math.round(sync.elapsedMs / 1000) }}s elapsed
                </div>
              </div>
            </TooltipContent>
          </Tooltip>
        </template>
      </div>
    </div>

    <!-- Right side: notification bell -->
    <div class="flex items-center">
      <NotificationBell />
    </div>
  </footer>
</template>

<style scoped>
/*
 * Connection-loss recolor: the whole bar goes amber (--status-warning) and forces a
 * fixed dark foreground on every child — the existing content uses muted/token text
 * colors (kbd hints, FilterStatusBadges, bell) that would wash out on amber otherwise.
 * Same dark-on-amber recipe as ClusterStateBanner, so it stays legible across all four
 * themes. Teleported tooltip content is outside this subtree and is unaffected.
 */
.is-connection-alert {
  background-color: var(--status-warning);
  border-top-color: color-mix(in oklch, var(--status-warning) 65%, #000);
}
.is-connection-alert :deep(*) {
  color: #0a0a0a !important;
}
.is-connection-alert :deep(.bg-border) {
  background-color: color-mix(in oklch, #000 35%, transparent) !important;
}
</style>
