/**
 * BottomPanel - VS Code-style collapsible panel for shells, logs, exec, files
 *
 * Tab types:
 * - shell: Local PTY shell with kubectl context (Terminal icon)
 * - exec: Container exec terminal via Scout API (SquareTerminal icon)
 * - logs: Container logs stream (ScrollText icon)
 * - yaml: Resource YAML view/edit (FileCode icon)
 *
 * Structure:
 * ┌─────────────────────────────────────────────────────────────┐
 * │ [Shell] [Logs: nginx] [Logs: redis] [×]                [▼] │
 * ├─────────────────────────────────────────────────────────────┤
 * │                                                             │
 * │  Tab content area (placeholder)                             │
 * │                                                             │
 * └─────────────────────────────────────────────────────────────┘
 *
 * Behavior:
 * - Collapsed by default (0px)
 * - Expand on first tab (30vh)
 * - Toggle: Ctrl+J / Cmd+J
 * - Close tab: click × or middle-click
 *
 * Rule 3: This component reads from store, does NOT create subscriptions.
 * Actual content components (LogsContent, ShellContent) handle subscriptions.
 */
<script setup lang="ts">
import { ref, computed, reactive, watch, onUnmounted } from 'vue'
import { storeToRefs } from 'pinia'
import { X, ChevronDown, ChevronUp, Terminal, SquareTerminal, ScrollText, FolderOpen, FileText, FileCode, PanelRight, PanelBottom, Upload } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { useBottomPanelStore, type PanelTabType, type PanelTab } from '@/stores/bottomPanelStore'
import { usePanelKeyboard } from '@/composables/keyboard'
import YamlPanel from '@/features/resources/components/YamlPanel.vue'
import DeployPanel from '@/features/resources/components/DeployPanel.vue'
import LogsPanel from '@/features/resources/components/LogsPanel.vue'
import ShellPanel from '@/features/shell/components/ShellPanel.vue'
import ExecPanel from '@/features/resources/components/ExecPanel.vue'
import PlaceholderPanel from './PlaceholderPanel.vue'
import { panelTabShell, forgetPanelTabShells } from './panelTabShell'

const panelStore = useBottomPanelStore()
const { tabs, activeTabId, activeTab, isExpanded, hasAnyTabs, position, panelHeight, panelWidth } = storeToRefs(panelStore)

// KeepAlive keeps only open tabs: each tab renders through a shell
// named after its id (panelTabShell), so a closed tab is pruned from the cache
// at once and its onUnmounted runs (Monaco, keyboard layers), instead of
// staying mounted until LRU pushes it out.
const liveTabIds = computed(() => tabs.value.map(t => t.id))
watch(liveTabIds, (ids) => forgetPanelTabShells(new Set(ids)))

// Register panel keyboard layer (Ctrl+Tab, Ctrl+W, etc.)
usePanelKeyboard()

/** Map tab type to component (with resourceRef guard) */
function getTabComponent(tab: PanelTab) {
  // Guard: without resourceRef, show the placeholder for logs/yaml/exec
  if ((tab.type === 'logs' || tab.type === 'yaml' || tab.type === 'exec') && !tab.resourceRef) {
    return PlaceholderPanel
  }
  // Guard: shell/deploy without cluster info show the placeholder
  if ((tab.type === 'shell' || tab.type === 'deploy') && !tab.shellClusterId) {
    return PlaceholderPanel
  }
  switch (tab.type) {
    case 'logs': return LogsPanel
    case 'yaml': return YamlPanel
    case 'deploy': return DeployPanel
    case 'shell': return ShellPanel
    case 'exec': return ExecPanel
    default: return PlaceholderPanel
  }
}

/** Map tab to component props based on type */
function getTabProps(tab: PanelTab) {
  switch (tab.type) {
    case 'yaml':
      // YamlPanel: resource, initialMode?, tabId
      return {
        resource: tab.resourceRef,
        initialMode: tab.yamlMode,
        tabId: tab.id,
      }
    case 'logs':
      // LogsPanel: resource, tabId for keyboard layer reactivity
      return { resource: tab.resourceRef, tabId: tab.id }
    case 'shell':
      // ShellPanel: tabId + cluster info for local shell
      return {
        tabId: tab.id,
        clusterId: tab.shellClusterId,
        clusterName: tab.shellClusterName,
        kubeContext: tab.shellKubeContext,
      }
    case 'exec':
      // ExecPanel: tabId + resource for container exec
      return {
        tabId: tab.id,
        resource: tab.resourceRef,
      }
    case 'deploy':
      // DeployPanel: tabId + clusterId for deploy
      return {
        tabId: tab.id,
        clusterId: tab.shellClusterId,
      }
    default:
      // PlaceholderPanel: resource only
      return { resource: tab.resourceRef }
  }
}

