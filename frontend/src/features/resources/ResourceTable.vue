<script lang="ts" setup>
/**
 * ResourceTable - Reusable table with actions, selection, and keyboard support
 *
 * Orchestrator SFC: props, emits, composable wiring, selection, keyboard, actions,
 * context menus, expose. Logic is split into composables:
 *   - useResourceTableData.ts      (filtering, sorting, column management)
 *   - useResourceTableDecorators.ts (row/cell decoration, status display)
 *   - useResourceTableLifecycle.ts  (store sync, KeepAlive lifecycle)
 *   - useCreateAccess.ts           (the Create button and its access check)
 *
 * Can be used in:
 * - ResourceView (main list, route-based data)
 * - Detail pages (embedded, props-based data)
 */
import { computed, ref, reactive } from 'vue'
import { useRouter } from 'vue-router'
import { storeToRefs } from 'pinia'
import { Plus, Upload } from 'lucide-vue-next'
import VirtualTable from './components/VirtualTable.vue'
import TablePagination from './components/TablePagination.vue'
import MacroToolbar from './components/MacroToolbar.vue'
import ActionSplitButton from './components/ActionSplitButton.vue'
import { toolbarItems } from './lib/toolbarGroups'
import { useToolbarGroupChoice } from './composables/useToolbarGroupChoice'
import ResourceTableFooter from './components/ResourceTableFooter.vue'
import { useTableSelection } from '@/composables/useTableSelection'
import type { ScopeLimit } from '@/composables/useResourceAccessState'
import { useTableActions } from './composables/useTableActions'
import { useTableKeyboard } from './composables/useTableKeyboard'
import { useResourceActionKeyboard } from './composables/useResourceActionKeyboard'
import { provideTableRowFocus } from './composables/tableRowFocus'
import { useResourceTableData } from './composables/useResourceTableData'
import { useResourceTableDecorators } from './composables/useResourceTableDecorators'
import { useResourceTableLifecycle } from './composables/useResourceTableLifecycle'
import { useTableCopy } from './composables/useTableCopy'
import { useTableCompare } from './composables/useTableCompare'
import { useCreateButton } from './composables/useCreateAccess'
import { CREATE_RESOURCE_DIALOG, type CreateResourceContext } from './createForm/dialogContext'
import { useContextStore } from '@/stores/contextStore'
import { useFilterStore } from '@/stores/filterStore'
import { useLabelFilterStore } from '@/stores/labelFilterStore'
import { useFieldFilterStore } from '@/stores/fieldFilterStore'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { clearDrilldownNavigation } from '@/composables/useDrilldown'
import { useLayoutMetricsStore } from '@/stores/layoutMetricsStore'
import { formatHotkey } from '@/composables/keyboard'
import type { ResourceRow } from '@/services/adapters/types'
import type { ServerColumn } from '@/config/columnTypes'
import { serializeRowRef, type TableState } from '@/stores/tableStateStore'
import { useTableExport } from './composables/useTableExport'

// =============================================================================
// Props
// =============================================================================

const props = withDefaults(defineProps<{
  items: ResourceRow[]
  columns: ServerColumn[]
  clusterId: string
  resourceType: string
  /** Cluster name for footer context chip */
  footerCluster?: string
  /** Namespace name for footer context chip */
  footerNamespace?: string
  /** Label / tooltip of that chip when it shows the readable namespaces */
  footerNamespaceLabel?: string
  footerNamespaceTitle?: string
  /** The hub namespace limit that list stopped at, and whether to name it */
  footerNamespaceLimit?: ScopeLimit
  /** Resource label for footer context chip */
  footerResource?: string
  isClusterScoped?: boolean
  /** Whether component is active (KeepAlive lifecycle) */
  isActive?: boolean
  selectable?: boolean
  showToolbar?: boolean
  showFooter?: boolean
  keyboardShortcuts?: boolean
  enableFiltering?: boolean
  allowedActions?: string[]
  compact?: boolean
  hideColumns?: string[]
  status?: 'loading' | 'streaming' | 'cached' | 'updating'
  /** Connection health state (live/reconnecting/error/stale/needs-auth) */
  connectionHealth?: 'live' | 'reconnecting' | 'error' | 'stale' | 'needs-auth' | 'unreachable' | 'degraded'
  /** "Degraded · <reason>" of a remote cluster, for the footer tooltip */
  degradedSummary?: string
  /** Connection error info for tooltip */
  connectionError?: { code: string; message: string; isRetryable: boolean } | null
  /** Last data update timestamp */
  lastUpdate?: Date | null
  loading?: boolean
  /** Whether drilldown navigation is available for current resource type */
  drilldownAvailable?: boolean
  /** When true: hides Deploy button and skips focusedStore/filterStore writes. */
  embedded?: boolean
}>(), {
  isClusterScoped: false,
  isActive: true, // Default true for non-KeepAlive usage
  selectable: true,
  showToolbar: true,
  showFooter: true,
  keyboardShortcuts: true,
  enableFiltering: true,
  compact: false,
  status: 'loading',
  connectionHealth: 'live',
  loading: false,
  embedded: false,
})

