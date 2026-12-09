/**
 * Resource Action Keyboard Layer
 *
 * Handles keyboard shortcuts for resource actions on focused row.
 * Works together with useTableKeyboard (same priority level).
 *
 * Uses hotkeyRegistry as single source of truth for:
 * - resourceTypes: which resources support each action
 * - supportsBulk: whether action works on multiple selected items
 * - requiresConfirmation: whether action needs confirmation dialog
 *
 * The layer itself (handlers from the registry, routing through
 * resourceActions.executeActionById() like the toolbar) is
 * useActionHotkeyLayer, shared with the detail page; this file supplies the
 * table's targets: the selection for bulk actions, else the focused row.
 *
 * Actions (Shift+Key = primary, Shift+Alt+Key = panel/secondary):
 * - Shift+L: Logs (routed view, full-screen)
 * - Shift+Alt+L: Logs (panel)
 * - Shift+S: Exec (routed view, full-screen, pods only)
 * - Shift+Alt+S: Exec (panel, pods only)
 * - Enter: Describe (display only, no hotkey — handled by table.open)
 * - Shift+E: Edit YAML (routed view)
 * - Shift+Y: View YAML (routed view)
 * - Shift+Alt+Y: View YAML (panel)
 * - Shift+Alt+E: Edit YAML (panel)
 * - Shift+D: Delete resource
 * - Shift+P: Port forward (pods, services)
 * - Shift+R: Restart (deployments, daemonsets, statefulsets)
 * - Shift+C: Cordon (nodes only)
 * - Shift+Alt+C: Uncordon (nodes only)
 * - Shift+Alt+D: Drain (nodes only, single node)
 * - Shift+T: Trigger (cronjobs only)
 * - Shift+S: Suspend (cronjobs, namespaces) — same key, different resourceTypes
 * - Shift+Alt+S: Resume (cronjobs, namespaces)
 * - Shift+S: Scale (deployments, replicasets, statefulsets) — same key, different resourceTypes
 * - Shift+Alt+I: Set Image (workloads)
 * - Shift+Alt+V: Set Env (workloads)
 * - Shift+Alt+A: Affinity (workloads, cronjobs)
 * - Shift+B: Labels (all resources)
 * - Shift+T: Retrigger (jobs only — same key as Trigger, different resourceTypes)
 * - Shift+F: File browser (pods only)
 */

import { type Ref, type ComputedRef, type MaybeRefOrGetter } from 'vue'
import { actionSupportsBulk } from '@/composables/keyboard'
import type { ResourceRef } from '@/services/resourceActions'
import type { ResourceRow } from '@/services/adapters/types'
import { buildResourceRef } from './buildResourceRef'
import { useActionHotkeyLayer } from './useActionHotkeyLayer'

export interface UseResourceActionKeyboardOptions {
  /** Cluster ID */
  clusterId: Ref<string> | ComputedRef<string>

  /** Current resource type (e.g., 'pods', 'deployments') */
  resourceType: Ref<string> | ComputedRef<string>

  /** Function to get currently focused item */
  getFocusedItem: () => ResourceRow | undefined

  /** Function to get selected items (for bulk operations) */
  getSelectedItems?: () => ResourceRow[]

  /** Number of selected items (for bulk operations) */
  selectedCount?: Ref<number> | ComputedRef<number>

  /** Whether keyboard layer is enabled (default: true) */
  enabled?: MaybeRefOrGetter<boolean> | Ref<boolean> | ComputedRef<boolean>
}

/**
 * Register resource action keyboard layer.
 * Uses same priority as table layer (10) since actions work on focused row.
 */
export function useResourceActionKeyboard(options: UseResourceActionKeyboardOptions) {
  const {
    clusterId,
    resourceType,
    getFocusedItem,
    getSelectedItems,
    selectedCount,
    enabled = true,
  } = options

  function buildRef(item: ResourceRow): ResourceRef {
    return buildResourceRef(item, clusterId.value, resourceType.value)
  }

  /**
   * Get action targets based on bulk support and selection.
   * Returns array of ResourceRefs.
   */
  function getActionTargets(hotkeyId: string): ResourceRef[] {
    const supportsBulk = actionSupportsBulk(hotkeyId)
    const hasSelection = (selectedCount?.value ?? 0) > 0

    // Bulk operation on selected items
    if (supportsBulk && hasSelection && getSelectedItems) {
      return getSelectedItems().map(buildRef)
    }

    // Single operation on focused item
    const item = getFocusedItem()
    return item ? [buildRef(item)] : []
  }

  // Same priority as the table layer (10); action.describe has no hotkey —
  // Enter is the table.open layer's.
  useActionHotkeyLayer({
    id: 'resource-action',
    resourceType,
    getTargets: getActionTargets,
    enabled: enabled ?? true, // ref/getter, useKeyboardLayer handles reactivity
  })
}
