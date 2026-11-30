/**
 * useTableActions - Action integration layer for ResourceTable
 *
 * Bridges ResourceTable with existing action system:
 * - Filters actions by resourceType and allowedActions prop
 * - Executes actions on focused or selected items
 * - Provides toolbar enable/disable state
 *
 * Uses existing infrastructure (NO CHANGES NEEDED):
 * - services/resourceActions.ts for action execution
 * - composables/keyboard/hotkeyRegistry.ts for action definitions
 *
 * Usage:
 * ```typescript
 * const { availableActions, executeToolbarAction, hasActionTarget } = useTableActions({
 *   clusterId: computed(() => props.clusterId),
 *   resourceType: computed(() => props.resourceType),
 *   getFocusedItem,
 *   getSelectedItems,
 *   selectedCount,
 *   allowedActions: props.allowedActions,
 * })
 * ```
 */
import { computed, type Ref, type ComputedRef } from 'vue'
import { useResourceActions, type ResourceRef } from '@/services/resourceActions'
import {
  getActionsForResourceType,
  actionSupportsBulk,
  type HotkeyDefinition,
} from '@/composables/keyboard'
import type { ResourceRow } from '@/services/adapters/types'
import { buildResourceRef } from './buildResourceRef'
import { useOfferedActions } from './useOfferedActions'

// =============================================================================
// Types
// =============================================================================

export interface UseTableActionsOptions {
  /** Cluster ID (reactive) */
  clusterId: Ref<string> | ComputedRef<string>

  /** Resource type (reactive) */
  resourceType: Ref<string> | ComputedRef<string>

  /** Get currently focused item */
  getFocusedItem: () => ResourceRow | undefined

  /** Get selected items */
  getSelectedItems: () => ResourceRow[]

  /** Number of selected items */
  selectedCount: Ref<number> | ComputedRef<number>

  /** Filter actions by ID (optional, e.g., ['action.logs', 'action.delete']) */
  allowedActions?: string[]
}

export interface UseTableActionsReturn {
  /** Actions available for current resourceType, filtered by allowedActions */
  availableActions: ComputedRef<HotkeyDefinition[]>

  /** Execute action from toolbar button click */
  executeToolbarAction: (action: HotkeyDefinition) => void

  /** Whether toolbar buttons should be enabled (has focus or selection) */
  hasActionTarget: ComputedRef<boolean>
}

// =============================================================================
// Composable
// =============================================================================

export function useTableActions(options: UseTableActionsOptions): UseTableActionsReturn {
  const {
    clusterId,
    resourceType,
    getFocusedItem,
    getSelectedItems,
    selectedCount,
    allowedActions,
  } = options

  const actions = useResourceActions()
  const { isOffered } = useOfferedActions()

  // ===========================================================================
  // Helpers
  // ===========================================================================

  function buildRef(row: ResourceRow): ResourceRef {
    return buildResourceRef(row, clusterId.value, resourceType.value)
  }

  /**
   * Get action targets based on bulk support and selection.
   */
  function getActionTargets(actionId: string): ResourceRef[] {
    const supportsBulk = actionSupportsBulk(actionId)
    const selected = getSelectedItems()

    // Bulk operation on selected items
    if (supportsBulk && selected.length > 0) {
      return selected.map(buildRef)
    }

    // Single operation on focused item
    const focused = getFocusedItem()
    return focused ? [buildRef(focused)] : []
  }

  // ===========================================================================
  // Available Actions
  // ===========================================================================

  /**
   * Filter actions by resourceType, showInToolbar, the deployment (port-forward
   * is not offered on Server CE) and allowedActions prop.
   */
  const availableActions = computed(() => {
    const all = getActionsForResourceType(resourceType.value)
    // Filter by showInToolbar (explicit true required)
    const toolbarActions = all.filter((a) => a.showInToolbar === true && isOffered(a.id))
    if (!allowedActions) return toolbarActions
    return toolbarActions.filter((a) => allowedActions.includes(a.id))
  })

  // ===========================================================================
  // Toolbar State
  // ===========================================================================

  /**
   * Whether there's a valid target for actions.
   * True if any items are selected OR an item is focused.
   */
  const hasActionTarget = computed(() => {
    return selectedCount.value > 0 || !!getFocusedItem()
  })

  // ===========================================================================
  // Action Execution
  // ===========================================================================

  /**
   * Execute action from toolbar button click.
   * Uses centralized dispatcher from resourceActions.
   */
  function executeToolbarAction(action: HotkeyDefinition): void {
    const targets = getActionTargets(action.id)
    if (targets.length === 0) return

    actions.executeActionById(action.id, targets)
  }

  // ===========================================================================
  // Return
  // ===========================================================================

  return {
    availableActions,
    executeToolbarAction,
    hasActionTarget,
  }
}