// Resize state
const isResizing = ref(false)

// Computed styles for panel size
const panelStyle = computed(() => {
  if (!isExpanded.value) return {}
  if (position.value === 'right') {
    return { width: `${panelWidth.value}vw` }
  }
  return { height: `${panelHeight.value}vh`, maxHeight: `${panelHeight.value}vh` }
})

/** Start resize drag */
function onResizeStart(event: MouseEvent): void {
  event.preventDefault()
  isResizing.value = true
  document.addEventListener('mousemove', onResizeMove)
  document.addEventListener('mouseup', onResizeEnd)
  document.body.style.cursor = position.value === 'right' ? 'ew-resize' : 'ns-resize'
  document.body.style.userSelect = 'none'
}

/** Handle resize drag */
function onResizeMove(event: MouseEvent): void {
  if (!isResizing.value) return

  if (position.value === 'right') {
    // For right position: calculate width from right edge
    const newWidth = ((window.innerWidth - event.clientX) / window.innerWidth) * 100
    panelStore.setPanelWidth(newWidth)
  } else {
    // For bottom position: calculate height from bottom edge
    const newHeight = ((window.innerHeight - event.clientY) / window.innerHeight) * 100
    panelStore.setPanelHeight(newHeight)
  }
}

/** End resize drag */
function onResizeEnd(): void {
  isResizing.value = false
  document.removeEventListener('mousemove', onResizeMove)
  document.removeEventListener('mouseup', onResizeEnd)
  document.body.style.cursor = ''
  document.body.style.userSelect = ''
}

/** Get icon component for tab type */
function getTabIcon(type: PanelTabType) {
  switch (type) {
    case 'shell':
      return Terminal
    case 'exec':
      return SquareTerminal
    case 'logs':
      return ScrollText
    case 'files':
      return FolderOpen
    case 'overview':
      return FileText
    case 'yaml':
      return FileCode
    case 'deploy':
      return Upload
    default:
      return FileText
  }
}

/** Handle tab click */
function onTabClick(tabId: string): void {
  panelStore.setActiveTab(tabId)
}

/** Handle tab close */
function onTabClose(event: Event, tabId: string): void {
  event.stopPropagation()
  panelStore.removeTab(tabId)
}

/** Handle middle-click to close tab */
function onTabMiddleClick(event: MouseEvent, tabId: string): void {
  if (event.button === 1) {
    event.preventDefault()
    panelStore.removeTab(tabId)
  }
}

/** Toggle panel expand/collapse */
function onToggle(): void {
  panelStore.toggle()
}

// ─────────────────────────────────────────────────────────────────────────
// Tab context menu
// ─────────────────────────────────────────────────────────────────────────

const tabContextMenu = reactive({
  visible: false,
  x: 0,
  y: 0,
  tabId: '' as string,
  show(tabId: string, x: number, y: number) {
    this.tabId = tabId
    this.x = x
    this.y = y
    this.visible = true
  },
  hide() {
    this.visible = false
  },
})

function onTabContextMenu(event: MouseEvent, tabId: string): void {
  tabContextMenu.show(tabId, event.clientX, event.clientY)
}

function contextMenuClose(): void {
  panelStore.removeTab(tabContextMenu.tabId)
  tabContextMenu.hide()
}

function contextMenuCloseOthers(): void {
  panelStore.removeOtherTabs(tabContextMenu.tabId)
  tabContextMenu.hide()
}

function contextMenuCloseAll(): void {
  panelStore.removeAllTabs()
  tabContextMenu.hide()
}

function onDocumentClick(): void {
  if (tabContextMenu.visible) tabContextMenu.hide()
}

document.addEventListener('click', onDocumentClick)
onUnmounted(() => document.removeEventListener('click', onDocumentClick))
</script>

