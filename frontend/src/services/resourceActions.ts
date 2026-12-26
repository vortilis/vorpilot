/**
 * Resource Actions Service
 *
 * Dispatches actions for Kubernetes resources.
 * Used by keyboard shortcuts, toolbar buttons, and context menu.
 *
 * Actions:
 * - Panel actions: logs, exec, describe (open in BottomPanel)
 * - Routed views: logs, exec, yaml (full-screen)
 * - Clipboard: copy YAML
 * - Dialogs: edit, delete, view YAML (resourceActions-dialogs.ts)
 * - Workload: restart, port-forward (resourceActions-workload.ts)
 * - Workload: suspend, resume (resourceActions-suspend.ts)
 * - Node: cordon, uncordon, drain (resourceActions-node.ts)
 * - CronJob: trigger, suspend, resume (resourceActions-cronjob.ts)
 * - Namespace: suspendNamespace, resumeNamespace (resourceActions-namespace.ts)
 *
 * ═══════════════════════════════════════════════════════════════════════════
 * ACTION DISPATCHER CONTRACT
 * ═══════════════════════════════════════════════════════════════════════════
 *
 * This file contains executeActionById() - the SINGLE SOURCE OF TRUTH for
 * action execution. Both keyboard and toolbar buttons MUST use this function.
 *
 * When adding a new action:
 * 1. Define hotkey in hotkeyRegistry.ts (id, keys, label, etc.)
 * 2. Add handler mapping in executeActionById() below
 * 3. Implement method in the appropriate resourceActions-*.ts file
 *
 * Action ID format: 'action.<name>' (e.g., 'action.logs', 'action.delete')
 *
 * File structure:
 * - resourceActions-types.ts: ActionResult, ActionContext, ResourceRef
 * - resourceActions-dialogs.ts: delete, scale, setImage, setEnv, affinity, debug, label
 * - resourceActions-cronjob.ts: trigger, suspend, resume
 * - resourceActions-node.ts: cordon, uncordon, drain
 * - resourceActions-workload.ts: restart, portForward
 * - resourceActions-suspend.ts: suspendWorkload, resumeWorkload
 * - resourceActions.ts (this file): setup, navigation actions, dispatcher
 * ═══════════════════════════════════════════════════════════════════════════
 */

import { useBottomPanelStore, type ResourceRef } from '@/stores/bottomPanelStore'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useNotificationStore } from '@/stores/notificationStore'
import { useNodeAction } from '@/composables/useNodeAction'
import { useCronJobAction } from '@/composables/useCronJobAction'
import { useJobAction } from '@/composables/useJobAction'
import { useWorkloadAction } from '@/composables/useWorkloadAction'
import { useRouter } from 'vue-router'
import { useScoutClient } from '@/services/scoutClient'
import type { ResourceRef as KeyboardResourceRef } from '@/composables/keyboard/types'

// Re-export types for backward compatibility
export type { ResourceRef, ActionResult } from './resourceActions-types'

// Import action factories
import type { ActionContext } from './resourceActions-types'
import { createDialogActions } from './resourceActions-dialogs'
import { createCronJobActions } from './resourceActions-cronjob'
import { createJobActions } from './resourceActions-job'
import { createNodeActions } from './resourceActions-node'
import { createWorkloadActions } from './resourceActions-workload'
import { createSuspendActions } from './resourceActions-suspend'
import { createNamespaceActions } from './resourceActions-namespace'
import { useNamespaceAction } from '@/composables/namespace'
import { buildResourcePath } from '@/stores/contextStore'

/**
 * Composable for resource actions.
 * Call in component setup to get action methods.
 */