// =============================================================================
// Emits
// =============================================================================

const emit = defineEmits<{
  'open-detail': [id: string]
  'refresh': []
  'drilldown': [row: ResourceRow]
}>()

// =============================================================================
// Router & Stores
// =============================================================================

const router = useRouter()
const contextStore = useContextStore()
const filterStore = useFilterStore()
const labelFilterStore = useLabelFilterStore()
const fieldFilterStore = useFieldFilterStore()
const actionDialogsStore = useActionDialogsStore()
const layoutMetrics = useLayoutMetricsStore()
const { namespace } = storeToRefs(contextStore)
const { text: filterText } = storeToRefs(filterStore)

// =============================================================================
// Data Pipeline (filtering, sorting, columns, pagination)
// =============================================================================

/** Default page size for pagination. 0 = disabled. */
const pageSize = ref(200)

const {
  sortedFilteredItems, paginatedItems,
  visibleColumns, allColumns, showNamespaceColumn,
  sortColumnKey, sortDirection,
  page, totalPages, totalFilteredCount, isPaginated,
  nextPage, prevPage, goToPage, suppressAutoReset,
  handleSortChange, handleColumnReorder,
  columnMenuItems, toggleColumn, resetVisibility,
} = useResourceTableData({
  items: computed(() => props.items),
  columns: computed(() => props.columns),
  resourceType: computed(() => props.resourceType),
  isClusterScoped: computed(() => props.isClusterScoped),
  namespace,
  filterText,
  enableFiltering: computed(() => props.enableFiltering),
  hideColumns: props.hideColumns,
  pageSize,
})

// =============================================================================
// Row/Cell Decorators & Status Display
// =============================================================================

const {
  getRowClass, getCellTitle,
  isStreaming, connectionTooltip, formattedLastUpdate, itemCountText,
} = useResourceTableDecorators({
  resourceType: computed(() => props.resourceType),
  clusterId: computed(() => props.clusterId),
  status: computed(() => props.status),
  connectionHealth: computed(() => props.connectionHealth),
  degradedSummary: computed(() => props.degradedSummary),
  connectionError: computed(() => props.connectionError),
  lastUpdate: computed(() => props.lastUpdate),
  sortedFilteredItems,
  totalItemCount: computed(() => props.items.length),
  columns: visibleColumns,
})

// =============================================================================
// VirtualTable Ref
// =============================================================================

const tableRef = ref<InstanceType<typeof VirtualTable> | null>(null)

// =============================================================================
// Selection
// =============================================================================

const {
  selectedIds,
  selectedCount,
  selectedOnOtherPages,
  focusedUid,
  isKeyboardNav,
  isSelected,
  isFocused,
  handleRowClick,
  handleRowDoubleClick,
  focusRow,
  handleContextMenu,
  selectAll,
  clearSelection,
  toggleRowSelection,
  exitKeyboardNav,
  moveFocus,
  goToFirst,
  goToLast,
  toggleFocusedSelection,
  openFocusedItem,
  getFocusedItem,
  getSelectedItems,
  restoreSelection,
  restoreFocus,
  suppressFocusRecalc,
} = useTableSelection({
  items: paginatedItems, // Page slice: controls selectAll/moveFocus scope
  allItems: sortedFilteredItems, // Full dataset: selection cleanup validates against all items
  getRowKey: (item) => item.uid,
  onOpenDetail: (id) => emit('open-detail', id),
  onContextMenu: (payload) => contextMenuState.show(payload),
  onScrollToIndex: (index, align) => tableRef.value?.scrollToIndex(index, align),
})

