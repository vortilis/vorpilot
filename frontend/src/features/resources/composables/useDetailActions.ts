/**
 * useDetailActions -- Action integration for ResourceDetailPage.
 *
 * Thin wrapper over hotkeyRegistry + resourceActions dispatcher.
 * Filters actions by resource kind, excludes action.describe.
 * Flat list in registry order; the page's toolbar (ResourceActionToolbar)
 * pairs view / panel actions into split buttons, as the table's does.
 *
 * The keyboard half is useDetailActionKeyboard (layer 'detail-action'), as
 * the table splits useTableActions and useResourceActionKeyboard; both
 * address the resource through detailResourceRef.
 */
import { computed, type ComputedRef, type MaybeRefOrGetter, toValue } from 'vue'
import { useResourceActions } from '@/services/resourceActions'
import type { ResourceRef } from '@/services/resourceActions'
import {
  getActionsForResourceType,
  type HotkeyDefinition,
} from '@/composables/keyboard'
import { useOfferedActions } from './useOfferedActions'

// Action IDs to exclude from detail page (already viewing detail)
const EXCLUDED_ACTIONS = ['action.describe']

export interface UseDetailActionsOptions {
  clusterId: MaybeRefOrGetter<string>
  resourceType: MaybeRefOrGetter<string>
  name: MaybeRefOrGetter<string>
  namespace: MaybeRefOrGetter<string | undefined>
}

export interface UseDetailActionsReturn {
  /** Flat list of actions for the toolbar */
  actions: ComputedRef<HotkeyDefinition[]>
  /** Execute action by definition */
  executeAction: (action: HotkeyDefinition) => void
  /** Whether any actions are available */
  hasActions: ComputedRef<boolean>
}

/** The ResourceRef of the resource the detail page shows (route params). */
export function detailResourceRef(options: UseDetailActionsOptions): ResourceRef {
  return {
    clusterId: toValue(options.clusterId),
    kind: toValue(options.resourceType),
    name: toValue(options.name),
    namespace: toValue(options.namespace) ?? '',
  }
}

/**
 * Filter actions for detail page: exclude action.describe.
 * Exported for unit testing.
 */
export function filterDetailActions(resourceType: string): HotkeyDefinition[] {
  const all = getActionsForResourceType(resourceType)
  return all.filter(a => !EXCLUDED_ACTIONS.includes(a.id))
}

export function useDetailActions(options: UseDetailActionsOptions): UseDetailActionsReturn {
  const { resourceType } = options
  const actions = useResourceActions()
  const { isOffered } = useOfferedActions()

  // All actions for this resource type, excluding describe and the ones this
  // deployment does not offer (port-forward on Server CE)
  const allActions = computed(() => filterDetailActions(toValue(resourceType)).filter(a => isOffered(a.id)))

  const hasActions = computed(() => allActions.value.length > 0)

  function executeAction(action: HotkeyDefinition): void {
    actions.executeActionById(action.id, [detailResourceRef(options)])
  }

  return {
    actions: allActions,
    executeAction,
    hasActions,
  }
}
