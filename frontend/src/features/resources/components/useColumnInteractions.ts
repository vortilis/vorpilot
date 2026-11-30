/**
 * useColumnInteractions — Column resize (mouse drag) and drag & drop reorder.
 *
 * Extracted from VirtualTable.vue. Handles:
 * - Mouse-drag column resize with document-level listeners
 * - Column drag & drop reorder (pinned columns excluded)
 * - Lifecycle cleanup (onUnmounted, onDeactivated for KeepAlive)
 */

import { ref, onUnmounted, onDeactivated, type ComputedRef } from 'vue'
import type { ServerColumn } from '@/config/columnTypes'

// =============================================================================
// Options Interface
// =============================================================================

export interface UseColumnInteractionsOptions {
  columns: ComputedRef<ServerColumn[]>
  resizeColumn: (key: string, width: number) => void
  onColumnReorder: (keys: string[]) => void
}

// =============================================================================
// Composable
// =============================================================================

export function useColumnInteractions(options: UseColumnInteractionsOptions) {
  // ---------------------------------------------------------------------------
  // Column Resize
  // ---------------------------------------------------------------------------

  const resizingColumn = ref<string | null>(null)
  const resizeStartX = ref(0)
  const resizeStartWidth = ref(0)

  function startResize(columnKey: string, event: MouseEvent, currentWidth: number) {
    event.preventDefault()
    event.stopPropagation()
    resizingColumn.value = columnKey
    resizeStartX.value = event.clientX
    resizeStartWidth.value = currentWidth

    document.addEventListener('mousemove', onResizeMove)
    document.addEventListener('mouseup', onResizeEnd)
    document.body.style.cursor = 'col-resize'
    document.body.style.userSelect = 'none'
  }

  function onResizeMove(event: MouseEvent) {
    if (!resizingColumn.value) return
    const delta = event.clientX - resizeStartX.value
    const newWidth = Math.max(60, resizeStartWidth.value + delta)
    options.resizeColumn(resizingColumn.value, newWidth)
  }

  function onResizeEnd() {
    resizingColumn.value = null
    document.removeEventListener('mousemove', onResizeMove)
    document.removeEventListener('mouseup', onResizeEnd)
    document.body.style.cursor = ''
    document.body.style.userSelect = ''
  }

  // Memory optimization: cleanup resize listeners on unmount
  // Prevents leak if component unmounts during active resize
  onUnmounted(() => {
    document.removeEventListener('mousemove', onResizeMove)
    document.removeEventListener('mouseup', onResizeEnd)
  })

  onDeactivated(() => {
    // DO NOT read scrollRef.value?.scrollTop here.
    // KeepAlive detaches the DOM before onDeactivated fires, and Chromium resets
    // scrollTop to 0 on detached elements. Reading it here would overwrite the
    // correct value already saved by onBodyScroll (eager tracking on every scroll).

    // Abort resize if in progress (defense-in-depth for navigation during drag)
    if (resizingColumn.value) {
      document.removeEventListener('mousemove', onResizeMove)
      document.removeEventListener('mouseup', onResizeEnd)
      document.body.style.cursor = ''
      document.body.style.userSelect = ''
      resizingColumn.value = null
    }
  })

  // ---------------------------------------------------------------------------
  // Column Drag & Drop
  // ---------------------------------------------------------------------------

  const PINNED_KEYS = ['_namespace', 'name']

  const dragState = ref<{
    draggedKey: string
    overKey: string | null
    insertSide: 'left' | 'right'
  } | null>(null)

  const isDraggable = (key: string) => !PINNED_KEYS.includes(key)

  function onDragStart(column: ServerColumn, event: DragEvent): void {
    if (!isDraggable(column.key)) {
      event.preventDefault()
      return
    }
    event.dataTransfer!.setData('text/plain', column.key)
    event.dataTransfer!.effectAllowed = 'move'
    dragState.value = { draggedKey: column.key, overKey: null, insertSide: 'left' }
  }

  function onDragOver(column: ServerColumn, event: DragEvent): void {
    event.preventDefault()
    event.dataTransfer!.dropEffect = 'move'

    if (!isDraggable(column.key)) return
    if (dragState.value?.draggedKey === column.key) return

    const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
    const midpoint = rect.left + rect.width / 2
    const insertSide = event.clientX < midpoint ? 'left' : 'right'

    dragState.value = { ...dragState.value!, overKey: column.key, insertSide }
  }

  function onDrop(): void {
    if (!dragState.value?.overKey) return

    const currentKeys = options.columns.value.filter(c => isDraggable(c.key)).map(c => c.key)
    const { draggedKey, overKey, insertSide } = dragState.value

    const without = currentKeys.filter(k => k !== draggedKey)
    const targetIdx = without.indexOf(overKey)
    const insertIdx = insertSide === 'right' ? targetIdx + 1 : targetIdx
    without.splice(insertIdx, 0, draggedKey)

    options.onColumnReorder(without)
    dragState.value = null
  }

  function onDragEnd(): void {
    dragState.value = null
  }

  // ---------------------------------------------------------------------------
  // Return
  // ---------------------------------------------------------------------------

  return {
    dragState,
    isDraggable,
    startResize,
    onDragStart,
    onDragOver,
    onDrop,
    onDragEnd,
  }
}