// Link cells (name, namespace, node) stop their click before the row: they
// focus the row they leave from through this.
provideTableRowFocus(focusRow)

/** Double-click: drilldown if available, otherwise open detail */
function onRowDblClick(id: string): void {
  if (props.drilldownAvailable) {
    const row = paginatedItems.value.find(r => r.uid === id)
    if (row) {
      emit('drilldown', row)
      return
    }
  }
  handleRowDoubleClick(id)
}

// =============================================================================
// Store Sync & KeepAlive Lifecycle
// =============================================================================

const { keyboardEnabled } = useResourceTableLifecycle({
  isActive: computed(() => props.isActive),
  keyboardShortcuts: computed(() => props.keyboardShortcuts),
  resourceType: computed(() => props.resourceType),
  sortedFilteredItems,
  totalItemCount: computed(() => props.items.length),
  focusedUid,
  embedded: computed(() => props.embedded),  // ← embedded guard
})

// =============================================================================
// Copy
// =============================================================================

const { copyCellValue, copyRowAsJson, copyFocusedOrSelected, csvRowCount, csvTable, copyAsCsv } = useTableCopy({
  columns: visibleColumns,
  items: paginatedItems,
  selectedIds,
  focusedUid,
  showNamespaceColumn,
  // CSV takes every row the filters keep and every column, hidden ones too.
  allColumns,
  allItems: sortedFilteredItems,
  namespaced: computed(() => !props.isClusterScoped),
})

// Compare: two selected rows straight away, one row through "Compare with…".
const { canCompareSelected, compareSelected, compareWith } = useTableCompare({
  clusterId: computed(() => props.clusterId),
  resourceType: computed(() => props.resourceType),
  items: sortedFilteredItems,
  selectedIds,
})

// Export the same rows and columns to a CSV or JSON file.
const { exportRows } = useTableExport({ resourceType: computed(() => props.resourceType), table: csvTable })

/** CSV waits for the table's first full list: a partial file would look complete. */
const csvReady = computed(() => props.status !== 'loading')

// =============================================================================
// Table Keyboard Layer (navigation)
// =============================================================================

useTableKeyboard({
  table: {
    focusedUid,
    moveFocus,
    goToFirst,
    goToLast,
    toggleFocusedSelection,
    openFocusedItem,
    selectAll,
    clearSelection,
    selectedCount,
    scrollHorizontal: (delta) => tableRef.value?.scrollHorizontal(delta),
    nextPage,
    prevPage,
  },
  enabled: keyboardEnabled, // ← computed, reactive
  onDrilldown: () => {
    if (!focusedUid.value) return
    const row = paginatedItems.value.find(r => r.uid === focusedUid.value)
    if (!row) return
    emit('drilldown', row)
  },
  onClearFilter: () => {
    if (!filterStore.hasFilter) return false
    filterStore.clear()
    return true
  },
  // Exit drilldown silently (no confirm dialog) — before advanced filter clearing
  onExitDrilldown: () => {
    const route = router.currentRoute.value
    if (!route.query.drilldownFrom) return false
    clearDrilldownNavigation(router, route)
    return true
  },
  onClearAdvancedFilters: () => {
    const hasAdvanced = labelFilterStore.hasFilters
      || fieldFilterStore.hasFilters
    if (!hasAdvanced) return false

    // Show confirm dialog async, consume ESC immediately
    actionDialogsStore.confirm({
      title: 'Clear all filters?',
      message: 'Label selectors and field selectors will be removed.',
      resourceNames: [],
      confirmLabel: 'Clear All',
    }).then(result => {
      if (result === 'confirm') {
        // Single URL update — removes all advanced filter params at once.
        // afterEach in router/index.ts calls setFromSelector('') on both stores,
        // clearing them automatically. NO separate clearAll() calls needed —
        // they'd each trigger syncToUrl() → router.replace(), causing a race
        // where only the last replace wins and others are cancelled by vue-router.
        const { labelSelector: _l, fieldSelector: _f, ...cleanQuery } = router.currentRoute.value.query
        router.replace({ path: router.currentRoute.value.path, query: cleanQuery })
      }
    })
    return true
  },
  onCopy: () => {
    // Fire-and-forget: copyFocusedOrSelected is async but we return true synchronously
    // to consume the event and prevent browser default Ctrl+C behavior.
    // If clipboard write fails, the user simply sees no paste content — acceptable UX.
    copyFocusedOrSelected()
    return true
  },
})

