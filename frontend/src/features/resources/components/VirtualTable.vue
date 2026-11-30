<script lang="ts" setup>
/**
 * VirtualTable — Virtual scrolling table for Kubernetes resources.
 *
 * Orchestrator SFC: props, emits, virtual scroll setup, state sync, expose.
 * Template and styles live here; logic is split into composables:
 *   - useVirtualTableLayout.ts  (columns, cell values, dimensions, checkbox)
 *   - useColumnInteractions.ts  (resize, drag & drop, lifecycle cleanup)
 *   - useVirtualTableScroll.ts  (scroll sync, KeepAlive, event proxies)
 *
 * Delegated to parent (via props/emits):
 * - Sorting (receives pre-sorted items, emits sort-change)
 * - Selection state (selectedIds, focusedUid)
 * - Filtering (receives pre-filtered items)
 * - Keyboard layer registration
 * - Context menu state
 */
import { computed, ref, watch, triggerRef } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'
import type { ResourceRow } from '@/services/adapters/types'
import { useVirtualTable } from '@/composables/useVirtualTable'
import { serializeRowRef } from '@/stores/tableStateStore'
import { useDensityStore } from '@/stores/densityStore'
import CellRenderer from './CellRenderer.vue'
import { Check, Minus } from 'lucide-vue-next'
import { useVirtualTableLayout } from './useVirtualTableLayout'
import { useColumnInteractions } from './useColumnInteractions'
import { useVirtualTableScroll } from './useVirtualTableScroll'

// =============================================================================
// CSS Variable Helpers
// =============================================================================

function getCssVarPx(name: string, fallback: number): number {
  const value = getComputedStyle(document.documentElement).getPropertyValue(name)
  return parseInt(value, 10) || fallback
}

const densityStore = useDensityStore()
const tableRowHeight = ref(getCssVarPx('--table-row-height', 32))

watch(
  () => densityStore.densityVersion,
  () => {
    requestAnimationFrame(() => {
      tableRowHeight.value = getCssVarPx('--table-row-height', 32)
    })
  }
)

// =============================================================================
// Props
// =============================================================================

const props = withDefaults(
  defineProps<{
    items: ResourceRow[]
    columns: ServerColumn[]
    selectedIds: Set<string>
    focusedUid: string | null
    isKeyboardNav: boolean
    /** Show namespace column (computed by parent based on context) */
    showNamespaceColumn?: boolean
    /** Current sort column key (null = no sort) */
    sortColumnKey: string | null
    /** Current sort direction */
    sortDirection: 'asc' | 'desc'
    selectable?: boolean
    loading?: boolean
    resourceType?: string
    clusterId?: string
    isClusterScoped?: boolean
    isSelected: (id: string) => boolean
    isFocused: (uid: string) => boolean
    /**
     * Optional: CSS class for row based on resource state (e.g., 'pf-active' for port-forward)
     */
    getRowClass?: (row: ResourceRow) => string | undefined
    /**
     * Optional: Title/tooltip for specific cell (e.g., port-forward info)
     */
    getCellTitle?: (row: ResourceRow, columnKey: string) => string | undefined
    /** Scroll padding at the end (bottom) for overlay elements like QuickInfoBar */
    scrollPaddingEnd?: number
  }>(),
  {
    showNamespaceColumn: false,
    selectable: true,
    loading: false,
    resourceType: 'resources',
    clusterId: '',
    isClusterScoped: false,
    scrollPaddingEnd: 0,
  }
)

// =============================================================================
// Emits
// =============================================================================

const emit = defineEmits<{
  'row-click': [id: string, event: MouseEvent]
  'row-dblclick': [id: string]
  'context-menu': [id: string, event: MouseEvent, columnIndex: number]
  'toggle-selection': [id: string]
  'exit-keyboard-nav': []
  'select-all': []
  'clear-selection': []
  /** Emitted when user clicks a sortable column header */
  'sort-change': [columnKey: string]
  /** Emitted when user reorders columns via drag&drop */
  'column-reorder': [keys: string[]]
  /** Emitted when user right-clicks on the table header */
  'header-context-menu': [payload: { x: number; y: number }]
}>()

// =============================================================================
// Virtual Table
// =============================================================================

