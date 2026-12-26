<script setup lang="ts">
/**
 * ActionDialogs - Global action dialogs container
 *
 * Renders all action-related dialogs based on store state:
 * - Generic confirmation dialog (for cordon, uncordon, delete, etc.)
 * - DrainConfirmDialog (drain options)
 * - DrainProgressDialog (drain progress)
 * - Notices (store.visibleNotice): one-button dialogs an operation queued,
 *   e.g. the API server's warnings after an apply. One at a time; OK, Enter,
 *   Esc or a click outside closes exactly that one. The local drain-close
 *   confirmation holds them while it is open.
 *
 * Mounted in App.vue to be available globally.
 */
import { computed, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useNodeAction, type DrainProgress } from '@/composables/useNodeAction'
import { useWorkloadAction } from '@/composables/useWorkloadAction'
import { useBulkAction } from '@/composables/useBulkAction'
import {
  bulkProgressUpdater,
  runWithBulkProgress as runUnderBulkProgress,
  workloadProgressUpdater,
} from '@/composables/bulkProgressRun'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import DrainConfirmDialog from '@/components/DrainConfirmDialog.vue'
import DrainProgressDialog from '@/components/DrainProgressDialog.vue'
import BulkProgressDialog, { type ItemProgress } from '@/components/BulkProgressDialog.vue'
import ScaleDialog from '@/components/ScaleDialog.vue'
import ResumeWorkloadsDialog from '@/components/ResumeWorkloadsDialog.vue'
import AffinityDialog from '@/features/resources/affinity/AffinityDialog.vue'
import DebugContainerDialog from '@/features/resources/debugContainer/DebugContainerDialog.vue'
import { RESUME_WORKLOADS_DIALOG } from '@/services/resourceActions-suspend'
import SetImageDialog from '@/components/SetImageDialog.vue'
import SetEnvDialog from '@/components/SetEnvDialog.vue'
import LabelDialog from '@/components/LabelDialog.vue'
import DeleteConfirmDialog from '@/components/DeleteConfirmDialog.vue'
import PortForwardDialog from '@/components/PortForwardDialog.vue'
import ContainerSelectDialog from '@/components/ContainerSelectDialog.vue'
import SuspendConfirmDialog from '@/components/SuspendConfirmDialog.vue'
import GitOpsWarningDialog from '@/components/GitOpsWarningDialog.vue'
import {
  usePortForwardStore,
  type CreateSessionParams,
  type PortForwardSession,
} from '@/stores/portForwardStore'
import {
  emptyStats,
  emptyGitOpsInfo,
  type SuspendStats,
  type SuspendOptions,
  type GitOpsInfo,
  type GitOpsChoice,
  type GitOpsDetectionResult,
} from '@/composables/namespace'
import type { DrainOptions } from '@/services/adapters/types'
import type { ResourceRef } from '@/composables/keyboard/types'
import type { DeployPreviewView } from '@/lib/deployPreview'
import { kubectlTargetOf } from '@/lib/kubectlEquivalent'
import { COMPARE_WITH_DIALOG, type CompareSide } from '@/lib/resourceCompare'
import CompareWithDialog from './CompareWithDialog.vue'

const router = useRouter()
const store = useActionDialogsStore()
const nodeAction = useNodeAction()
const workloadAction = useWorkloadAction()
const bulkAction = useBulkAction()

// ─────────────────────────────────────────────────────────────────────────────
// Generic Confirmation
// ─────────────────────────────────────────────────────────────────────────────

const confirmOpen = computed({
  get: () => store.isConfirmOpen,
  set: (value) => {
    if (!value) store.resolveConfirm('cancel')
  },
})

function handleConfirm(): void {
  store.resolveConfirm('confirm')
}

function handleConfirmSecondary(): void {
  store.resolveConfirm('secondary')
}

function handleConfirmCancel(): void {
  store.resolveConfirm('cancel')
}

// ─────────────────────────────────────────────────────────────────────────────
// Notices
// ─────────────────────────────────────────────────────────────────────────────

const visibleNotices = computed(() => (store.visibleNotice ? [store.visibleNotice] : []))

// ConfirmDialog emits update:open(false) for OK, Enter, Esc and a click
// outside alike — listening to it alone closes the notice exactly once.
function handleNoticeOpen(id: number, open: boolean): void {
  if (!open) store.dismissNotice(id)
}