<template>
  <!-- Root container: flex-col for header + content, position-based sizing -->
  <div
    v-if="hasAnyTabs"
    class="relative flex flex-col min-h-0 bg-background"
    :class="[
      position === 'right'
        ? 'border-l border-border h-full'
        : 'border-t border-border w-full',
      'overflow-hidden',
      !isExpanded && position === 'right' ? 'w-0' : '',
      !isExpanded && position !== 'right' ? 'h-0' : '',
      isResizing ? '' : 'transition-all duration-200',
    ]"
    :style="panelStyle"
  >
    <!-- Resize handle -->
    <div
      v-if="isExpanded"
      class="absolute z-10 bg-transparent hover:bg-primary/20 active:bg-primary/40 transition-colors"
      :class="position === 'right'
        ? 'left-0 top-0 w-1 h-full cursor-ew-resize -translate-x-1/2'
        : 'left-0 top-0 w-full h-1 cursor-ns-resize -translate-y-1/2'"
      @mousedown="onResizeStart"
    />
    <!-- Header with tabs: min-h-9 allows wrapping -->
    <div class="flex min-h-9 items-start justify-between border-b border-border bg-muted/30 px-2 py-1">
      <!-- Tabs: flex-wrap for multi-row -->
      <div class="flex flex-wrap items-center gap-1 flex-1">
        <div
          v-for="tab in tabs"
          :key="tab.id"
          class="group flex items-center gap-1.5 px-2 py-1 rounded-xs text-xs cursor-pointer transition-colors max-w-[200px]"
          :class="activeTabId === tab.id
            ? 'bg-accent text-foreground'
            : 'text-muted-foreground hover:text-foreground hover:bg-muted'"
          @click="onTabClick(tab.id)"
          @mousedown="onTabMiddleClick($event, tab.id)"
          @contextmenu.prevent="onTabContextMenu($event, tab.id)"
        >
          <component :is="getTabIcon(tab.type)" class="size-3.5 shrink-0" />
          <span class="truncate">{{ tab.label }}</span>
          <button
            class="ml-1 opacity-0 group-hover:opacity-100 hover:text-destructive transition-opacity"
            @click="onTabClose($event, tab.id)"
          >
            <X class="size-3" />
          </button>
        </div>
      </div>

      <!-- Panel controls: shrink-0 to stay top-right -->
      <div class="flex items-center gap-1 shrink-0 ml-2">
        <!-- Dock position toggle -->
        <Button
          variant="ghost"
          size="icon"
          class="size-6"
          :title="position === 'bottom' ? 'Dock to right' : 'Dock to bottom'"
          @click="panelStore.togglePosition()"
        >
          <PanelRight v-if="position === 'bottom'" class="size-4" />
          <PanelBottom v-else class="size-4" />
        </Button>
        <!-- Expand/collapse toggle -->
        <Button
          variant="ghost"
          size="icon"
          class="size-6"
          @click="onToggle"
        >
          <ChevronDown v-if="isExpanded" class="size-4" />
          <ChevronUp v-else class="size-4" />
        </Button>
      </div>
    </div>

    <!-- Content area: KeepAlive caches inactive open tabs, only active renders;
         a closed tab leaves the cache at once (include = open tab ids). -->
    <div v-if="isExpanded" class="flex-1 overflow-auto">
      <KeepAlive :max="10" :include="liveTabIds">
        <component
          v-if="activeTab"
          :is="panelTabShell(activeTab.id)"
          :key="activeTab.id"
          :content="getTabComponent(activeTab)"
          v-bind="getTabProps(activeTab)"
          class="h-full"
        />
      </KeepAlive>
    </div>

    <!-- Tab right-click context menu -->
    <div
      v-if="tabContextMenu.visible"
      class="tab-context-menu"
      :style="{ left: `${tabContextMenu.x}px`, top: `${tabContextMenu.y}px` }"
      @click.stop
    >
      <button class="tab-context-menu-item" @click="contextMenuClose">
        Close
      </button>
      <hr class="tab-context-menu-separator" />
      <button
        class="tab-context-menu-item"
        :disabled="tabs.length <= 1"
        @click="contextMenuCloseOthers"
      >
        Close Others
      </button>
      <button class="tab-context-menu-item" @click="contextMenuCloseAll">
        Close All
      </button>
    </div>
  </div>
</template>

<style scoped>
.tab-context-menu {
  position: fixed;
  z-index: 200;
  min-width: 160px;
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 6px;
  box-shadow: 0 4px 12px rgba(0, 0, 0, 0.15);
  padding: 4px;
}

.tab-context-menu-item {
  display: block;
  width: 100%;
  padding: 6px 10px;
  font-size: 0.8125rem;
  background: transparent;
  border: none;
  border-radius: 4px;
  color: var(--foreground);
  cursor: pointer;
  text-align: left;
}

.tab-context-menu-item:hover:not(:disabled) {
  background: var(--accent);
}

.tab-context-menu-item:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.tab-context-menu-separator {
  border: none;
  border-top: 1px solid var(--border);
  margin: 4px 0;
}
</style>