// Items are already sorted by parent - we just render them.
// No sorting logic here, just virtual scrolling.
const {
  scrollRef,
  virtualRows,
  totalSize,
  getRowStyle,
  getTableState,
  restoreTableState,
  // Internal refs for state sync (needed for getTableState/restoreTableState)
  selectedIds: internalSelectedIds,
  focusedUid: internalFocusedUid,
  sortColumnKey: internalSortColumnKey,
  sortDirection: internalSortDirection,
} = useVirtualTable({
  items: computed(() => props.items),
  getRowKey: (item: ResourceRow) => item.uid,
  getRowRef: (item: ResourceRow) => serializeRowRef(item.namespace, item.name),
  rowHeight: tableRowHeight,
  overscan: 5,
  scrollPaddingEnd: computed(() => props.scrollPaddingEnd ?? 0),
})

// =============================================================================
// State Sync (props → useVirtualTable internal refs)
// =============================================================================
// VirtualTable receives selection/sort state via props from ResourceTable.
// But getTableState/restoreTableState read from useVirtualTable's internal refs.
// These watchers keep them in sync so state persistence works correctly.

watch(
  () => props.focusedUid,
  (val) => { internalFocusedUid.value = val },
  { immediate: true }
)

watch(
  () => props.selectedIds,
  (val) => {
    internalSelectedIds.value.clear()
    for (const id of val) {
      internalSelectedIds.value.add(id)
    }
    triggerRef(internalSelectedIds) // Force reactivity for Set mutations
  },
  { immediate: true }
)

// Sync sort state for getTableState/restoreTableState
watch(
  () => props.sortColumnKey,
  (val) => { internalSortColumnKey.value = val },
  { immediate: true }
)

watch(
  () => props.sortDirection,
  (val) => { internalSortDirection.value = val },
  { immediate: true }
)

// =============================================================================
// Composables
// =============================================================================

const {
  columns, showNamespaceColumn, getCellValue, columnStyles, resizeColumn,
  headerCheckboxState, toggleHeaderCheckbox, getSortIndicator, onSortClick,
  hasColumns, fullCellStyles, tableWidthStyle, tableBodyInnerStyle,
} = useVirtualTableLayout({
  propsColumns: computed(() => props.columns),
  items: computed(() => props.items),
  showNamespaceColumn: computed(() => props.showNamespaceColumn),
  selectedIds: computed(() => props.selectedIds),
  sortColumnKey: computed(() => props.sortColumnKey),
  sortDirection: computed(() => props.sortDirection),
  selectable: computed(() => props.selectable),
  clusterId: computed(() => props.clusterId),
  resourceType: computed(() => props.resourceType),
  scrollRef,
  totalSize,
  onSortChange: (key) => emit('sort-change', key),
  onSelectAll: () => emit('select-all'),
  onClearSelection: () => emit('clear-selection'),
})

const {
  dragState, isDraggable, startResize,
  onDragStart, onDragOver, onDrop, onDragEnd,
} = useColumnInteractions({
  columns,
  resizeColumn,
  onColumnReorder: (keys) => emit('column-reorder', keys),
})

const {
  headerRef, onBodyScroll, onRowClick, onRowDblClick,
  onRowContextMenu, onCheckboxClick, onMouseMove, onMouseDown,
  onHeaderContextMenu,
} = useVirtualTableScroll({
  scrollRef,
  emit,
})

// =============================================================================
// Expose
// =============================================================================

// Expose methods for parent
defineExpose({
  getTableState,
  restoreTableState,
  /** Get current scroll position for state persistence */
  getScrollTop: () => scrollRef.value?.scrollTop ?? 0,
  scrollToIndex: (index: number, align?: 'auto' | 'start' | 'end') => {
    // Access virtualizer through useVirtualTable internal
    // For now, scroll by setting scroll position
    if (scrollRef.value && props.items.length > 0) {
      const rowHeight = tableRowHeight.value
      const offset = index * rowHeight
      if (align === 'start') {
        scrollRef.value.scrollTop = offset
      } else if (align === 'end') {
        scrollRef.value.scrollTop = offset - scrollRef.value.clientHeight + rowHeight
      } else {
        // auto - check if visible
        const currentTop = scrollRef.value.scrollTop
        const viewHeight = scrollRef.value.clientHeight
        if (offset < currentTop) {
          scrollRef.value.scrollTop = offset
        } else if (offset + rowHeight > currentTop + viewHeight) {
          scrollRef.value.scrollTop = offset - viewHeight + rowHeight
        }
      }
    }
  },
  /** Scroll horizontally by delta pixels */
  scrollHorizontal: (delta: number) => {
    if (scrollRef.value) {
      scrollRef.value.scrollLeft += delta
    }
  },
})
</script>