// ─────────────────────────────────────────────────────────────────────────────
// Drain Dialog
// ─────────────────────────────────────────────────────────────────────────────

const drainDialogState = computed(() =>
  store.getCustomDialog<{ node: { name: string; clusterId: string } }>(
    'action.drain'
  )
)

const drainDialogOpen = computed({
  get: () => drainDialogState.value?.open ?? false,
  set: (value) => {
    if (!value) store.closeCustomDialog('action.drain')
  },
})

const drainNodeName = computed(
  () => drainDialogState.value?.context?.node?.name ?? ''
)

// Node ref for drain execution
const drainNodeRef = ref<{ name: string; clusterId: string } | null>(null)

function handleDrainConfirm(options: DrainOptions): void {
  const context = store.getDrainContext()
  if (!context) return

  // Store node ref for progress dialog
  drainNodeRef.value = {
    name: context.node.name,
    clusterId: context.node.clusterId,
  }

  // Close options dialog
  store.resolveCustomDialog('action.drain', options)

  // Show progress dialog
  store.showProgress('drain', {
    title: `Draining ${context.node.name}`,
    current: 0,
    total: 0,
  })

  // Start drain operation
  nodeAction.executeDrain(context.node, options)
}

function handleDrainCancel(): void {
  store.closeCustomDialog('action.drain')
}

// ─────────────────────────────────────────────────────────────────────────────
// Scale Dialog
// ─────────────────────────────────────────────────────────────────────────────

interface ScaleDialogContext {
  resources: ResourceRef[]
}

const scaleDialogState = computed(() =>
  store.getCustomDialog<ScaleDialogContext>('action.scale')
)

const scaleDialogOpen = computed({
  get: () => scaleDialogState.value?.open ?? false,
  set: (value) => {
    if (!value) store.closeCustomDialog('action.scale')
  },
})

const scaleResources = computed(() => scaleDialogState.value?.context?.resources ?? [])

/**
 * Run a bulk operation under the shared progress dialog (bulkProgressRun.ts);
 * the dialog shows its outcome, a failure is also logged.
 */
async function runWithBulkProgress(
  title: string,
  resources: ResourceRef[],
  run: (signal: AbortSignal) => Promise<unknown>
): Promise<void> {
  const result = await runUnderBulkProgress(store, title, resources, run)
  if (result.kind === 'failed') {
    console.error(`[ActionDialogs] ${title} error:`, result.error)
  }
}

const onWorkloadUpdate = workloadProgressUpdater(store)
const onBulkUpdate = bulkProgressUpdater(store)

async function handleScaleConfirm(replicas: number): Promise<void> {
  const resources = scaleResources.value
  if (resources.length === 0) return

  // Close dialog
  store.resolveCustomDialog('action.scale', { replicas })

  const title = resources.length > 1
    ? `Scaling ${resources.length} resources`
    : `Scaling ${resources[0].name}`
  await runWithBulkProgress(title, resources, (signal) =>
    workloadAction.executeScale(resources, replicas, onWorkloadUpdate, signal))
}

// ─────────────────────────────────────────────────────────────────────────────
// SetImage Dialog
// ─────────────────────────────────────────────────────────────────────────────

interface SetImageDialogContext {
  resource: ResourceRef
}

const setImageDialogState = computed(() =>
  store.getCustomDialog<SetImageDialogContext>('action.setImage')
)

const setImageDialogOpen = computed({
  get: () => setImageDialogState.value?.open ?? false,
  set: (value) => {
    if (!value) store.closeCustomDialog('action.setImage')
  },
})

const setImageResource = computed(() => setImageDialogState.value?.context?.resource)

async function handleSetImageConfirm(containerName: string, image: string): Promise<void> {
  const resource = setImageResource.value
  if (!resource) return

  // Close dialog
  store.resolveCustomDialog('action.setImage', { containerName, image })

  await runWithBulkProgress(`Updating image for ${resource.name}`, [resource], (signal) =>
    workloadAction.executeSetImage([resource], containerName, image, onWorkloadUpdate, signal))
}

// ─────────────────────────────────────────────────────────────────────────────
// Debug Container Dialog (runs and resolves itself; mounted per opening)
// ─────────────────────────────────────────────────────────────────────────────

