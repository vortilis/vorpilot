/**
 * tableRowFocus — lets a cell focus its own row.
 *
 * Link cells (resource name, namespace, node) stop their click so it does not
 * reach the row: the row click is where modifier clicks select. Their click
 * leaves the table, though, and the row it came from should be the focused
 * one — on the way back, and for the hotkeys. ResourceTable provides its
 * useTableSelection.focusRow (a plain click's focus, no selection change);
 * cells outside a ResourceTable get null and only navigate.
 */
import { inject, provide, type InjectionKey } from 'vue'

const TABLE_ROW_FOCUS_KEY: InjectionKey<(uid: string) => void> = Symbol('table-row-focus')

export function provideTableRowFocus(focusRow: (uid: string) => void): void {
  provide(TABLE_ROW_FOCUS_KEY, focusRow)
}

export function useTableRowFocus(): ((uid: string) => void) | null {
  return inject(TABLE_ROW_FOCUS_KEY, null)
}