<template>
  <div class="virtual-table-container">
    <!-- Loading State -->
    <div v-if="loading && items.length === 0" class="loading-state">
      <div class="loading-spinner" />
      <span>Loading {{ resourceType }}...</span>
    </div>

    <!-- Waiting for columns -->
    <div v-else-if="!hasColumns && items.length === 0" class="loading-state">
      <div class="loading-spinner" />
      <span>Waiting for table definition...</span>
    </div>

    <!-- Virtual Table -->
    <div
      v-else
      class="table-wrapper"
      :class="{ 'keyboard-nav': isKeyboardNav }"
      @mousemove="onMouseMove"
      @mousedown="onMouseDown"
    >
      <!-- Sticky Header -->
      <div ref="headerRef" class="table-header" @contextmenu.prevent="onHeaderContextMenu">
        <table class="virtual-table" :class="{ 'frozen-two': showNamespaceColumn }" :style="tableWidthStyle">
          <thead>
            <tr>
              <!-- Checkbox column header -->
              <th
                v-if="selectable"
                class="col-checkbox"
                @click.stop="toggleHeaderCheckbox"
                @mousedown.stop
              >
                <div class="checkbox-wrapper">
                  <div
                    class="visual-checkbox"
                    :class="{
                      checked: headerCheckboxState === true,
                      indeterminate: headerCheckboxState === 'indeterminate'
                    }"
                  >
                    <Check v-if="headerCheckboxState === true" class="size-3.5" stroke-width="3" />
                    <Minus v-else-if="headerCheckboxState === 'indeterminate'" class="size-3.5" stroke-width="3" />
                  </div>
                </div>
              </th>
              <th
                v-for="(column, idx) in columns"
                :key="column.key"
                :draggable="isDraggable(column.key)"
                :class="[
                  `col-${column.key}`,
                  { sortable: true, sorted: sortColumnKey === column.key },
                  dragState?.overKey === column.key && `drag-indicator-${dragState.insertSide}`,
                ]"
                :style="fullCellStyles[idx]"
                @click="onSortClick(column)"
                @dragstart="onDragStart(column, $event)"
                @dragover="onDragOver(column, $event)"
                @drop="onDrop"
                @dragend="onDragEnd"
              >
                <span class="th-content">
                  {{ column.header }}
                  <span class="sort-indicator">
                    {{ getSortIndicator(column.key) }}
                  </span>
                </span>
                <span
                  class="resize-handle"
                  draggable="false"
                  @mousedown="startResize(column.key, $event, parseInt(columnStyles[idx]?.width || '120'))"
                  @click.stop
                />
              </th>
            </tr>
          </thead>
        </table>
      </div>

      <!-- Virtual Scroll Body -->
      <div
        ref="scrollRef"
        class="table-body"
        tabindex="0"
        @scroll="onBodyScroll"
      >
        <div
          class="table-body-inner"
          :style="tableBodyInnerStyle"
        >
          <table class="virtual-table" :class="{ 'frozen-two': showNamespaceColumn }" :style="tableWidthStyle">
            <tbody>
              <tr
                v-for="vRow in virtualRows"
                :key="String(vRow.key)"
                class="table-row"
                :class="[
                  {
                    selected: isSelected(items[vRow.index].uid),
                    focused: isFocused(items[vRow.index].uid),
                  },
                  getRowClass?.(items[vRow.index])
                ]"
                :style="getRowStyle(vRow)"
                @click="onRowClick(items[vRow.index].uid, $event)"
                @dblclick="onRowDblClick(items[vRow.index].uid)"
                @contextmenu="onRowContextMenu(items[vRow.index].uid, $event)"
              >
                <!-- Checkbox column -->
                <td
                  v-if="selectable"
                  class="col-checkbox"
                  @click.stop="onCheckboxClick(items[vRow.index].uid)"
                  @mousedown.stop
                >
                  <div class="checkbox-wrapper">
                    <div
                      class="visual-checkbox"
                      :class="{ checked: isSelected(items[vRow.index].uid) }"
                    >
                      <Check v-if="isSelected(items[vRow.index].uid)" class="size-3.5" stroke-width="3" />
                    </div>
                  </div>
                </td>
                <td
                  v-for="(column, colIdx) in columns"
                  :key="column.key"
                  :class="[`col-${column.key}`, `cell-${column.type}`]"
                  :style="fullCellStyles[colIdx]"
                  :title="getCellTitle?.(items[vRow.index], column.key)"
                >
                  <component
                    v-if="column.component"
                    :is="column.component"
                    :row="items[vRow.index]"
                    :column="column"
                    :cluster-id="clusterId"
                    :resource-type="resourceType"
                  />
                  <CellRenderer
                    v-else
                    :value="getCellValue(items[vRow.index], colIdx)"
                    :column="column"
                  />
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.virtual-table-container {
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  /* Memory optimization: isolate layout/paint from rest of document */
  contain: strict;
  /* Mac-specific WebKit optimization: force GPU layer, reduce repaints */
  -webkit-transform: translateZ(0);
  transform: translateZ(0);
  -webkit-backface-visibility: hidden;
  backface-visibility: hidden;
}