// =============================================================================
// Actions
// =============================================================================

const {
  availableActions,
  executeToolbarAction,
  hasActionTarget,
} = useTableActions({
  clusterId: computed(() => props.clusterId),
  resourceType: computed(() => props.resourceType),
  getFocusedItem,
  getSelectedItems,
  selectedCount,
  allowedActions: props.allowedActions,
})

// The toolbar groups view / panel pairs into split buttons; the context menu
// keeps every action in a flat list.
const { chosen: chosenGroupActions, choose: chooseGroupAction } = useToolbarGroupChoice()
const toolbarActionItems = computed(() => toolbarItems(availableActions.value, chosenGroupActions.value))

// Resource action keyboard layer
useResourceActionKeyboard({
  clusterId: computed(() => props.clusterId),
  resourceType: computed(() => props.resourceType),
  getFocusedItem,
  getSelectedItems,
  selectedCount,
  enabled: keyboardEnabled, // ← same computed, reactive
})

/**
 * Navigate to deploy manifest view
 */
function openDeploy() {
  router.push(`/c/${encodeURIComponent(props.clusterId)}/deploy`)
}

// Create one object of this table's kind from a form.
const {
  target: createTarget,
  visible: createVisible,
  disabledReason: createDisabledReason,
} = useCreateButton({
  clusterId: computed(() => props.clusterId),
  resourceType: computed(() => props.resourceType),
  namespace,
  active: computed(() => props.isActive),
  embedded: computed(() => props.embedded),
})

function openCreate(): void {
  const target = createTarget.value
  if (!target) return
  const context: CreateResourceContext = { clusterId: props.clusterId, target, namespace: namespace.value }
  void actionDialogsStore.showCustomDialog(CREATE_RESOURCE_DIALOG, context)
}

// =============================================================================
// Context Menu
// =============================================================================

const contextMenuState = reactive({
  visible: false,
  x: 0,
  y: 0,
  ids: [] as string[],
  columnIndex: -1,
  show(payload: { ids: string[]; x: number; y: number; columnIndex: number }) {
    headerMenuState.hide()
    this.ids = payload.ids
    this.columnIndex = payload.columnIndex
    this.x = payload.x
    this.y = payload.y
    this.visible = true
  },
  hide() {
    this.visible = false
  },
})

/**
 * Rows the CSV items take: the selection, else every filtered row (all
 * pages). Counted only while the menu is open, so stream updates with the
 * menu closed cost nothing.
 */
const contextMenuCsvRows = computed(() => (contextMenuState.visible ? csvRowCount() : 0))

/** Copy the value of the right-clicked cell */
function onCopyCellValue(): void {
  if (contextMenuState.ids.length === 0) return
  // Adjust columnIndex: subtract 1 for checkbox column (always present, selectable defaults to true)
  const colIdx = contextMenuState.columnIndex - 1
  if (colIdx < 0) return
  copyCellValue(contextMenuState.ids[0], colIdx)
}

/** Copy row(s) as JSON — selected rows if any, otherwise the right-clicked row */
function onCopyRowJson(): void {
  if (selectedIds.value.size > 0) {
    copyFocusedOrSelected()
  } else {
    if (contextMenuState.ids.length === 0) return
    copyRowAsJson(contextMenuState.ids[0])
  }
}

const headerMenuState = reactive({
  visible: false,
  x: 0,
  y: 0,
  show(payload: { x: number; y: number }) {
    contextMenuState.hide()
    this.x = payload.x
    this.y = payload.y
    this.visible = true
  },
  hide() {
    this.visible = false
  },
})

function handleHeaderContextMenu(payload: { x: number; y: number }) {
  headerMenuState.show(payload)
}

// Close context menus on click outside
function handleDocumentClick() {
  if (contextMenuState.visible) {
    contextMenuState.hide()
  }
  if (headerMenuState.visible) {
    headerMenuState.hide()
  }
}

// =============================================================================
// Expose
// =============================================================================

/**
 * Get current table state for saving.
 * Uses ResourceTable's own state (not VirtualTable internal refs).
 */
