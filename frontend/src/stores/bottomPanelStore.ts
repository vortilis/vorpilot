/**
 * BottomPanelStore - State management for collapsible bottom panel
 *
 * Manages tabs (shell, logs, files, exec) and panel expand/collapse state.
 * VS Code-style panel behavior: auto-expand on first tab, collapse when empty.
 *
 * Tab types:
 * - shell: Local PTY shell with kubectl context (Desktop only)
 * - exec: Container exec terminal via Scout Session API (Desktop + Web)
 * - logs: Container logs stream
 * - files: Container file browser
 * - overview: Resource quick overview
 * - yaml: Resource YAML view/edit
 *
 * NOTE: shell vs exec are different:
 * - shell: Local PTY via shellSessionStore (for kubectl commands)
 * - exec: Container exec via execSessionStore (for debugging inside container)
 *
 * Integration:
 * - Tabs reference resources via resourceRef
 * - Logs/shell use clusterCache slots (Rule 4)
 * - Toggle via Ctrl+J / Cmd+J
 */
import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { useShellSessionStore } from './shellSessionStore'
import { useExecSessionStore } from './execSessionStore'
import { useXtermStore } from './xtermStore'
import { useXtermLogsStore } from './xtermLogsStore'

/** Tab type in bottom panel */
export type PanelTabType = 'shell' | 'logs' | 'files' | 'overview' | 'yaml' | 'exec' | 'deploy'

/** Panel dock position */
export type PanelPosition = 'bottom' | 'right'

/** Resource reference for tab content */
export interface ResourceRef {
  clusterId: string
  namespace: string
  name: string
  kind: string
  /** For logs: container name */
  container?: string
  /** For scale: current desired replicas (parsed from "ready" cell) */
  replicas?: number
}

/**
 * Per-tab filter/UI state persisted across collapse/expand cycles.
 * All fields optional -- panels only set the fields they own.
 * Keyed by tabId in tabFilters Map.
 */
export interface PanelTabFilters {
  // LogsPanel filters (API-level, cause re-subscribe)
  containerFilter?: string
  podFilter?: string
  timeRange?: number
  bufferLimit?: number

  // LogsPanel UI state
  logFilter?: string
  logFilterRegex?: boolean
  wrapLines?: boolean

  // ExecPanel selections (pre-connect only)
  selectedShell?: string
  selectedContainer?: string
}

/** Panel tab definition */
export interface PanelTab {
  id: string
  type: PanelTabType
  label: string
  icon: string
  /** Resource this tab is connected to */
  resourceRef?: ResourceRef
  /** Timestamp for ordering */
  createdAt: number
  /** YAML tab: edit or view mode */
  yamlMode?: 'view' | 'edit'
  /** YAML tab: has unsaved changes (for * indicator) */
  hasUnsavedChanges?: boolean

  // Local shell tab fields (cluster shell, not pod exec)
  /** Cluster ID for shell tab */
  shellClusterId?: string
  /** Cluster display name for shell tab */
  shellClusterName?: string
  /** Kubeconfig context name for shell tab */
  shellKubeContext?: string
}

/** Generate unique ID for tab */
function generateTabId(): string {
  return `tab-${Date.now()}-${Math.random().toString(36).substr(2, 9)}`
}

/**
 * Clean up session and terminal resources for a single tab.
 * Does NOT mutate the tabs array — callers handle that.
 */
function _cleanupTab(tab: PanelTab): void {
  if (tab.type === 'shell') {
    const shellStore = useShellSessionStore()
    const xtermStore = useXtermStore()
    shellStore.destroySession(tab.id)
    xtermStore.destroy(tab.id)
  }
  if (tab.type === 'exec') {
    const execStore = useExecSessionStore()
    const xtermStore = useXtermStore()
    execStore.destroySession(tab.id)
    xtermStore.destroy(tab.id)
  }
  if (tab.type === 'logs') {
    // Without this the read-only Terminal instance stays in xtermLogsStore.Map
    // for the lifetime of the SPA -- each new pod logs tab leaks one Terminal
    // + WebGL context + ResizeObserver + 5000-line scrollback, and any active
    // search-addon decorations on the cached instance leak into a future re-
    // open of the same tab key. Per the architecture comment in
    // xtermLogsStore.ts, destroy() belongs in tab teardown.
    const xtermLogsStore = useXtermLogsStore()
    xtermLogsStore.destroy(tab.id)
  }
}

