/**
 * resourceActions-node.ts — Node resource actions.
 *
 * Actions: cordon, uncordon, drain
 * cordon/uncordon share 90% of code and are deduplicated via
 * internal executeCordonUncordon() helper.
 * drain uses a different pattern (custom dialog, async return).
 */
import type { ActionContext, ActionResult, ResourceRef } from './resourceActions-types'
import type { useNodeAction } from '@/composables/useNodeAction'
import type { DrainOptions } from '@/services/adapters/types'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform, cordonCommands } from '@/lib/kubectlEquivalent'

// =============================================================================
// Context
// =============================================================================

interface NodeContext extends ActionContext {
  nodeAction: ReturnType<typeof useNodeAction>
}

// =============================================================================
// Factory
// =============================================================================

/**
 * Create node actions bound to the given context.
 */
export function createNodeActions(ctx: NodeContext) {
  const { dialogStore, nodeAction, toKeyboardRef } = ctx

  // ───────────────────────────────────────────────────────────────────────────
  // Internal: shared pattern for cordon/uncordon
  // ───────────────────────────────────────────────────────────────────────────

  async function executeCordonUncordon(
    resources: ResourceRef[],
    config: {
      /** Uncordon rather than cordon (the kubectl equivalent). */
      uncordon: boolean
      confirmTitle: string
      confirmTitlePlural: string
      confirmMessage: string
      confirmLabel: string
      bulkProgressTitle: string
      executeMethod: typeof nodeAction.cordon
      failMessage: string
      errorFallback: string
    }
  ): Promise<ActionResult> {
    const confirmResult = await dialogStore.confirm({
      title: resources.length > 1 ? config.confirmTitlePlural : config.confirmTitle,
      message: config.confirmMessage,
      resourceNames: resources.map((r) => r.name),
      confirmLabel: config.confirmLabel,
      kubectlCommands: cordonCommands(resources, config.uncordon, contextOfPlatform(isDesktopMode())),
    })

    if (confirmResult !== 'confirm') {
      return { success: false, cancelled: true }
    }

    try {
      const refs = resources.map(toKeyboardRef)
      const showBulkProgress = resources.length > 1

      if (showBulkProgress) {
        dialogStore.startBulkProgress(
          'bulk',
          config.bulkProgressTitle,
          resources.map((r) => r.name)
        )
      }

      const result = await config.executeMethod(refs, (nodeName, status, message) => {
        if (showBulkProgress) {
          dialogStore.updateBulkNodeStatus('bulk', nodeName, status, message)
        }
      })

      return {
        success: result.failed === 0,
        message:
          result.failed > 0
            ? `${config.failMessage}: ${result.failedTargets.join(', ')}`
            : undefined,
      }
    } catch (error) {
      return {
        success: false,
        message: error instanceof Error ? error.message : config.errorFallback,
      }
    }
  }

  // ───────────────────────────────────────────────────────────────────────────
  // Public: cordon / uncordon (via shared helper)
  // ───────────────────────────────────────────────────────────────────────────

  /**
   * Cordon nodes (mark as unschedulable)
   * Shows confirmation dialog before executing.
   * For 2+ nodes, shows bulk progress dialog.
   */
  function cordon(resources: ResourceRef[]): Promise<ActionResult> {
    return executeCordonUncordon(resources, {
      uncordon: false,
      confirmTitle: 'Cordon node?',
      confirmTitlePlural: 'Cordon nodes?',
      confirmMessage: 'New pods will not be scheduled on these nodes.',
      confirmLabel: 'Cordon',
      bulkProgressTitle: 'Cordoning Nodes',
      executeMethod: nodeAction.cordon,
      failMessage: 'Failed to cordon',
      errorFallback: 'Cordon failed',
    })
  }

  /**
   * Uncordon nodes (mark as schedulable)
   * Shows confirmation dialog before executing.
   * For 2+ nodes, shows bulk progress dialog.
   */
  function uncordon(resources: ResourceRef[]): Promise<ActionResult> {
    return executeCordonUncordon(resources, {
      uncordon: true,
      confirmTitle: 'Uncordon node?',
      confirmTitlePlural: 'Uncordon nodes?',
      confirmMessage: 'Pods can be scheduled on these nodes again.',
      confirmLabel: 'Uncordon',
      bulkProgressTitle: 'Uncordoning Nodes',
      executeMethod: nodeAction.uncordon,
      failMessage: 'Failed to uncordon',
      errorFallback: 'Uncordon failed',
    })
  }

  // ───────────────────────────────────────────────────────────────────────────
  // Public: drain (unique pattern — custom dialog, async return)
  // ───────────────────────────────────────────────────────────────────────────

  /**
   * Drain node (evict pods for maintenance)
   * Shows DrainConfirmDialog for options, then DrainProgressDialog.
   * Returns immediately - drain is async and tracked via progress dialog.
   */
  async function drain(resource: ResourceRef): Promise<ActionResult> {
    const options = await dialogStore.showCustomDialog<DrainOptions>(
      'action.drain',
      { node: toKeyboardRef(resource) }
    )

    if (!options) {
      return { success: false, cancelled: true }
    }

    // Options confirmed - ActionDialogs.vue handles execution and progress
    return { success: true, async: true }
  }

  return {
    cordon,
    uncordon,
    drain,
  }
}