function getTableState(): TableState {
  const items = sortedFilteredItems.value

  // Get focused item namespace-qualified key via uid
  let focusedKey: string | null = null
  if (focusedUid.value) {
    const item = items.find(i => i.uid === focusedUid.value)
    if (item) {
      focusedKey = serializeRowRef(item.namespace, item.name)
    }
  }

  // Get selected item namespace-qualified keys
  const selectedKeys: string[] = []
  for (const item of items) {
    if (selectedIds.value.has(item.uid)) {
      selectedKeys.push(serializeRowRef(item.namespace, item.name))
    }
  }

  // Get scroll position from VirtualTable
  const scrollTop = tableRef.value?.getScrollTop?.() ?? 0

  return {
    focusedKey,
    selectedKeys,
    scrollTop,
    sortColumnKey: sortColumnKey.value,
    sortDirection: sortDirection.value,
    page: page.value,
    pageSize: pageSize.value,
  }
}

defineExpose({
  getTableState,
  /**
   * Restore table state including selection and focus.
   * Selection is restored via useTableSelection (not VirtualTable internal refs).
   */
  restoreTableState: (state: TableState) => {
    // Suppress auto-reset watcher: restoring sort/filter/pageSize would
    // trigger the watcher that zeros page.value. We restore page last
    // and re-enable the watcher afterwards.
    suppressAutoReset(true)

    // Restore sorting first (triggers sortedFilteredItems recompute)
    sortColumnKey.value = state.sortColumnKey
    sortDirection.value = state.sortDirection

    // Restore pagination
    if (state.pageSize !== undefined) pageSize.value = state.pageSize
    if (state.page !== undefined) page.value = state.page

    suppressAutoReset(false)

    // Restore selection and focus via useTableSelection (namespace-qualified keys)
    restoreSelection(state.selectedKeys, (item) => serializeRowRef(item.namespace, item.name))
    restoreFocus(state.focusedKey, (item) => serializeRowRef(item.namespace, item.name))

    // Restore scroll via VirtualTable
    tableRef.value?.restoreTableState(state)
  },
  getFocusedItem,
  getSelectedItems,
  selectedCount,
  suppressFocusRecalc,
})
</script>