const debugContext = computed(() =>
  store.getCustomDialog<{ resource: ResourceRef; container?: string }>('action.debug')?.context
)
const debugDialogKey = computed(() => {
  const { resource, container } = debugContext.value ?? {}
  return [resource?.clusterId, resource?.namespace, resource?.name, container].join('\u0000')
})

// ─────────────────────────────────────────────────────────────────────────────
// SetEnv Dialog
// ─────────────────────────────────────────────────────────────────────────────

interface SetEnvDialogContext {
  resource: ResourceRef
}

const setEnvDialogState = computed(() =>
  store.getCustomDialog<SetEnvDialogContext>('action.setEnv')
)

const setEnvDialogOpen = computed({
  get: () => setEnvDialogState.value?.open ?? false,
  set: (value) => {
    if (!value) store.closeCustomDialog('action.setEnv')
  },
})

const setEnvResource = computed(() => setEnvDialogState.value?.context?.resource)

async function handleSetEnvConfirm(
  containerName: string,
  envVars: Array<{ name: string; value: string }>,
  removeVars: string[]
): Promise<void> {
  const resource = setEnvResource.value
  if (!resource) return

  // Close dialog
  store.resolveCustomDialog('action.setEnv', { containerName, envVars, removeVars })

  await runWithBulkProgress(`Updating env for ${resource.name}`, [resource], (signal) =>
    workloadAction.executeSetEnv([resource], containerName, envVars, removeVars, onWorkloadUpdate, signal))
}

// ─────────────────────────────────────────────────────────────────────────────
// Label Dialog
// ─────────────────────────────────────────────────────────────────────────────

interface LabelDialogContext {
  resources: ResourceRef[]
}

const labelDialogState = computed(() =>
  store.getCustomDialog<LabelDialogContext>('action.label')
)

const labelDialogOpen = computed({
  get: () => labelDialogState.value?.open ?? false,
  set: (value) => {
    if (!value) store.closeCustomDialog('action.label')
  },
})

const labelResources = computed(() => labelDialogState.value?.context?.resources ?? [])

const labelResourceNames = computed(() => labelResources.value.map(r => r.name))

const labelFirstResource = computed(() => labelResources.value[0])
const labelKubectlTargets = computed(() => labelResources.value.map(kubectlTargetOf))

async function handleLabelConfirm(
  labels: Record<string, string>,
  removeLabels: string[]
): Promise<void> {
  const resources = labelResources.value
  if (resources.length === 0) return

  // Close dialog
  store.resolveCustomDialog('action.label', { labels, removeLabels })

  await runWithBulkProgress(`Labeling ${resources.length} resource(s)`, resources, (signal) =>
    bulkAction.executeLabel(resources, { labels, removeLabels }, onBulkUpdate, signal))
}

// ─────────────────────────────────────────────────────────────────────────────
// Delete Dialog
// ─────────────────────────────────────────────────────────────────────────────

interface DeleteDialogContext {
  resources: ResourceRef[]
}

const deleteDialogState = computed(() =>
  store.getCustomDialog<DeleteDialogContext>('action.delete')
)

const deleteDialogOpen = computed({
  get: () => deleteDialogState.value?.open ?? false,
  set: (value) => {
    if (!value) store.closeCustomDialog('action.delete')
  },
})

const deleteResources = computed(() => deleteDialogState.value?.context?.resources ?? [])
const deleteKubectlTargets = computed(() => deleteResources.value.map(kubectlTargetOf))

const deleteResourceNames = computed(() => deleteResources.value.map(r => r.name))

const deleteResourceType = computed(() => {
  const resources = deleteResources.value
  if (resources.length === 0) return ''
  // Use first resource's type, or 'resources' if mixed types
  const firstType = resources[0].resourceType
  const allSameType = resources.every(r => r.resourceType === firstType)
  return allSameType ? firstType : 'resources'
})

async function handleDeleteConfirm(options: { force: boolean }): Promise<void> {
  const resources = deleteResources.value
  if (resources.length === 0) return

  // Close dialog
  store.resolveCustomDialog('action.delete', options)

  const deleteParams = { force: options.force, gracePeriodSeconds: options.force ? 0 : undefined }
  await runWithBulkProgress(`Deleting ${resources.length} resource(s)`, resources, (signal) =>
    bulkAction.executeDelete(resources, deleteParams, onBulkUpdate, signal))
}

// ─────────────────────────────────────────────────────────────────────────────
// Port Forward Dialog
// ─────────────────────────────────────────────────────────────────────────────