export function useResourceActions() {
  const panelStore = useBottomPanelStore()
  const dialogStore = useActionDialogsStore()
  const notifications = useNotificationStore()
  const nodeAction = useNodeAction()
  const cronJobAction = useCronJobAction()
  const jobAction = useJobAction()
  const workloadAction = useWorkloadAction()
  const namespaceAction = useNamespaceAction()
  const router = useRouter()
  const scoutClient = useScoutClient()

  // ─────────────────────────────────────────────────────────────────────────
  // Helper: Convert ResourceRef to KeyboardResourceRef for useNodeAction
  // ─────────────────────────────────────────────────────────────────────────

  function toKeyboardRef(ref: ResourceRef): KeyboardResourceRef {
    return {
      uid: '', // Not needed for node actions
      name: ref.name,
      namespace: ref.namespace || undefined,
      resourceType: ref.kind,
      clusterId: ref.clusterId,
      replicas: ref.replicas,
    }
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Action Factories (bound to shared context)
  // ─────────────────────────────────────────────────────────────────────────

  const baseCtx: ActionContext = { dialogStore, notifications, toKeyboardRef }

  const { deleteResource, scale, setImage, setEnv, affinity, debug, label } = createDialogActions(baseCtx)

  const { triggerCronJob, suspendCronJob, resumeCronJob } = createCronJobActions({
    ...baseCtx,
    cronJobAction,
    router,
  })

  const { retriggerJob } = createJobActions({
    ...baseCtx,
    jobAction,
    router,
  })

  const { cordon, uncordon, drain } = createNodeActions({
    ...baseCtx,
    nodeAction,
  })

  const { restart, portForward } = createWorkloadActions({
    ...baseCtx,
    workloadAction,
  })

  const { suspendWorkload, resumeWorkload } = createSuspendActions({
    ...baseCtx,
    workloadAction,
  })

  const { suspendNamespace, resumeNamespace } = createNamespaceActions({
    ...baseCtx,
    namespaceAction,
  })

  // ─────────────────────────────────────────────────────────────────────────
  // Panel Actions
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Open logs panel for resource
   */
  function openLogs(resource: ResourceRef) {
    try {
      panelStore.openLogsTab(resource)
      return { success: true }
    } catch (error) {
      return {
        success: false,
        message: error instanceof Error ? error.message : 'Failed to open logs',
      }
    }
  }

  /**
   * Navigate to logs view (routed, full-screen)
   */
  function navigateToLogs(resource: ResourceRef) {
    const path = buildResourcePath({
      clusterId: resource.clusterId,
      resourceType: resource.kind,
      name: resource.name,
      namespace: resource.namespace,
      suffix: 'logs',
    })
    router.push(path)
    return { success: true }
  }

  /**
   * Navigate to exec view (routed, full-screen)
   */
  function navigateToExec(resource: ResourceRef) {
    router.push({
      name: 'exec',
      params: {
        cluster: resource.clusterId,
        resourceType: resource.kind,
        name: resource.name,
      },
      query: {
        ns: resource.namespace,
        container: resource.container,
      },
    })
    return { success: true }
  }

  /**
   * Navigate to file browser view.
   * If multiple containers, shows ContainerSelectDialog first.
   */
  async function navigateToFileBrowser(resource: ResourceRef) {
    try {
      // Fetch pod manifest to get container list (including init containers)
      const response = await scoutClient.getManifest?.({
        clusterId: resource.clusterId,
        namespace: resource.namespace ?? '',
        name: resource.name,
        resourceType: 'pods',
        format: 'json',
      })

      // manifest is returned as JSON string, parse it
      const manifest = response?.manifest ? JSON.parse(response.manifest) : null

      // Build containers list with isInit flag
      interface ContainerInfo { name: string; isInit: boolean }
      const regularContainers: ContainerInfo[] = manifest?.spec?.containers?.map(
        (c: { name: string }) => ({ name: c.name, isInit: false })
      ) ?? []
      const initContainers: ContainerInfo[] = manifest?.spec?.initContainers?.map(
        (c: { name: string }) => ({ name: c.name, isInit: true })
      ) ?? []
      const allContainers = [...regularContainers, ...initContainers]

      if (allContainers.length === 0) {
        return { success: false, message: 'No containers found in pod' }
      }

      let selectedContainer: string

      // If single container: use it directly
      if (allContainers.length === 1) {
        selectedContainer = allContainers[0].name
      } else {
        // Multiple containers: show ContainerSelectDialog
        const result = await dialogStore.showCustomDialog<string>('action.fileBrowser', {
          podName: resource.name,
          containers: allContainers,
        })
        if (!result) {
          return { success: true, cancelled: true } // User cancelled
        }
        selectedContainer = result
      }

      // Navigate to FileBrowserView
      router.push({
        name: 'files',
        params: {
          cluster: resource.clusterId,
          resourceType: 'pods',
          name: resource.name,
        },
        query: {
          ns: resource.namespace,
          container: selectedContainer,
        },
      })

      return { success: true }
    } catch (error) {
      return {
        success: false,
        message: error instanceof Error ? error.message : 'Failed to open file browser',
      }
    }
  }

  /**
   * Open exec panel for container exec
   */
  function openExecPanel(resource: ResourceRef) {
    try {
      panelStore.openExecTab(resource)
      return { success: true }
    } catch (error) {
      return {
        success: false,
        message: error instanceof Error ? error.message : 'Failed to open exec panel',
      }
    }
  }

  /**
   * Open resource detail page (same navigation as Enter / table.open).
   * Used by toolbar Describe button.
   */
  function openDescribe(resource: ResourceRef) {
    const path = buildResourcePath({
      clusterId: resource.clusterId,
      resourceType: resource.kind,
      name: resource.name,
      namespace: resource.namespace,
    })
    router.push(path)
    return { success: true }
  }

  // ─────────────────────────────────────────────────────────────────────────
  // YAML Actions (Routed View)
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Open YAML viewer in routed view (full-screen, read-only)
   */
  function viewYaml(resource: ResourceRef) {
    const path = buildResourcePath({
      clusterId: resource.clusterId,
      resourceType: resource.kind,
      name: resource.name,
      namespace: resource.namespace,
      suffix: 'yaml',
    })
    router.push(path)
    return { success: true }
  }

  /**
   * Open YAML editor in routed view (full-screen, edit mode)
   */
  function editYaml(resource: ResourceRef) {
    const path = buildResourcePath({
      clusterId: resource.clusterId,
      resourceType: resource.kind,
      name: resource.name,
      namespace: resource.namespace,
      suffix: 'yaml',
      extraQuery: 'mode=edit',
    })
    router.push(path)
    return { success: true }
  }

  // ─────────────────────────────────────────────────────────────────────────
  // YAML Actions (Bottom Panel)
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Open YAML viewer in bottom panel (view mode)
   */
  function viewYamlPanel(resource: ResourceRef) {
    try {
      panelStore.openYamlTab(resource, 'view')
      return { success: true }
    } catch (error) {
      return {
        success: false,
        message: error instanceof Error ? error.message : 'Failed to open YAML panel',
      }
    }
  }

  /**
   * Open YAML editor in bottom panel (edit mode)
   */
  function editYamlPanel(resource: ResourceRef) {
    try {
      panelStore.openYamlTab(resource, 'edit')
      return { success: true }
    } catch (error) {
      return {
        success: false,
        message: error instanceof Error ? error.message : 'Failed to open YAML editor panel',
      }
    }
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Action Dispatcher
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Execute action by ID on resource(s).
   *
   * This is the SINGLE handler for all resource actions.
   * Used by both keyboard shortcuts and toolbar buttons.
   *
   * @param actionId - Action ID from hotkeyRegistry (e.g., 'action.logs')
   * @param targets - Target resources (single for most actions, multiple for bulk)
   * @returns ActionResult or Promise<ActionResult>
   *
   * IMPORTANT: When adding new action, also add entry in hotkeyRegistry.ts
   */
  function executeActionById(
    actionId: string,
    targets: ResourceRef[]
  ) {
    if (targets.length === 0) {
      return { success: false, message: 'No targets' }
    }

    // Single-target actions (use first target)
    const ref = targets[0]

    // Mapping: actionId → handler
    // Keep in sync with hotkeyRegistry.ts 'resource-action' context
    switch (actionId) {
      // ─── Panel Actions ───
      case 'action.logsPanel':
        return openLogs(ref)
      case 'action.execPanel':
        return openExecPanel(ref)
      case 'action.describe':
        return openDescribe(ref)
      case 'action.yamlPanel':
        return viewYamlPanel(ref)
      case 'action.editPanel':
        return editYamlPanel(ref)

      // ─── Routed View Actions ───
      case 'action.logs':
        return navigateToLogs(ref)
      case 'action.exec':
        return navigateToExec(ref)
      case 'action.fileBrowser':
        return navigateToFileBrowser(ref)
      case 'action.debug':
        return debug(ref)
      case 'action.yaml':
        return viewYaml(ref)
      case 'action.edit':
        return editYaml(ref)

      // ─── Port Forward ───
      case 'action.portForward':
        return portForward(ref)

      // ─── Bulk Actions (use all targets) ───
      case 'action.delete':
        return deleteResource(targets)
      case 'action.restart':
        return restart(targets)
      case 'action.label':
        return label(targets)

      // ─── Node Actions ───
      case 'action.cordon':
        return cordon(targets)
      case 'action.uncordon':
        return uncordon(targets)
      case 'action.drain':
        return drain(ref) // Single only

      // ─── CronJob Actions ───
      case 'action.trigger':
        return triggerCronJob(targets)
      case 'action.suspend':
        return suspendCronJob(targets)
      case 'action.resume':
        return resumeCronJob(targets)

      // ─── Job Actions ───
      case 'action.retrigger':
        return retriggerJob(targets)

      // ─── Workload Actions ───
      case 'action.scale':
        return scale(targets)
      case 'action.setImage':
        return setImage(ref)
      case 'action.setEnv':
        return setEnv(ref)
      case 'action.affinity':
        return affinity(ref)
      case 'action.suspendWorkload':
        return suspendWorkload(targets)
      case 'action.resumeWorkload':
        return resumeWorkload(targets)

      // ─── Namespace Actions ───
      case 'action.suspendNamespace':
        return suspendNamespace(targets)
      case 'action.resumeNamespace':
        return resumeNamespace(targets)

      default:
        console.warn(`[resourceActions] Unknown action: ${actionId}`)
        return { success: false, message: `Unknown action: ${actionId}` }
    }
  }

  return {
    // Panel
    openLogs,
    openExecPanel,
    openDescribe,

    // Exec (routed view)
    navigateToExec,

    // Logs (routed view)
    navigateToLogs,

    // File browser (routed view)
    navigateToFileBrowser,

    // YAML (routed view)
    viewYaml,
    editYaml,

    // YAML (bottom panel)
    viewYamlPanel,
    editYamlPanel,

    // Dialogs
    deleteResource,

    // Workload operations
    scale,
    setImage,
    setEnv,
    affinity,
    debug,
    label,
    restart,
    suspendWorkload,
    resumeWorkload,

    // API
    portForward,

    // Node actions
    cordon,
    uncordon,
    drain,

    // CronJob actions
    triggerCronJob,
    suspendCronJob,
    resumeCronJob,

    // Job actions
    retriggerJob,

    // Namespace actions
    suspendNamespace,
    resumeNamespace,

    // Dispatcher (for keyboard and toolbar)
    executeActionById,
  }
}