<template>
  <div
    class="resource-table"
    :class="{ 'resource-table--compact': compact }"
    @click="handleDocumentClick"
    @dragstart="headerMenuState.hide()"
  >
    <!-- Toolbar (action buttons + deploy) -->
    <div v-if="showToolbar" class="resource-table__toolbar">
      <!-- Resource actions; a group (view / panel) is one split button -->
      <template v-for="item in toolbarActionItems" :key="item.kind === 'group' ? `group:${item.group}` : item.action.id">
        <ActionSplitButton
          v-if="item.kind === 'group'"
          :actions="item.actions"
          :active="item.active"
          :disabled="!hasActionTarget"
          @run="executeToolbarAction"
          @choose="id => chooseGroupAction(item.group, id)"
        />
        <button
          v-else
          class="action-btn"
          :disabled="!hasActionTarget"
          :title="`${item.action.label} (${formatHotkey(item.action)})`"
          @click="executeToolbarAction(item.action)"
        >
          <span class="action-label">{{ item.action.label }}</span>
          <span class="action-hotkey">{{ formatHotkey(item.action) }}</span>
        </button>
      </template>

      <!-- Spacer -->
      <div class="toolbar-spacer" />

      <!-- Create button — left of the macros; kinds discovery serves with "create"; not in embedded tables -->
      <button
        v-if="createVisible && createTarget"
        class="action-btn"
        :disabled="createDisabledReason !== ''"
        :title="createDisabledReason || `Create ${createTarget.kind} from a form`"
        @click="openCreate"
      >
        <Plus class="action-icon" />
        <span class="action-label">Create {{ createTarget.kind }}</span>
      </button>

      <!-- Macro buttons — hidden for embedded tables (irrelevant resource-level macros) -->
      <MacroToolbar
        v-if="!embedded"
        :cluster-id="clusterId"
        :resource-type="resourceType"
        :get-focused-item="getFocusedItem"
      />

      <!-- Deploy button (global action) — hidden for embedded tables -->
      <button
        v-if="!embedded"
        class="action-btn action-btn--primary"
        title="Deploy YAML manifest (Ctrl+Shift+N)"
        @click="openDeploy"
      >
        <Upload class="action-icon" />
        <span class="action-label">Deploy</span>
        <span class="action-hotkey">Ctrl+Shift+N</span>
      </button>
    </div>

    <!-- Table -->
    <VirtualTable
      ref="tableRef"
      :items="paginatedItems"
      :columns="visibleColumns"
      :selected-ids="selectedIds"
      :focused-uid="focusedUid"
      :is-keyboard-nav="isKeyboardNav"
      :show-namespace-column="showNamespaceColumn"
      :sort-column-key="sortColumnKey"
      :sort-direction="sortDirection"
      :selectable="selectable"
      :loading="loading"
      :cluster-id="clusterId"
      :resource-type="resourceType"
      :is-cluster-scoped="isClusterScoped"
      :is-selected="isSelected"
      :is-focused="isFocused"
      :get-row-class="getRowClass"
      :get-cell-title="getCellTitle"
      :scroll-padding-end="layoutMetrics.bottomOverlayHeight"
      @row-click="handleRowClick"
      @row-dblclick="onRowDblClick"
      @context-menu="handleContextMenu"
      @toggle-selection="toggleRowSelection"
      @exit-keyboard-nav="exitKeyboardNav"
      @select-all="selectAll"
      @clear-selection="clearSelection"
      @sort-change="handleSortChange"
      @column-reorder="handleColumnReorder"
      @header-context-menu="handleHeaderContextMenu"
    />

    <!-- Pagination -->
    <TablePagination
      v-if="isPaginated"
      :page="page"
      :total-pages="totalPages"
      :page-size="pageSize"
      :total-filtered-count="totalFilteredCount"
      @update:page="goToPage"
      @update:page-size="(s: number) => pageSize = s"
    />

    <!-- Empty state -->
    <div v-if="!loading && sortedFilteredItems.length === 0" class="empty-state">
      <slot name="empty">
        <p>No {{ resourceType }} found</p>
      </slot>
    </div>

    <!-- Footer / Status Bar -->
    <ResourceTableFooter
      v-if="showFooter"
      :item-count-text="itemCountText"
      :selected-count="embedded ? 0 : selectedCount"
      :selected-on-other-pages="embedded ? 0 : selectedOnOtherPages"
      :footer-cluster="footerCluster"
      :footer-namespace="footerNamespace"
      :footer-namespace-label="footerNamespaceLabel"
      :footer-namespace-title="footerNamespaceTitle"
      :footer-namespace-limit="footerNamespaceLimit"
      :footer-resource="footerResource"
      :is-streaming="isStreaming"
      :connection-health="connectionHealth"
      :connection-tooltip="connectionTooltip"
      :formatted-last-update="formattedLastUpdate"
      :loading="loading"
      @refresh="emit('refresh')"
    />

    <!-- Context Menu -->
    <div
      v-if="contextMenuState.visible"
      class="context-menu"
      :style="{ left: `${contextMenuState.x}px`, top: `${contextMenuState.y}px` }"
    >
      <button
        class="context-menu-item"
        @click="onCopyCellValue(); contextMenuState.hide()"
      >
        Copy cell value
      </button>
      <button
        class="context-menu-item"
        @click="onCopyRowJson(); contextMenuState.hide()"
      >
        Copy row(s) as JSON
      </button>
      <button
        class="context-menu-item"
        data-testid="table-copy-csv"
        :disabled="!csvReady"
        :title="csvReady ? undefined : 'The list is still loading'"
        @click="copyAsCsv(); contextMenuState.hide()"
      >
        Copy {{ contextMenuCsvRows }} row(s) as CSV
      </button>
      <button
        class="context-menu-item"
        data-testid="table-export-csv"
        :disabled="!csvReady"
        :title="csvReady ? undefined : 'The list is still loading'"
        @click="exportRows('csv'); contextMenuState.hide()"
      >
        Export {{ contextMenuCsvRows }} row(s) to CSV
      </button>
      <button
        class="context-menu-item"
        data-testid="table-export-json"
        :disabled="!csvReady"
        :title="csvReady ? undefined : 'The list is still loading'"
        @click="exportRows('json'); contextMenuState.hide()"
      >
        Export {{ contextMenuCsvRows }} row(s) to JSON
      </button>
      <!-- The menu acts on the rows it was opened for (the selection only when the
           right-clicked row is part of it): two rows compare, one asks for the other. -->
      <button
        v-if="canCompareSelected && contextMenuState.ids.length === 2"
        class="context-menu-item"
        data-testid="table-compare-selected"
        @click="compareSelected(); contextMenuState.hide()"
      >
        Compare the 2 selected
      </button>
      <button
        v-else-if="contextMenuState.ids.length === 1"
        class="context-menu-item"
        data-testid="table-compare-with"
        @click="compareWith(contextMenuState.ids[0]); contextMenuState.hide()"
      >
        Compare with…
      </button>
      <!-- Actions separator -->
      <div v-if="availableActions.length > 0" class="column-menu-separator" />
      <button
        v-for="action in availableActions"
        :key="action.id"
        class="context-menu-item flex items-center gap-2"
        @click="executeToolbarAction(action); contextMenuState.hide()"
      >
        <span class="grow">{{ action.label }}</span>
        <span class="hotkey">{{ formatHotkey(action) }}</span>
      </button>
    </div>

    <!-- Column Visibility Menu -->
    <div
      v-if="headerMenuState.visible"
      class="context-menu column-visibility-menu"
      :style="{ left: `${headerMenuState.x}px`, top: `${headerMenuState.y}px` }"
      @click.stop
    >
      <div class="column-menu-header">Columns</div>
      <label
        v-for="item in columnMenuItems"
        :key="item.key"
        class="context-menu-item column-toggle"
      >
        <input
          type="checkbox"
          :checked="item.visible"
          @change="toggleColumn(item.key)"
        />
        {{ item.header }}
      </label>
      <div class="column-menu-separator" />
      <button
        class="context-menu-item"
        @click="resetVisibility(); headerMenuState.hide()"
      >
        Show All
      </button>
    </div>
  </div>