interface PortForwardDialogContext {
  resource: ResourceRef
}

const portForwardDialogState = computed(() =>
  store.getCustomDialog<PortForwardDialogContext>('action.portForward')
)

const portForwardDialogOpen = computed({
  get: () => portForwardDialogState.value?.open ?? false,
  set: (value) => {
    if (!value) store.closeCustomDialog('action.portForward')
  },
})

const portForwardResource = computed(() => portForwardDialogState.value?.context?.resource)

async function createPortForwardSession(
  params: { targetPort: number; localPort: number },
): Promise<PortForwardSession> {
  const resource = portForwardResource.value
  if (!resource) throw new Error('Port-forward target is no longer available')
  const portForwardStore = usePortForwardStore()
  const request: CreateSessionParams = {
    clusterId: resource.clusterId,
    namespace: resource.namespace || '',
    targetType: resource.resourceType === 'pods' ? 'pod' : 'service',
    targetName: resource.name,
    targetPort: params.targetPort,
    localPort: params.localPort,
  }
  return portForwardStore.createSession(request)
}

function handlePortForwardConfirm(params: { targetPort: number; localPort: number }): void {
  store.resolveCustomDialog('action.portForward', params)
}

// ─────────────────────────────────────────────────────────────────────────────
// Compare With Dialog (the other side of a comparison)
// ─────────────────────────────────────────────────────────────────────────────

const compareWithDialogState = computed(() =>
  store.getCustomDialog<{ source: CompareSide }>(COMPARE_WITH_DIALOG)
)

const compareWithDialogOpen = computed({
  get: () => compareWithDialogState.value?.open ?? false,
  set: (value) => {
    if (!value) store.closeCustomDialog(COMPARE_WITH_DIALOG)
  },
})

// ─────────────────────────────────────────────────────────────────────────────
// File Browser (Container Select Dialog)
// ─────────────────────────────────────────────────────────────────────────────

interface FileBrowserDialogContext {
  podName: string
  containers: Array<{ name: string; isInit?: boolean }>
}

const fileBrowserDialogState = computed(() =>
  store.getCustomDialog<FileBrowserDialogContext>('action.fileBrowser')
)

const fileBrowserDialogOpen = computed({
  get: () => fileBrowserDialogState.value?.open ?? false,
  set: (value) => {
    if (!value) store.closeCustomDialog('action.fileBrowser')
  },
})

const fileBrowserPodName = computed(() => fileBrowserDialogState.value?.context?.podName ?? '')

const fileBrowserContainers = computed(() => fileBrowserDialogState.value?.context?.containers ?? [])

function handleFileBrowserSelect(container: string): void {
  store.resolveCustomDialog('action.fileBrowser', container)
}

function handleFileBrowserCancel(): void {
  store.closeCustomDialog('action.fileBrowser')
}

// ─────────────────────────────────────────────────────────────────────────────
// Drain Progress
// ─────────────────────────────────────────────────────────────────────────────

const drainProgressState = computed(() => store.getProgress('drain'))

const drainProgressOpen = computed({
  get: () => drainProgressState.value?.open ?? false,
  set: (value) => {
    if (!value && canCloseDrainProgress.value) {
      store.closeProgress('drain')
      drainNodeRef.value = null
    }
  },
})

// Map useNodeAction progress to DrainProgress for dialog
const drainProgress = computed<DrainProgress>(() => {
  const p = nodeAction.progress.value
  if (!p) {
    return {
      status: 'pending',
      podsToEvict: 0,
      podsEvicted: 0,
      remainingPods: [],
      evictedPods: [],
    }
  }
  return p
})

const drainProgressNodeName = computed(
  () => drainNodeRef.value?.name ?? ''
)

const canCloseDrainProgress = computed(() => {
  const status = drainProgress.value.status
  return status === 'completed' || status === 'error'
})

function handleDrainProgressCancel(): void {
  nodeAction.cancel()
}

function handleDrainProgressClose(): void {
  store.closeProgress('drain')
  drainNodeRef.value = null
}

// State for close confirmation dialog
const showCloseConfirm = ref(false)

// The close confirmation is local, not in the store: hold notices while it is
// open so one does not cover it.
let releaseCloseConfirmHold: (() => void) | null = null
watch(showCloseConfirm, (open) => {
  if (open) releaseCloseConfirmHold ??= store.holdNotices()
  else {
    releaseCloseConfirmHold?.()
    releaseCloseConfirmHold = null
  }
})
onUnmounted(() => releaseCloseConfirmHold?.())

