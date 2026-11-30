/**
 * useVirtualTableScroll — Scroll synchronization, KeepAlive scroll preservation,
 * and event handler proxies.
 *
 * Extracted from VirtualTable.vue. Handles:
 * - Header/body horizontal scroll sync
 * - Eager scrollTop tracking for KeepAlive (savedScrollTop)
 * - onActivated scroll restoration after DOM reattach
 * - Event handler proxies that delegate to parent via emit
 */

import { ref, nextTick, onActivated, type Ref } from 'vue'

// =============================================================================
// Options Interface
// =============================================================================

export interface UseVirtualTableScrollOptions {
  scrollRef: Ref<HTMLElement | null>
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  emit: (...args: any[]) => any
}

// =============================================================================
// Composable
// =============================================================================

export function useVirtualTableScroll(options: UseVirtualTableScrollOptions) {
  // ---------------------------------------------------------------------------
  // Scroll Sync
  // ---------------------------------------------------------------------------

  const headerRef = ref<HTMLElement | null>(null)

  // Track scroll position eagerly (not reactive — for KeepAlive only).
  // Saved on every scroll event so the value is correct before onDeactivated fires.
  // (onDeactivated fires AFTER DOM detach, where Chromium resets scrollTop to 0)
  let savedScrollTop = 0

  function onBodyScroll(event: Event) {
    const target = event.target as HTMLElement

    // Track scroll position eagerly on every scroll event.
    // This ensures savedScrollTop has good value before onDeactivated fires.
    // (onDeactivated fires AFTER DOM detach, where Chromium resets scrollTop to 0)
    savedScrollTop = target.scrollTop ?? 0

    if (headerRef.value) {
      headerRef.value.scrollLeft = target.scrollLeft
    }
  }

  // ---------------------------------------------------------------------------
  // KeepAlive: Scroll Restoration
  // ---------------------------------------------------------------------------

  onActivated(() => {
    // Restore scroll position (DOM detach may have reset scrollTop to 0)
    if (options.scrollRef.value && savedScrollTop > 0) {
      options.scrollRef.value.scrollTop = savedScrollTop

      // Only dispatch scroll event if we actually restored a position.
      // Dispatching at scrollTop=0 would interfere with the later restore
      // from useVirtualTable.restoreTableState (called by ResourceView.onActivated).
      nextTick(() => {
        options.scrollRef.value?.dispatchEvent(new Event('scroll'))
      })
    }
  })

  // ---------------------------------------------------------------------------
  // Event Proxies
  // ---------------------------------------------------------------------------

  function onRowClick(id: string, event: MouseEvent) {
    options.emit('row-click', id, event)
  }

  function onRowDblClick(id: string) {
    options.emit('row-dblclick', id)
  }

  function onRowContextMenu(id: string, event: MouseEvent) {
    // Extract column index from the clicked <td> element
    const target = event.target as HTMLElement
    const td = target.closest('td') as HTMLTableCellElement | null
    // cellIndex is 0-based across all <td> in the <tr>
    // Checkbox is col 0 when selectable — data columns start at 1
    // Caller (ResourceTable) subtracts 1 to get the data column index
    const rawIndex = td?.cellIndex ?? 0
    options.emit('context-menu', id, event, rawIndex)
  }

  function onCheckboxClick(id: string) {
    options.emit('toggle-selection', id)
  }

  function onMouseMove() {
    options.emit('exit-keyboard-nav')
  }

  function onMouseDown() {
    options.emit('exit-keyboard-nav')
  }

  function onHeaderContextMenu(event: MouseEvent) {
    options.emit('header-context-menu', { x: event.clientX, y: event.clientY })
  }

  // ---------------------------------------------------------------------------
  // Return
  // ---------------------------------------------------------------------------

  return {
    headerRef,
    onBodyScroll,
    onRowClick,
    onRowDblClick,
    onRowContextMenu,
    onCheckboxClick,
    onMouseMove,
    onMouseDown,
    onHeaderContextMenu,
  }
}