</template>

<style scoped>
.resource-table {
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.resource-table--compact {
  --table-row-height: 28px;
}

.resource-table__toolbar {
  display: flex;
  gap: 4px;
  flex-wrap: wrap;
  align-items: stretch;
  padding: 8px 12px;
  border-bottom: 1px solid var(--border);
  background: var(--card);
  flex-shrink: 0;
}

.toolbar-spacer {
  flex: 1;
  min-width: 16px;
}

.action-btn {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-width: 56px;
  padding: 4px 8px;
  background: var(--muted);
  border: 1px solid var(--border);
  border-radius: 4px;
  color: var(--foreground);
  cursor: pointer;
  transition: all 0.15s ease;
}

.action-btn:hover:not(:disabled) {
  background: var(--accent);
}

.action-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.action-label {
  font-size: 0.7rem;
  font-weight: 500;
  line-height: 1.2;
}

.action-hotkey {
  font-size: 0.6rem;
  color: var(--muted-foreground);
  opacity: 0.8;
  line-height: 1.2;
}

.action-icon {
  width: 14px;
  height: 14px;
}

.action-btn--primary {
  background: var(--primary);
  color: var(--primary-foreground);
  border-color: var(--primary);
}

.action-btn--primary:hover {
  background: var(--primary);
  opacity: 0.9;
}

.action-btn--primary .action-hotkey {
  color: var(--primary-foreground);
  opacity: 0.7;
}

.empty-state {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--muted-foreground);
}

.context-menu {
  position: fixed;
  z-index: 100;
  min-width: 160px;
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 6px;
  box-shadow: 0 4px 12px rgba(0, 0, 0, 0.15);
  padding: 4px;
}

.context-menu-item {
  display: flex;
  justify-content: space-between;
  align-items: center;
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

.context-menu-item:hover {
  background: var(--accent);
}

.context-menu-item .hotkey {
  font-size: 0.7rem;
  color: var(--muted-foreground);
  margin-left: 12px;
}

.column-menu-header {
  padding: 4px 10px;
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--muted-foreground);
  text-transform: uppercase;
  letter-spacing: 0.05em;
}

.column-toggle {
  gap: 8px;
  cursor: pointer;
}

.column-toggle input[type="checkbox"] {
  accent-color: var(--primary);
}

.column-menu-separator {
  height: 1px;
  margin: 4px 0;
  background: var(--border);
}
</style>