/* Loading State */
.loading-state {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 16px;
  color: var(--muted-foreground);
}

.loading-spinner {
  width: 32px;
  height: 32px;
  border: 3px solid var(--border);
  border-top-color: var(--primary);
  border-radius: 50%;
  animation: spin 1s linear infinite;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

/* Table Wrapper */
.table-wrapper {
  flex: 1;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

/* Sticky Header */
.table-header {
  flex-shrink: 0;
  background: var(--card);
  border-bottom: 1px solid var(--border);
  z-index: 2;
  overflow-x: auto;
  overflow-y: hidden;
}

.table-header::-webkit-scrollbar {
  display: none;
}
.table-header {
  scrollbar-width: none;
}

/* Virtual Scroll Body */
.table-body {
  flex: 1;
  overflow-y: auto;
  overflow-x: auto;
}

.table-body-inner {
  min-width: max-content;
  /* Memory optimization: skip rendering of off-screen content */
  content-visibility: auto;
  contain-intrinsic-size: auto 500px;
}

/* Table Styles */
.virtual-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.8125rem;
  table-layout: fixed;
}

.virtual-table th {
  position: relative;
  height: var(--table-header-height);
  padding: var(--table-cell-padding-y) var(--table-cell-padding-x);
  font-weight: 500;
  font-size: 0.75rem;
  text-transform: uppercase;
  letter-spacing: 0.05em;
  color: var(--muted-foreground);
  white-space: nowrap;
  user-select: none;
  cursor: pointer;
}

.th-content {
  display: flex;
  align-items: center;
  gap: 4px;
}

.resize-handle {
  position: absolute;
  top: 0;
  right: 0;
  width: 6px;
  height: 100%;
  cursor: col-resize;
  background: transparent;
  z-index: 1;
}

.resize-handle:hover {
  background: var(--primary);
  opacity: 0.5;
}

/* Checkbox column */
/* --checkbox-col-width is the CSS single source of truth for checkbox column width.
   Defined on .virtual-table-container (the component root) so it is accessible
   within this scoped stylesheet without needing :root (which doesn't work in
   Vue scoped styles). The JS constant CHECKBOX_COL_WIDTH in useColumnWidths.ts
   must stay in sync with the 48px value below. */

.virtual-table-container {
  --checkbox-col-width: 48px;
}

.col-checkbox {
  width: var(--checkbox-col-width);
  min-width: var(--checkbox-col-width);
  max-width: var(--checkbox-col-width);
  text-align: center;
  padding: 0 !important;
}

.visual-checkbox {
  width: 16px;
  height: 16px;
  border: 2px solid var(--muted-foreground);
  border-radius: 2px;
  background: var(--background);
  display: grid;
  place-content: center;
  opacity: 0.5;
  /* Memory optimization: specific transitions instead of 'all' to reduce compositor work */
  transition: opacity 0.1s ease, background-color 0.1s ease, border-color 0.1s ease;
}

.visual-checkbox.checked,
.visual-checkbox.indeterminate {
  border-color: var(--primary);
  background: var(--primary);
  color: var(--primary-foreground);
  opacity: 1;
}

.col-checkbox:hover .visual-checkbox {
  opacity: 0.8;
}

.col-checkbox:hover .visual-checkbox.checked,
.col-checkbox:hover .visual-checkbox.indeterminate {
  opacity: 1;
}

.col-checkbox .checkbox-wrapper {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100%;
  cursor: pointer;
}

/* Frozen columns */
.virtual-table th:first-child,
.virtual-table td:first-child {
  position: sticky;
  left: 0;
  z-index: 2;
  background: var(--card);
}

.virtual-table td:first-child {
  background: var(--background);
}

.virtual-table th:nth-child(2),
.virtual-table td:nth-child(2) {
  position: sticky;
  left: var(--checkbox-col-width); /* matches .col-checkbox width */
  z-index: 1;
  background: var(--card);
}

.virtual-table td:nth-child(2) {
  background: var(--background);
}

.virtual-table:not(.frozen-two) th:nth-child(2)::after,
.virtual-table:not(.frozen-two) td:nth-child(2)::after {
  content: '';
  position: absolute;
  top: 0;
  right: 0;
  bottom: 0;
  width: 4px;
  background: linear-gradient(to right, rgba(0, 0, 0, 0.08), transparent);
  pointer-events: none;
}

.virtual-table.frozen-two th:nth-child(3),
.virtual-table.frozen-two td:nth-child(3) {
  position: sticky;
  left: calc(var(--checkbox-col-width) + var(--frozen-col-width)); /* checkbox + frozen col */
  z-index: 1;
  background: var(--card);
}

.virtual-table.frozen-two td:nth-child(3) {
  background: var(--background);
}

.virtual-table.frozen-two th:nth-child(3)::after,
.virtual-table.frozen-two td:nth-child(3)::after {
  content: '';
  position: absolute;
  top: 0;
  right: 0;
  bottom: 0;
  width: 4px;
  background: linear-gradient(to right, rgba(0, 0, 0, 0.08), transparent);
  pointer-events: none;
}

.virtual-table th.sortable:hover {
  color: var(--foreground);
}

.virtual-table th.sorted {
  color: var(--primary);
}

.sort-indicator {
  margin-left: 4px;
  font-size: 0.625rem;
  opacity: 0.7;
}

/* Column Drag & Drop */
th[draggable="true"] { cursor: grab; }
th[draggable="true"]:active { cursor: grabbing; }
th.drag-indicator-left { box-shadow: inset 2px 0 0 0 var(--primary); }
th.drag-indicator-right { box-shadow: inset -2px 0 0 0 var(--primary); }

.virtual-table td {
  padding: var(--table-cell-padding-y) var(--table-cell-padding-x);
  color: var(--foreground);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* Virtual Row Styles */
.table-row {
  display: table-row;
  border-bottom: 1px solid var(--border);
  cursor: default;
  user-select: none;
  /* Memory optimization: isolate each row's layout/style/paint */
  contain: layout style paint;
  /* Mac-specific WebKit optimization: disable subpixel rendering for memory savings */
  -webkit-font-smoothing: antialiased;
}

/* ==========================================================================
   Row State Backgrounds - ALL cells get background
   Using .virtual-table prefix for higher specificity over frozen column rules
   ========================================================================== */

/* Selected */
.table-row.selected {
  font-weight: 600;
  color: var(--accent-foreground);
}

.virtual-table .table-row.selected td {
  background: var(--table-selected);
}

/* Focused */
.virtual-table .table-row.focused td {
  background: var(--table-focus);
}

/* Selected + Focused: focused wins */
.virtual-table .table-row.selected.focused td {
  background: var(--table-focus);
}

/* Port Forward status indication */
.table-row.pf-active .col-ip,
.table-row.pf-active .col-pod_ip,
.table-row.pf-active .col-cluster_ip,
.table-row.pf-active .col-ports {
  color: var(--status-success);
}

.table-row.pf-unhealthy .col-ip,
.table-row.pf-unhealthy .col-pod_ip,
.table-row.pf-unhealthy .col-cluster_ip,
.table-row.pf-unhealthy .col-ports {
  color: var(--status-warning);
}

.table-row.pf-connecting .col-ip,
.table-row.pf-connecting .col-pod_ip,
.table-row.pf-connecting .col-cluster_ip,
.table-row.pf-connecting .col-ports {
  color: var(--status-info);
}

/* Pod UI status indication - text color for entire row (error/warning/muted only) */
.table-row.pod-status-error td { color: var(--status-error); }
.table-row.pod-status-warning td { color: var(--status-warning); }
.table-row.pod-status-muted td { color: var(--muted-foreground); }

/* Info/success: color status column only */
.table-row.pod-status-info .col-ui_status { color: var(--status-info); }
.table-row.pod-status-success .col-ui_status { color: var(--status-success); }

/* Restore default text color for selected rows (accent contrast) */
.table-row.selected.pod-status-error td,
.table-row.selected.pod-status-warning td,
.table-row.selected.pod-status-muted td {
  color: var(--accent-foreground);
}

/* Workload status: row coloring */
.table-row.wl-muted td { color: var(--muted-foreground); }
.table-row.wl-warning td { color: var(--status-warning); }
.table-row.wl-error td { color: var(--status-error); }

/* Restore default text color for selected workload rows */
.table-row.selected.wl-muted td,
.table-row.selected.wl-warning td,
.table-row.selected.wl-error td {
  color: var(--accent-foreground);
}

/* Focus visible - hidden, keyboard nav is shown via row highlighting */
.table-body:focus,
.table-body:focus-visible {
  outline: none;
}

/* Cell Type Classes */
.cell-date {
  font-family: monospace;
  font-size: 0.75rem;
}

.cell-number {
  font-family: monospace;
  font-size: 0.75rem;
}
</style>
