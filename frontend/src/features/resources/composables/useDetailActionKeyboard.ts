/**
 * useDetailActionKeyboard — the resource action hotkeys on ResourceDetailPage.
 *
 * The keyboard half of the detail page's action toolbar (useDetailActions):
 * the same hotkeys the table uses (useActionHotkeyLayer, built from
 * hotkeyRegistry), acting on the one resource the page shows — the same
 * ResourceRef the toolbar acts on. The detail page is not cached, so the layer
 * lives from mount to unmount.
 *
 * Layer id 'detail-action', not the table's 'resource-action': layers are
 * keyed by id, and the table's layer (under KeepAlive) unregisters its id
 * when it turns off, after this page has mounted. Typing in the page's
 * inputs, editors and terminals never triggers an action: the manager skips
 * hotkeys without allowInInput while an input has focus.
 */
import type { MaybeRefOrGetter } from 'vue'
import { useActionHotkeyLayer } from './useActionHotkeyLayer'
import { detailResourceRef, type UseDetailActionsOptions } from './useDetailActions'

/** enabled: false while the page cannot name its resource. */
export function useDetailActionKeyboard(
  options: UseDetailActionsOptions,
  enabled: MaybeRefOrGetter<boolean> = true,
): void {
  useActionHotkeyLayer({
    id: 'detail-action',
    resourceType: options.resourceType,
    // action.describe has no hotkey; every other action has one target.
    getTargets: () => [detailResourceRef(options)],
    enabled,
  })
}