/**
 * Handle request to close drain progress during active operation.
 * Shows confirmation dialog before closing.
 *
 * TODO: When Background Operations Center is implemented, this should
 * move the operation to background instead of showing confirmation.
 */
async function handleDrainProgressRequestClose(): Promise<void> {
  showCloseConfirm.value = true
}

function handleCloseConfirmYes(): void {
  showCloseConfirm.value = false
  // Close dialog - operation continues in background
  // TODO: Move to Background Operations Center for tracking
  store.closeProgress('drain')
  drainNodeRef.value = null
}

function handleCloseConfirmNo(): void {
  showCloseConfirm.value = false
}

// ─────────────────────────────────────────────────────────────────────────────
// Bulk Progress (scale, image, env, label, delete, cordon, CronJobs, ...)
// ─────────────────────────────────────────────────────────────────────────────

const bulkProgressState = computed(() => store.getBulkProgress('bulk'))

const bulkProgressOpen = computed({
  get: () => bulkProgressState.value?.open ?? false,
  set: (value) => {
    if (!value) {
      store.closeProgress('bulk')
    }
  },
})

const bulkProgressTitle = computed(() => bulkProgressState.value?.title ?? '')

const bulkProgressItems = computed<ItemProgress[]>(() => bulkProgressState.value?.items ?? [])
const bulkProgressCancelling = computed(() => bulkProgressState.value?.cancelling ?? false)

function handleBulkProgressClose(): void {
  store.closeProgress('bulk')
}

// Cancel stops an operation that can be stopped and keeps the dialog open
// to show what was done; one that cannot (it runs to its end in the
// background) just closes the dialog.
function handleBulkProgressCancel(): void {
  if (!store.cancelBulkProgress('bulk')) {
    store.closeProgress('bulk')
  }
}

// ─────────────────────────────────────────────────────────────────────────────
// Suspend Namespace Dialog
// ─────────────────────────────────────────────────────────────────────────────

interface SuspendDialogContext {
  namespace: string
  stats: SuspendStats
}

const suspendDialogState = computed(() =>
  store.getCustomDialog<SuspendDialogContext>('action.suspendNamespace')
)

const suspendDialogOpen = computed({
  get: () => suspendDialogState.value?.open ?? false,
  set: (value) => {
    if (!value) store.closeCustomDialog('action.suspendNamespace')
  },
})

const suspendNamespace = computed(() => suspendDialogState.value?.context?.namespace ?? '')
const suspendStats = computed(() => suspendDialogState.value?.context?.stats)

function handleSuspendConfirm(opts: SuspendOptions): void {
  store.resolveCustomDialog('action.suspendNamespace', opts)
}

// ─────────────────────────────────────────────────────────────────────────────
// GitOps Warning Dialog
// ─────────────────────────────────────────────────────────────────────────────

interface GitOpsWarningContext {
  namespace: string
  gitops: GitOpsInfo
  detectionIssues: GitOpsDetectionResult['detectionIssues']
}

const gitopsWarningState = computed(() =>
  store.getCustomDialog<GitOpsWarningContext>('action.gitopsWarning')
)

const gitopsWarningOpen = computed({
  get: () => gitopsWarningState.value?.open ?? false,
  set: (value) => {
    if (!value) store.closeCustomDialog('action.gitopsWarning')
  },
})

const gitopsWarningContext = computed(() => gitopsWarningState.value?.context)

function handleGitOpsChoice(choice: GitOpsChoice): void {
  store.resolveCustomDialog('action.gitopsWarning', choice)
}

// ─────────────────────────────────────────────────────────────────────────────
// Route Change Handler
// ─────────────────────────────────────────────────────────────────────────────

