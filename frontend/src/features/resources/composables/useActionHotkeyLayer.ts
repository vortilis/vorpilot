/**
 * useActionHotkeyLayer — the resource action hotkeys as one keyboard layer,
 * shared by the resource table and the resource detail page.
 *
 * Handlers are built from hotkeyRegistry: every 'resource-action' hotkey that
 * has keys gets a handler, so an action added to the registry works on both
 * surfaces with no hand-kept list. Each handler checks the action applies to
 * the resource type, asks the caller for its targets and routes through
 * resourceActions.executeActionById() — the same path as the toolbar of the
 * table and of the detail page (gates, confirmations, panels).
 *
 * Several actions share a key on different resource types (Shift+S: exec /
 * suspend / scale); useKeyboardLayer chains them and a handler that does not
 * apply returns false, so the next one gets the key.
 *
 * The caller picks the layer id: the manager keys layers by id, so two
 * surfaces that may both be mounted (table under KeepAlive, detail page) must
 * not share one.
 */
import { toValue, type MaybeRefOrGetter } from 'vue'
import {
  hotkeyRegistry,
  isActionAvailable,
  useKeyboardLayer,
  type KeyHandler,
  type LayerId,
} from '@/composables/keyboard'
import { useResourceActions, type ResourceRef } from '@/services/resourceActions'
import { useOfferedActions } from './useOfferedActions'

export interface UseActionHotkeyLayerOptions {
  /** Layer id: 'resource-action' (table) or 'detail-action' (detail page). */
  id: LayerId
  /** Resource type the targets belong to (e.g. 'pods'). */
  resourceType: MaybeRefOrGetter<string>
  /** Targets of an action; empty = nothing to act on, the key passes on. */
  getTargets: (actionId: string) => ResourceRef[]
  /** Whether the layer is registered (reactive). */
  enabled?: MaybeRefOrGetter<boolean>
}

/** Ids of the action hotkeys that have keys (action.describe has none). */
export function actionHotkeyIds(): string[] {
  return hotkeyRegistry
    .filter(h => h.context === 'resource-action' && h.keys.length > 0)
    .map(h => h.id)
}

export function useActionHotkeyLayer(options: UseActionHotkeyLayerOptions): void {
  const actions = useResourceActions()
  const { isOffered } = useOfferedActions()

  function dispatch(actionId: string): boolean {
    if (!isOffered(actionId)) return false // e.g. port-forward on Server CE
    if (!isActionAvailable(actionId, toValue(options.resourceType))) return false
    const targets = options.getTargets(actionId)
    if (!targets.length) return false
    actions.executeActionById(actionId, targets)
    return true
  }

  const handlers: Record<string, KeyHandler> = {}
  for (const id of actionHotkeyIds()) {
    handlers[id] = () => dispatch(id)
  }

  // Every action hotkey has context 'resource-action', whatever the layer id:
  // the manager reads allowInInput from the definition of that context.
  useKeyboardLayer({
    id: options.id,
    hotkeyContext: 'resource-action',
    handlers,
    enabled: options.enabled ?? true,
  })
}
