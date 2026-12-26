/**
 * resourceActions-dialogs.ts — Dialog-based resource actions.
 *
 * Actions that show a custom dialog via actionDialogsStore.showCustomDialog()
 * and delegate execution to ActionDialogs.vue.
 *
 * Contains: deleteResource, scale, setImage, setEnv, affinity, debug, label
 */
import type { ActionContext, ActionResult, ResourceRef } from './resourceActions-types'

// =============================================================================
// Factory
// =============================================================================

/**
 * Create dialog-based actions bound to the given context.
 */
export function createDialogActions(ctx: ActionContext) {
  const { dialogStore, toKeyboardRef } = ctx

  /**
   * Delete resource (with confirmation)
   * Shows DeleteConfirmDialog with force delete option.
   * Execution handled by ActionDialogs.vue via useBulkAction.
   */
  async function deleteResource(resources: ResourceRef[]): Promise<ActionResult> {
    const keyboardRefs = resources.map(toKeyboardRef)

    const result = await dialogStore.showCustomDialog<{ force: boolean }>(
      'action.delete',
      { resources: keyboardRefs }
    )

    if (!result) {
      return { success: false, cancelled: true }
    }

    return { success: true, async: true }
  }

  /**
   * Scale workload replicas.
   * Shows ScaleDialog to select replica count.
   * Supports bulk mode (multiple resources).
   * Execution handled by ActionDialogs.vue via useWorkloadAction.
   */
  async function scale(resources: ResourceRef[]): Promise<ActionResult> {
    const keyboardRefs = resources.map(toKeyboardRef)

    const result = await dialogStore.showCustomDialog<{ replicas: number }>(
      'action.scale',
      { resources: keyboardRefs }
    )

    if (!result) {
      return { success: false, cancelled: true }
    }

    return { success: true, async: true }
  }

  /**
   * Set container image.
   * Shows SetImageDialog to select container and new image.
   * Execution handled by ActionDialogs.vue via useWorkloadAction.
   */
  async function setImage(resource: ResourceRef): Promise<ActionResult> {
    const keyboardRef = toKeyboardRef(resource)

    const result = await dialogStore.showCustomDialog<{ containerName: string; image: string }>(
      'action.setImage',
      { resource: keyboardRef }
    )

    if (!result) {
      return { success: false, cancelled: true }
    }

    return { success: true, async: true }
  }

  /**
   * Set environment variables.
   * Shows SetEnvDialog to manage env vars.
   * Execution handled by ActionDialogs.vue via useWorkloadAction.
   */
  async function setEnv(resource: ResourceRef): Promise<ActionResult> {
    const keyboardRef = toKeyboardRef(resource)

    const result = await dialogStore.showCustomDialog<{
      containerName: string
      envVars: Array<{ name: string; value: string }>
      removeVars: string[]
    }>('action.setEnv', { resource: keyboardRef })

    if (!result) {
      return { success: false, cancelled: true }
    }

    return { success: true, async: true }
  }

  /**
   * Edit where a workload's pods run (nodeSelector, affinity, tolerations).
   * AffinityDialog reads, patches and notifies on its own.
   */
  async function affinity(resource: ResourceRef): Promise<ActionResult> {
    const result = await dialogStore.showCustomDialog<{ applied: boolean }>(
      'action.affinity',
      { resource: toKeyboardRef(resource) }
    )

    if (!result) {
      return { success: false, cancelled: true }
    }

    return { success: true, async: true }
  }

  /**
   * Add an ephemeral debug container to a pod and open a terminal in it.
   * DebugContainerDialog does all of it. The container the action was started
   * from goes along on its own: the keyboard layer's ref has no place for it.
   */
  async function debug(resource: ResourceRef): Promise<ActionResult> {
    const result = await dialogStore.showCustomDialog<{ containerName: string }>(
      'action.debug',
      { resource: toKeyboardRef(resource), container: resource.container }
    )

    if (!result) {
      return { success: false, cancelled: true }
    }

    return { success: true, async: true }
  }

  /**
   * Manage resource labels.
   * Shows LabelDialog for single or bulk label management.
   * Execution handled by ActionDialogs.vue via useBulkAction.
   */
  async function label(resources: ResourceRef[]): Promise<ActionResult> {
    const keyboardRefs = resources.map(toKeyboardRef)

    const result = await dialogStore.showCustomDialog<{
      labels: Record<string, string>
      removeLabels: string[]
    }>('action.label', { resources: keyboardRefs })

    if (!result) {
      return { success: false, cancelled: true }
    }

    return { success: true, async: true }
  }

  return {
    deleteResource,
    scale,
    setImage,
    setEnv,
    affinity,
    debug,
    label,
  }
}