// Close dialogs on route change (except active drain progress). The notice
// queue is left alone: a notice reports what was already done, and the create
// form queues one right before it navigates to the created object.
router.afterEach(() => {
  // Don't close confirmation if it's open
  if (store.isConfirmOpen) {
    store.resolveConfirm('cancel')
  }

  // Don't close drain progress if drain is in progress
  if (!nodeAction.isExecuting.value) {
    store.closeProgress('drain')
  }

  // Close all custom dialogs
  store.closeCustomDialog('action.drain')
  store.closeCustomDialog('action.scale')
  store.closeCustomDialog(RESUME_WORKLOADS_DIALOG)
  store.closeCustomDialog('action.setImage')
  store.closeCustomDialog('action.setEnv')
  store.closeCustomDialog('action.affinity')
  store.closeCustomDialog('action.debug')
  store.closeCustomDialog('action.label')
  store.closeCustomDialog('action.delete')
  store.closeCustomDialog('action.portForward')
  store.closeCustomDialog('action.fileBrowser')
  store.closeCustomDialog('action.suspendNamespace')
  store.closeCustomDialog('action.gitopsWarning')
})
</script>

<template>
  <!-- Generic Confirmation Dialog -->
  <ConfirmDialog
    v-if="store.confirmState"
    v-model:open="confirmOpen"
    :title="store.confirmState.title"
    :message="store.confirmState.message"
    :resource-names="[...store.confirmState.resourceNames]"
    :notes="store.confirmState.notes ? [...store.confirmState.notes] : undefined"
    :confirm-label="store.confirmState.confirmLabel ?? 'Confirm'"
    :danger="store.confirmState.danger ?? false"
    :warning="store.confirmState.warning ?? false"
    :secondary-label="store.confirmState.secondaryLabel"
    :secondary-danger="store.confirmState.secondaryDanger ?? true"
    :wide="store.confirmState.wide ?? false"
    :enter-action="store.confirmState.enterAction"
    :checkbox-label="store.confirmState?.checkbox?.label"
    :checkbox-id="store.confirmState?.checkbox?.id"
    :checked="store.checkboxState"
    :kubectl-commands="store.confirmState.kubectlCommands ? [...store.confirmState.kubectlCommands] : undefined"
    :cluster-warnings="store.confirmState.clusterWarnings ? [...store.confirmState.clusterWarnings] : undefined"
    :deploy-preview="(store.confirmState.deployPreview as DeployPreviewView | undefined)"
    @update:checked="store.setCheckboxState"
    @confirm="handleConfirm"
    @secondary="handleConfirmSecondary"
    @cancel="handleConfirmCancel"
  />

  <!-- Notice: the head of the queue, one button (a list of one, so the
       handler closes the notice this dialog shows) -->
  <ConfirmDialog
    v-for="shown in visibleNotices"
    :key="shown.id"
    :open="true"
    :title="shown.title"
    :message="shown.message"
    :resource-names="[]"
    :cluster-warnings="shown.clusterWarnings ? [...shown.clusterWarnings] : undefined"
    confirm-label="OK"
    hide-cancel
    @update:open="handleNoticeOpen(shown.id, $event)"
  />

  <!-- Drain Confirm Dialog -->
  <DrainConfirmDialog
    v-if="drainDialogState"
    v-model:open="drainDialogOpen"
    :node-name="drainNodeName"
    @confirm="handleDrainConfirm"
    @cancel="handleDrainCancel"
  />

  <!-- Scale Dialog -->
  <ScaleDialog
    v-if="scaleDialogState && scaleResources.length > 0"
    v-model:open="scaleDialogOpen"
    :cluster-id="scaleResources[0].clusterId"
    :namespace="scaleResources[0].namespace || ''"
    :resource-type="scaleResources[0].resourceType"
    :resources="scaleResources"
    @confirm="handleScaleConfirm"
  />

  <!-- Resume Workloads Dialog (reads and resolves its own store entry) -->
  <ResumeWorkloadsDialog />
  <AffinityDialog />
  <DebugContainerDialog
    v-if="debugContext"
    :key="debugDialogKey"
    :resource="debugContext.resource"
    :container="debugContext.container"
  />

  <!-- SetImage Dialog -->
  <SetImageDialog
    v-if="setImageDialogState && setImageResource"
    v-model:open="setImageDialogOpen"
    :cluster-id="setImageResource.clusterId"
    :namespace="setImageResource.namespace || ''"
    :resource-type="setImageResource.resourceType"
    :resource-name="setImageResource.name"
    @confirm="handleSetImageConfirm"
  />

  <!-- SetEnv Dialog -->
  <SetEnvDialog
    v-if="setEnvDialogState && setEnvResource"
    v-model:open="setEnvDialogOpen"
    :cluster-id="setEnvResource.clusterId"
    :namespace="setEnvResource.namespace || ''"
    :resource-type="setEnvResource.resourceType"
    :resource-name="setEnvResource.name"
    @confirm="handleSetEnvConfirm"
  />

  <!-- Label Dialog -->
  <LabelDialog
    v-if="labelDialogState && labelFirstResource"
    v-model:open="labelDialogOpen"
    :cluster-id="labelFirstResource.clusterId"
    :namespace="labelFirstResource.namespace || ''"
    :resource-type="labelFirstResource.resourceType"
    :resource-names="labelResourceNames"
    :kubectl-targets="labelKubectlTargets"
    @confirm="handleLabelConfirm"
  />

  <!-- Delete Dialog -->
  <DeleteConfirmDialog
    v-if="deleteDialogState && deleteResources.length > 0"
    v-model:open="deleteDialogOpen"
    :resource-type="deleteResourceType"
    :resource-names="deleteResourceNames"
    :kubectl-targets="deleteKubectlTargets"
    @confirm="handleDeleteConfirm"
  />

  <!-- Port Forward Dialog -->
  <PortForwardDialog
    v-if="portForwardDialogState && portForwardResource"
    v-model:open="portForwardDialogOpen"
    :cluster-id="portForwardResource.clusterId"
    :namespace="portForwardResource.namespace || ''"
    :target-type="portForwardResource.resourceType === 'pods' ? 'pod' : 'service'"
    :target-name="portForwardResource.name"
    :create-session="createPortForwardSession"
    @confirm="handlePortForwardConfirm"
  />

  <!-- Compare With Dialog -->
  <CompareWithDialog
    v-if="compareWithDialogState?.context?.source"
    v-model:open="compareWithDialogOpen"
    :source="compareWithDialogState.context.source"
    @confirm="store.resolveCustomDialog(COMPARE_WITH_DIALOG, $event)"
  />

  <!-- Container Select Dialog (for file browser) -->
  <ContainerSelectDialog
    v-if="fileBrowserDialogState"
    v-model:open="fileBrowserDialogOpen"
    :pod-name="fileBrowserPodName"
    :containers="fileBrowserContainers"
    @select="handleFileBrowserSelect"
    @cancel="handleFileBrowserCancel"
  />

  <!-- Drain Progress Dialog -->
  <DrainProgressDialog
    v-if="drainProgressOpen"
    v-model:open="drainProgressOpen"
    :node-name="drainProgressNodeName"
    :progress="drainProgress"
    @cancel="handleDrainProgressCancel"
    @close="handleDrainProgressClose"
    @requestClose="handleDrainProgressRequestClose"
  />

  <!-- Close Confirmation Dialog (for closing drain during active operation) -->
  <ConfirmDialog
    v-if="showCloseConfirm"
    :open="showCloseConfirm"
    title="Close drain progress?"
    message="The drain operation will continue in the background. You won't be able to see progress or cancel from here."
    :resource-names="[drainProgressNodeName]"
    confirm-label="Close"
    :danger="false"
    @confirm="handleCloseConfirmYes"
    @cancel="handleCloseConfirmNo"
    @update:open="(v) => !v && handleCloseConfirmNo()"
  />

  <!-- Bulk Progress Dialog (Cordon/Uncordon/CronJob actions) -->
  <BulkProgressDialog
    v-if="bulkProgressOpen"
    v-model:open="bulkProgressOpen"
    :title="bulkProgressTitle"
    :items="bulkProgressItems"
    :cancelling="bulkProgressCancelling"
    :started-at="bulkProgressState?.startedAt"
    @close="handleBulkProgressClose"
    @cancel="handleBulkProgressCancel"
  />

  <!-- Suspend Namespace Dialog -->
  <SuspendConfirmDialog
    v-if="suspendDialogState"
    v-model:open="suspendDialogOpen"
    :namespace-name="suspendNamespace"
    :stats="suspendStats ?? emptyStats()"
    @confirm="handleSuspendConfirm"
    @cancel="store.closeCustomDialog('action.suspendNamespace')"
  />

  <!-- GitOps Warning Dialog -->
  <GitOpsWarningDialog
    v-if="gitopsWarningState"
    v-model:open="gitopsWarningOpen"
    :namespace="gitopsWarningContext?.namespace ?? ''"
    :gitops="gitopsWarningContext?.gitops ?? emptyGitOpsInfo()"
    :detection-issues="gitopsWarningContext?.detectionIssues ?? []"
    @close="handleGitOpsChoice"
  />
</template>