export const useBottomPanelStore = defineStore('bottomPanel', () => {
  // State
  const tabs = ref<PanelTab[]>([])
  const activeTabId = ref<string | null>(null)
  const isExpanded = ref(false)
  const position = ref<PanelPosition>('bottom')
  const panelHeight = ref(30) // vh units for bottom position
  const panelWidth = ref(30) // vw units for right position

  /** Per-tab filter state, survives collapse/expand cycles */
  const tabFilters = ref<Map<string, PanelTabFilters>>(new Map())

  /**
   * Get filter state for a tab. Returns undefined if no state saved yet.
   */
  function getTabFilters(tabId: string): PanelTabFilters | undefined {
    return tabFilters.value.get(tabId)
  }

  /**
   * Merge partial filter updates for a tab.
   * Creates entry if it doesn't exist yet.
   */
  function updateTabFilters(tabId: string, partial: Partial<PanelTabFilters>): void {
    const existing = tabFilters.value.get(tabId) ?? {}
    tabFilters.value.set(tabId, { ...existing, ...partial })
  }

  // Computed
  const activeTab = computed(() =>
    activeTabId.value
      ? tabs.value.find((t) => t.id === activeTabId.value) ?? null
      : null
  )

  const hasAnyTabs = computed(() => tabs.value.length > 0)

  /**
   * Add a new tab to the panel
   *
   * Auto-expands panel and activates the new tab. Every `open*Tab` method
   * funnels here for new-tab creation.
   */
  function addTab(tab: Omit<PanelTab, 'id' | 'createdAt'>): string {
    const id = generateTabId()
    const newTab: PanelTab = {
      ...tab,
      id,
      createdAt: Date.now(),
    }

    tabs.value.push(newTab)
    activeTabId.value = id
    isExpanded.value = true

    console.log(`[BottomPanelStore] Tab added: ${tab.label} (${tab.type})`)
    return id
  }

  /**
   * Remove a tab by ID
   *
   * Activates adjacent tab or collapses panel if empty.
   * For shell tabs: destroys PTY session.
   */
  function removeTab(id: string): void {
    const index = tabs.value.findIndex((t) => t.id === id)
    if (index === -1) return

    const removedTab = tabs.value[index]

    _cleanupTab(removedTab)
    tabFilters.value.delete(removedTab.id)

    tabs.value = tabs.value.filter((t) => t.id !== id)

    // Update active tab if removing current
    if (activeTabId.value === id) {
      // Try to activate adjacent tab
      activeTabId.value =
        tabs.value[index - 1]?.id ?? tabs.value[0]?.id ?? null
    }

    // Auto-collapse when empty
    if (tabs.value.length === 0) {
      isExpanded.value = false
    }

    console.log(`[BottomPanelStore] Tab removed: ${removedTab.label}`)
  }

  /**
   * Set active tab
   */
  function setActiveTab(id: string): void {
    if (tabs.value.some((t) => t.id === id)) {
      activeTabId.value = id
    }
  }

  /**
   * Toggle panel expand/collapse
   *
   * Only works if there are tabs to show.
   */
  function toggle(): void {
    if (tabs.value.length > 0) {
      isExpanded.value = !isExpanded.value
      console.log(`[BottomPanelStore] Panel ${isExpanded.value ? 'expanded' : 'collapsed'}`)
    }
  }

  /**
   * Expand panel (no-op if already expanded or no tabs)
   */
  function expand(): void {
    if (tabs.value.length > 0 && !isExpanded.value) {
      isExpanded.value = true
    }
  }

  /**
   * Collapse panel
   */
  function collapse(): void {
    isExpanded.value = false
  }

  /**
   * Toggle panel position between bottom and right
   * Uses collapse/expand cycle to force clean terminal recreation
   */
  function togglePosition(): void {
    const wasExpanded = isExpanded.value

    // Collapse first to destroy terminal components
    isExpanded.value = false

    // Change position
    position.value = position.value === 'bottom' ? 'right' : 'bottom'
    console.log(`[BottomPanelStore] Panel position: ${position.value}`)

    // Re-expand after DOM updates (nextTick equivalent)
    if (wasExpanded) {
      requestAnimationFrame(() => {
        requestAnimationFrame(() => {
          isExpanded.value = true
        })
      })
    }
  }

  /**
   * Set panel height (for bottom position)
   * @param height Height in vh units (10-80)
   */
  function setPanelHeight(height: number): void {
    panelHeight.value = Math.max(10, Math.min(80, height))
  }

  /**
   * Set panel width (for right position)
   * @param width Width in vw units (10-80)
   */
  function setPanelWidth(width: number): void {
    panelWidth.value = Math.max(10, Math.min(80, width))
  }

  /**
   * Find existing tab by resource reference
   *
   * Used to activate existing tab instead of creating duplicate.
   */
  function findTabByResource(
    type: PanelTabType,
    resourceRef: ResourceRef
  ): PanelTab | undefined {
    return tabs.value.find(
      (t) =>
        t.type === type &&
        t.resourceRef?.clusterId === resourceRef.clusterId &&
        t.resourceRef?.namespace === resourceRef.namespace &&
        t.resourceRef?.name === resourceRef.name &&
        t.resourceRef?.container === resourceRef.container
    )
  }

  /** Add or activate logs tab for a pod */
  function openLogsTab(resourceRef: ResourceRef): string {
    // Check if tab already exists
    const existing = findTabByResource('logs', resourceRef)
    if (existing) {
      setActiveTab(existing.id)
      expand()
      return existing.id
    }

    // Create new tab
    const containerSuffix = resourceRef.container ? `:${resourceRef.container}` : ''
    return addTab({
      type: 'logs',
      label: `Logs: ${resourceRef.name}${containerSuffix}`,
      icon: 'ScrollText',
      resourceRef,
    })
  }

  /** Add or activate shell tab for a pod */
  function openShellTab(resourceRef: ResourceRef): string {
    // Check if tab already exists
    const existing = findTabByResource('shell', resourceRef)
    if (existing) {
      setActiveTab(existing.id)
      expand()
      return existing.id
    }

    // Create new tab
    return addTab({
      type: 'shell',
      label: `Shell: ${resourceRef.name}`,
      icon: 'Terminal',
      resourceRef,
    })
  }

  /** Add or activate YAML tab for a resource */
  function openYamlTab(resourceRef: ResourceRef, mode: 'view' | 'edit' = 'view'): string {
    // Check if tab already exists
    const existing = findTabByResource('yaml', resourceRef)
    if (existing) {
      // Update mode if different
      if (existing.yamlMode !== mode) {
        const index = tabs.value.findIndex((t) => t.id === existing.id)
        if (index !== -1) {
          tabs.value[index].yamlMode = mode
          const prefix = mode === 'edit' ? 'Edit' : 'YAML'
          tabs.value[index].label = `${prefix}: ${resourceRef.name}`
        }
      }
      setActiveTab(existing.id)
      expand()
      return existing.id
    }

    // Create new tab
    const prefix = mode === 'edit' ? 'Edit' : 'YAML'
    return addTab({
      type: 'yaml',
      label: `${prefix}: ${resourceRef.name}`,
      icon: 'FileCode',
      resourceRef,
      yamlMode: mode,
      hasUnsavedChanges: false,
    })
  }

  /**
   * Add or activate deploy tab for creating new manifests.
   * Uses shellClusterId to store cluster context (no resourceRef needed).
   */
  function openDeployTab(clusterId: string): string {
    // Check if deploy tab already exists for this cluster
    const existing = tabs.value.find(
      (t) => t.type === 'deploy' && t.shellClusterId === clusterId
    )
    if (existing) {
      setActiveTab(existing.id)
      expand()
      return existing.id
    }

    // Create new tab
    return addTab({
      type: 'deploy',
      label: 'Deploy',
      icon: 'Upload',
      shellClusterId: clusterId,
      hasUnsavedChanges: false,
    })
  }

  /**
   * Open exec tab for container exec.
   *
   * Note: No deduplication - multiple exec tabs to same container allowed.
   * User may want multiple sessions.
   *
   * Uses execSessionStore (NOT shellSessionStore).
   */
  function openExecTab(resourceRef: ResourceRef): string {
    // Always create new exec tab (user may want multiple sessions)
    const containerSuffix = resourceRef.container ? `:${resourceRef.container}` : ''
    return addTab({
      type: 'exec',
      label: `Exec: ${resourceRef.name}${containerSuffix}`,
      icon: 'SquareTerminal', // Different from shell Terminal
      resourceRef,
    })
  }

  /**
   * Open local shell tab for a cluster
   *
   * Note: Multiple shell tabs allowed for same cluster (no dedup)
   * This is for local PTY shell, not kubectl exec.
   */
  function openClusterShell(clusterId: string, clusterName: string, kubeContext: string): string {
    // No dedup - allow multiple shells for same cluster
    return addTab({
      type: 'shell',
      label: `Shell: ${clusterName}`,
      icon: 'Terminal',
      shellClusterId: clusterId,
      shellClusterName: clusterName,
      shellKubeContext: kubeContext,
    })
  }

  /**
   * Update tab state (for YAML mode and unsaved changes indicator)
   */
  function updateTabState(tabId: string, state: Partial<Pick<PanelTab, 'hasUnsavedChanges' | 'yamlMode'>>): void {
    const tab = tabs.value.find((t) => t.id === tabId)
    if (tab) {
      Object.assign(tab, state)
    }
  }

  /**
   * Update tab label
   */
  function updateTabLabel(tabId: string, label: string): void {
    const tab = tabs.value.find((t) => t.id === tabId)
    if (tab) {
      tab.label = label
    }
  }

  /**
   * Switch to next tab (wrap around)
   */
  function nextTab(): void {
    if (tabs.value.length <= 1) return

    const currentIndex = tabs.value.findIndex((t) => t.id === activeTabId.value)
    const nextIndex = (currentIndex + 1) % tabs.value.length
    activeTabId.value = tabs.value[nextIndex].id
  }

  /**
   * Switch to previous tab (wrap around)
   */
  function prevTab(): void {
    if (tabs.value.length <= 1) return

    const currentIndex = tabs.value.findIndex((t) => t.id === activeTabId.value)
    const prevIndex = (currentIndex - 1 + tabs.value.length) % tabs.value.length
    activeTabId.value = tabs.value[prevIndex].id
  }

  /**
   * Close active tab
   */
  function closeActiveTab(): void {
    if (activeTabId.value) {
      removeTab(activeTabId.value)
    }
  }

  /**
   * Clear all tabs
   */
  function clearAll(): void {
    // Cleanup all shell and exec sessions and terminals
    for (const tab of tabs.value) {
      _cleanupTab(tab)
      tabFilters.value.delete(tab.id)
    }

    tabs.value = []
    activeTabId.value = null
    isExpanded.value = false
    console.log('[BottomPanelStore] All tabs cleared')
  }

  /**
   * Close all tabs and collapse panel.
   * Called by "Close All" context menu action.
   * Delegates to clearAll() to avoid duplication.
   */
  function removeAllTabs(): void {
    clearAll()
  }

  /**
   * Close every tab bound to a cluster that left the catalog: pod tabs
   * by `resourceRef.clusterId`, cluster shell and deploy tabs by
   * `shellClusterId`. Each goes through removeTab, so exec and shell sessions
   * end and terminals are destroyed exactly as on a manual close.
   */
  function removeTabsForCluster(clusterId: string): void {
    const ids = tabs.value
      .filter((t) => t.resourceRef?.clusterId === clusterId || t.shellClusterId === clusterId)
      .map((t) => t.id)
    for (const id of ids) removeTab(id)
  }

  /**
   * Close all tabs except the tab with the given ID.
   * Called by "Close Others" context menu action.
   *
   * @param keepId - ID of the tab to keep open
   */
  function removeOtherTabs(keepId: string): void {
    const keepTab = tabs.value.find((t) => t.id === keepId)
    if (!keepTab) return

    for (const tab of tabs.value) {
      if (tab.id !== keepId) {
        _cleanupTab(tab)
        tabFilters.value.delete(tab.id)
      }
    }

    tabs.value = [keepTab]
    activeTabId.value = keepId
  }

  return {
    // State
    tabs,
    activeTabId,
    isExpanded,
    position,
    panelHeight,
    panelWidth,

    // Computed
    activeTab,
    hasAnyTabs,


    // Actions
    addTab,
    removeTab,
    setActiveTab,
    toggle,
    expand,
    collapse,
    togglePosition,
    setPanelHeight,
    setPanelWidth,
    nextTab,
    prevTab,
    closeActiveTab,
    findTabByResource,
    openLogsTab,
    openShellTab,
    openYamlTab,
    openDeployTab,
    openExecTab,
    openClusterShell,
    updateTabState,
    updateTabLabel,
    clearAll,
    removeAllTabs,
    removeOtherTabs,
    removeTabsForCluster,
    getTabFilters,
    updateTabFilters,
  }
})
