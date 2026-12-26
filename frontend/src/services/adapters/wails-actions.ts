/**
 * wails-actions.ts — Action operations for WailsAdapter.
 * Standalone functions delegated from the main WailsAdapter class.
 * Includes: Node actions, CronJob actions, Workload actions, Bulk actions, Manifest ops.
 */

import { EventsOn } from '../../../wailsjs/runtime/runtime'
import {
  ExecuteNodeAction,
  CancelNodeAction,
  ExecuteCronJobAction,
  CancelCronJobAction,
  ExecuteJobAction,
  CancelJobAction,
  ExecuteBulkAction,
  CancelBulkAction,
  ExecuteWorkloadAction,
  CancelWorkloadAction,
  GetManifest,
  ApplyManifest,
  PatchResource,
  AddDebugContainer,
  GetResource,
  GetResourceSchema,
  ListResources,
} from '../../../wailsjs/go/backend/ScoutBackend'
import type {
  NodeActionRequest,
  NodeActionCallback,
  NodeStatusUpdate,
  JobSummary,
  CronJobActionRequest,
  CronJobActionCallback,
  CronJobStatusUpdate,
  JobActionRequest,
  JobActionCallback,
  JobStatusUpdate,
  GetManifestRequest,
  GetManifestResponse,
  ApplyManifestRequest,
  ApplyManifestResponse,
  PatchResourceRequest,
  PatchResourceResponse,
  AddDebugContainerRequest,
  AddDebugContainerResponse,
  GetResourceRequest,
  ResourceObject,
  ListResourcesRequest,
  ListResourcesResponse,
  ResourceSchemaRequest,
  ResourceSchemaResponse,
  WorkloadActionRequest,
  WorkloadActionCallback,
  WorkloadStatusUpdate,
  BulkActionRequest,
  BulkActionCallback,
} from './types-actions'
import { calculateNodeOperationTimeout } from './adapter-utils'
import { cancelListenersLater } from './wails-listeners'

// ─────────────────────────────────────────────────────────────────────────
// Node Actions
// ─────────────────────────────────────────────────────────────────────────

export function executeNodeAction(
  request: NodeActionRequest,
  onUpdate: NodeActionCallback,
  signal?: AbortSignal,
  onComplete?: () => void,
  onError?: (error: Error) => void
): void {
  console.log('[WailsAdapter] executeNodeAction called:', request)

  // Calculate timeouts based on operation type
  const operationTimeoutMs = calculateNodeOperationTimeout(request)
  const updateTimeoutMs = request.action === 'DRAIN' ? 60_000 : 15_000

  let operationTimer: ReturnType<typeof setTimeout> | null = null
  let updateTimer: ReturnType<typeof setTimeout> | null = null
  let abortHandler: (() => void) | null = null
  let completed = false

  const handleTimeout = (reason: string) => {
    if (completed) return
    console.warn(`[WailsAdapter] Node action timeout: ${reason}`)
    cleanup()
    onError?.(new Error(`Timeout: ${reason}`))
  }

  const resetUpdateTimer = () => {
    if (updateTimer) clearTimeout(updateTimer)
    updateTimer = setTimeout(() => handleTimeout('No updates received'), updateTimeoutMs)
  }

  // Cleanup function using cancel functions (not EventsOff). The channels are
  // shared by every node action: the listeners go one microtask later (the
  // summary / error handler runs this inside that channel's dispatch, which
  // would put them back — wails-listeners.ts) and `completed` makes the
  // handlers ignore anything in between.
  const cleanup = () => {
    if (completed) return
    completed = true
    if (operationTimer) clearTimeout(operationTimer)
    if (updateTimer) clearTimeout(updateTimer)
    cancelListenersLater(cancelStatus, cancelSummary, cancelError)
    // Remove abort listener to prevent leaks
    if (signal && abortHandler) {
      signal.removeEventListener('abort', abortHandler)
    }
  }

  // Start operation timer
  operationTimer = setTimeout(
    () => handleTimeout('Operation timeout'),
    operationTimeoutMs
  )

  // Set up event listeners with cancel functions
  const statusHandler = (status: NodeStatusUpdate) => {
    if (completed) return
    resetUpdateTimer() // Reset update timer on each status update
    onUpdate({ case: 'nodeStatus', value: status })
  }
  const summaryHandler = (summary: JobSummary) => {
    if (completed) return
    onUpdate({ case: 'summary', value: summary })
    cleanup()
    onComplete?.()
  }
  const errorHandler = (errorMsg: string) => {
    if (completed) return
    cleanup()
    onError?.(new Error(errorMsg))
  }

  const cancelStatus = EventsOn('node-action-status', statusHandler)
  const cancelSummary = EventsOn('node-action-summary', summaryHandler)
  const cancelError = EventsOn('node-action-error', errorHandler)

  // Start update timer after listeners are set up
  resetUpdateTimer()

  // Handle abort signal with proper cleanup
  if (signal) {
    abortHandler = () => {
      console.log('[WailsAdapter] Node action aborted')
      CancelNodeAction()
      cleanup()
    }
    signal.addEventListener('abort', abortHandler)
  }

  // Call Go backend

  ExecuteNodeAction({
    clusterId: request.clusterId,
    action: request.action,
    names: request.names,
    labelSelector: request.labelSelector,
    fieldSelector: request.fieldSelector,
    drainOptions: request.drainOptions
      ? {
          ignoreDaemonsets: request.drainOptions.ignoreDaemonsets ?? true,
          deleteEmptydirData: request.drainOptions.deleteEmptydirData ?? false,
          force: request.drainOptions.force ?? false,
          gracePeriodSeconds: request.drainOptions.gracePeriodSeconds ?? 30,
          timeoutSeconds: request.drainOptions.timeoutSeconds ?? 300,
          disableEviction: request.drainOptions.disableEviction ?? false,
        }
      : undefined,
    // eslint-disable-next-line @typescript-eslint/no-explicit-any -- Wails-generated types expect class instances
  } as any).catch((err: Error) => {
    console.error('[WailsAdapter] ExecuteNodeAction error:', err)
    cleanup()
    onError?.(err)
  })
}

// ============================================================
// Extended API: ActionService - Manifest Operations
// ============================================================

export async function getManifest(request: GetManifestRequest): Promise<GetManifestResponse> {
  const result = await GetManifest(
    request.clusterId,
    request.namespace ?? '',
    request.resourceType,
    request.name,
    request.format ?? 'yaml',
    request.exportMode ?? false
  )
  return {
    manifest: result.manifest,
    resourceVersion: result.resourceVersion,
  }
}

export async function applyManifest(request: ApplyManifestRequest): Promise<ApplyManifestResponse> {
  // mode threads the apply strategy to the Go binding, which maps it to
  // scoutv1.ApplyMode. Omitted → '' → Go defaults to SERVER_SIDE_APPLY (legacy SSA path).
  // `force` is still honored independently; it is no longer the only strategy lever.
  const result = await ApplyManifest(
    request.clusterId,
    request.manifest,
    request.dryRun ?? false,
    request.force ?? false,
    request.mode ?? '',
    request.fromExport ?? false,
    request.removeMissing ?? false,
    request.confirmed ?? [],
  )
  return {
    success: result.success,
    status: result.status,
    message: result.message ?? '',
    resourceVersion: result.resourceVersion,
    // Map results array from Go backend
    results: result.results ?? [],
    total: result.total ?? 0,
    successful: result.successful ?? 0,
    failed: result.failed ?? 0,
    unchanged: result.unchanged ?? 0,
    conflicts: result.conflicts ?? [], // aggregate field-ownership conflicts
  }
}

// Unary partial update via the backend PatchResource binding.
// A returned response = success; a thrown gRPC error = failure (no success flag).
export async function patchResource(request: PatchResourceRequest): Promise<PatchResourceResponse> {
  const result = await PatchResource(
    request.clusterId,
    request.namespace,
    request.resourceType,
    request.name,
    request.patchType, // string; Go maps via mapPatchType
    request.patch,
    request.dryRun ?? false,
  )
  return {
    object: (result.object ?? {}) as Record<string, unknown>,
    resourceVersion: result.resourceVersion,
  }
}

export async function addDebugContainer(request: AddDebugContainerRequest): Promise<AddDebugContainerResponse> {
  const result = await AddDebugContainer(
    request.clusterId,
    request.namespace,
    request.podName,
    request.image,
    request.targetContainer ?? '',
    request.profile, // string; Go maps it and refuses an unknown one
    request.lifetimeSeconds,
  )
  return {
    containerName: result.containerName,
    podUid: result.podUid,
    appliedProfile: result.appliedProfile,
  }
}

export async function getResource(request: GetResourceRequest): Promise<ResourceObject> {
  const result = await GetResource({
    clusterId: request.clusterId,
    namespace: request.namespace ?? '',
    resourceType: request.resourceType,
    name: request.name,
  })
  return { object: result?.object ?? {} }
}

/**
 * The schema of one kind. A Wails call cannot be aborted: the
 * backend bounds it with its own timeout and the caller drops a late answer.
 */
export async function getResourceSchema(request: ResourceSchemaRequest): Promise<ResourceSchemaResponse> {
  const result = await GetResourceSchema(request.clusterId, request.group, request.version, request.kind)
  return { schemaJson: result.schemaJson, definitionsJson: result.definitionsJson }
}

export async function listResources(
  request: ListResourcesRequest
): Promise<ListResourcesResponse> {
  const result = await ListResources({
    clusterId: request.clusterId,
    namespace: request.namespace ?? '',
    resourceType: request.resourceType,
    labelSelector: request.labelSelector ?? '',
    fieldSelector: request.fieldSelector ?? '',
    limit: request.limit ?? 0,
    continueToken: request.continueToken ?? '',
  })
  return {
    items: result?.items ?? [],
    continueToken: result?.continueToken,
  }
}

// ─────────────────────────────────────────────────────────────────────────
// CronJob Actions
// ─────────────────────────────────────────────────────────────────────────

export function executeCronJobAction(
  request: CronJobActionRequest,
  onUpdate: CronJobActionCallback,
  signal?: AbortSignal,
  onComplete?: () => void,
  onError?: (error: Error) => void
): void {
  // A session of its own: the groups of one selection (a namespace each) run
  // at once, and their events and cancels must not mix. No time limit of its
  // own: Scout ends the stream, the caller stops it with signal.
  const sessionId = crypto.randomUUID()
  console.log('[WailsAdapter] executeCronJobAction called:', request.action, 'session:', sessionId)

  let completed = false
  let abortHandler: (() => void) | undefined
  const cleanup = () => {
    if (completed) return
    completed = true
    // A finished action leaves nothing on a signal that may live on
    if (abortHandler) signal?.removeEventListener('abort', abortHandler)
    // Deferred removal: the summary / error handler runs this inside its own
    // channel's dispatch, which would put the listener back (wails-listeners.ts)
    cancelListenersLater(cancelStatus, cancelSummary, cancelError)
  }

  const statusHandler = (status: CronJobStatusUpdate) => {
    if (completed) return
    onUpdate({ case: 'cronjobStatus', value: status })
  }
  const summaryHandler = (summary: JobSummary) => {
    if (completed) return
    onUpdate({ case: 'summary', value: summary })
    cleanup()
    onComplete?.()
  }
  const errorHandler = (errorMsg: string) => {
    if (completed) return
    cleanup()
    onError?.(new Error(errorMsg))
  }

  const cancelStatus = EventsOn(`cronjob-action-status:${sessionId}`, statusHandler)
  const cancelSummary = EventsOn(`cronjob-action-summary:${sessionId}`, summaryHandler)
  const cancelError = EventsOn(`cronjob-action-error:${sessionId}`, errorHandler)

  // Abort stops the operation in Scout too: the backend cancels this session
  // (even when the cancel overtakes the Execute below).
  if (signal) {
    if (signal.aborted) {
      cleanup()
      return
    }
    abortHandler = () => {
      console.log('[WailsAdapter] CronJob action aborted, session:', sessionId)
      cleanup()
      void CancelCronJobAction(sessionId)
    }
    signal.addEventListener('abort', abortHandler, { once: true })
  }

  ExecuteCronJobAction({
    sessionId,
    clusterId: request.clusterId,
    namespace: request.namespace,
    action: request.action,
    names: request.names,
    triggerOptions: request.triggerOptions
      ? {
          jobNamePrefix: request.triggerOptions.jobNamePrefix,
          annotations: request.triggerOptions.annotations,
        }
      : undefined,
    // eslint-disable-next-line @typescript-eslint/no-explicit-any -- Wails-generated types expect class instances
  } as any).catch((err: Error) => {
    console.error('[WailsAdapter] ExecuteCronJobAction error:', err)
    cleanup()
    onError?.(err)
  })
}

// ─────────────────────────────────────────────────────────────────────────
// Job Actions
// ─────────────────────────────────────────────────────────────────────────

export function executeJobAction(
  request: JobActionRequest,
  onUpdate: JobActionCallback,
  signal?: AbortSignal,
  onComplete?: () => void,
  onError?: (error: Error) => void
): void {
  // A session of its own, as executeCronJobAction: the groups of one
  // selection run at once; no time limit of its own.
  const sessionId = crypto.randomUUID()
  console.log('[WailsAdapter] executeJobAction called:', request.action, 'session:', sessionId)

  let completed = false
  let abortHandler: (() => void) | undefined
  const cleanup = () => {
    if (completed) return
    completed = true
    if (abortHandler) signal?.removeEventListener('abort', abortHandler)
    // Deferred removal: the summary / error handler runs this inside its own
    // channel's dispatch, which would put the listener back (wails-listeners.ts)
    cancelListenersLater(cancelStatus, cancelSummary, cancelError)
  }

  const statusHandler = (status: JobStatusUpdate) => {
    if (completed) return
    onUpdate({ case: 'jobStatus', value: status })
  }
  const summaryHandler = (summary: JobSummary) => {
    if (completed) return
    onUpdate({ case: 'summary', value: summary })
    cleanup()
    onComplete?.()
  }
  const errorHandler = (errorMsg: string) => {
    if (completed) return
    cleanup()
    onError?.(new Error(errorMsg))
  }

  const cancelStatus = EventsOn(`job-action-status:${sessionId}`, statusHandler)
  const cancelSummary = EventsOn(`job-action-summary:${sessionId}`, summaryHandler)
  const cancelError = EventsOn(`job-action-error:${sessionId}`, errorHandler)

  // Abort stops the operation in Scout too: the backend cancels this session
  // (even when the cancel overtakes the Execute below).
  if (signal) {
    if (signal.aborted) {
      cleanup()
      return
    }
    abortHandler = () => {
      console.log('[WailsAdapter] Job action aborted, session:', sessionId)
      cleanup()
      void CancelJobAction(sessionId)
    }
    signal.addEventListener('abort', abortHandler, { once: true })
  }

  ExecuteJobAction({
    sessionId,
    clusterId: request.clusterId,
    namespace: request.namespace,
    action: request.action,
    names: request.names,
    retriggerOptions: request.retriggerOptions
      ? {
          jobNamePrefix: request.retriggerOptions.jobNamePrefix,
          annotations: request.retriggerOptions.annotations,
        }
      : undefined,
    // eslint-disable-next-line @typescript-eslint/no-explicit-any -- Wails-generated types expect class instances
  } as any).catch((err: Error) => {
    console.error('[WailsAdapter] ExecuteJobAction error:', err)
    cleanup()
    onError?.(err)
  })
}

// ============================================================
// ActionService - Bulk Operations (Delete, Label)
// ============================================================

export function executeBulkAction(
  request: BulkActionRequest,
  callback: BulkActionCallback
): () => void {
  // Generate unique session ID for event routing (prevents collision on parallel operations)
  const sessionId = crypto.randomUUID()
  console.log('[WailsAdapter] executeBulkAction called:', request.actionType, 'session:', sessionId)

  // Track if we've received completion
  let completed = false
  // Listeners are being removed (deferred, see cleanup): ignore late events
  let cleaned = false

  // Get namespace from first resource for updates
  const defaultNamespace = request.resources[0]?.namespace ?? ''

  // Set up session-specific event listeners
  const statusHandler = (status: { resourceName: string; status: string; errorMessage?: string }) => {
    if (cleaned) return
    const success = status.status === 'SUCCESS'
    callback({
      resourceName: status.resourceName,
      resourceNamespace: defaultNamespace,
      success,
      message: status.errorMessage ?? '',
      completed: false,
      totalCount: request.resources.length,
      processedCount: 0,
    })
  }

  const summaryHandler = (summary: JobSummary) => {
    if (cleaned) return
    completed = true
    callback({
      resourceName: '',
      resourceNamespace: '',
      success: summary.failed === 0,
      message: summary.failed > 0 ? `${summary.failed} failed` : '',
      completed: true,
      totalCount: summary.totalTargets,
      processedCount: summary.successful + summary.failed,
    })
    cleanup()
  }

  const errorHandler = (errorMsg: string) => {
    if (cleaned) return
    console.error('[WailsAdapter] Bulk action error:', errorMsg)
    if (!completed) {
      callback({
        resourceName: '',
        resourceNamespace: '',
        success: false,
        message: errorMsg,
        completed: true,
        totalCount: request.resources.length,
        processedCount: 0,
        error: errorMsg,
      })
    }
    cleanup()
  }

  // Subscribe to session-specific events
  const cancelStatus = EventsOn(`bulk-action-status:${sessionId}`, statusHandler)
  const cancelSummary = EventsOn(`bulk-action-summary:${sessionId}`, summaryHandler)
  const cancelError = EventsOn(`bulk-action-error:${sessionId}`, errorHandler)

  // Deferred removal: the summary / error handler runs this inside its own
  // channel's dispatch, which would put the listener back (wails-listeners.ts)
  const cleanup = () => {
    if (cleaned) return
    cleaned = true
    cancelListenersLater(cancelStatus, cancelSummary, cancelError)
  }

  // Get first resource for namespace/resourceType (assuming single group from useBulkAction)
  const firstResource = request.resources[0]
  const namespace = firstResource?.namespace ?? ''
  const resourceType = firstResource?.resourceType ?? ''
  const names = request.resources.map((r: { name: string }) => r.name)

  // Call Go backend with sessionId for event routing

  ExecuteBulkAction({
    sessionId,
    clusterId: request.clusterId,
    namespace,
    resourceType,
    actionType: request.actionType,
    names,
    deleteParams: request.deleteParams,
    labelParams: request.labelParams,
    // eslint-disable-next-line @typescript-eslint/no-explicit-any -- Wails-generated types expect class instances
  } as any).catch((err: Error) => {
    console.error('[WailsAdapter] ExecuteBulkAction error:', err)
    errorHandler(err.message)
  })

  // Return cancel function
  return () => {
    console.log('[WailsAdapter] Cancelling bulk action, session:', sessionId)
    cleanup()
    CancelBulkAction(sessionId)
  }
}

// ============================================================
// ActionService - Workload Operations
// ============================================================

export function executeWorkloadAction(
  request: WorkloadActionRequest,
  onUpdate: WorkloadActionCallback,
  signal?: AbortSignal,
  onComplete?: () => void,
  onError?: (error: Error) => void
): void {
  // Generate unique session ID for event routing (prevents collision on parallel operations)
  const sessionId = crypto.randomUUID()
  console.log('[WailsAdapter] executeWorkloadAction called:', request.action, 'session:', sessionId)

  // Listeners are being removed (deferred, see cleanup): ignore late events
  let cleaned = false
  let abortHandler: (() => void) | undefined

  // Set up session-specific event listeners
  const statusHandler = (status: WorkloadStatusUpdate) => {
    if (cleaned) return
    onUpdate({ case: 'workloadStatus', value: status })
  }
  const summaryHandler = (summary: JobSummary) => {
    if (cleaned) return
    onUpdate({ case: 'summary', value: summary })
    cleanup()
    onComplete?.()
  }
  const errorHandler = (errorMsg: string) => {
    if (cleaned) return
    cleanup()
    onError?.(new Error(errorMsg))
  }

  // Subscribe to session-specific events
  const cancelStatus = EventsOn(`workload-action-status:${sessionId}`, statusHandler)
  const cancelSummary = EventsOn(`workload-action-summary:${sessionId}`, summaryHandler)
  const cancelError = EventsOn(`workload-action-error:${sessionId}`, errorHandler)

  // Deferred removal: the summary / error handler runs this inside its own
  // channel's dispatch, which would put the listener back (wails-listeners.ts)
  const cleanup = () => {
    if (cleaned) return
    cleaned = true
    // A finished action leaves nothing on a signal that may live on
    if (abortHandler) signal?.removeEventListener('abort', abortHandler)
    cancelListenersLater(cancelStatus, cancelSummary, cancelError)
  }

  // An operation aborted before it started never reaches the backend.
  if (signal?.aborted) {
    cleanup()
    return
  }

  // Abort stops the operation in Scout too: the backend cancels the stream of
  // this session, and Scout starts no further workload.
  if (signal) {
    abortHandler = () => {
      console.log('[WailsAdapter] Workload action aborted, session:', sessionId)
      cleanup()
      void CancelWorkloadAction(sessionId)
    }
    signal.addEventListener('abort', abortHandler, { once: true })
  }

  // Call Go backend with sessionId for event routing. Sent at once, before any
  // Cancel of this session; the backend keeps a Cancel it handles first
  // (each Wails call runs on its own goroutine) for the Execute it raced.
  ExecuteWorkloadAction({
    sessionId,
    clusterId: request.clusterId,
    namespace: request.namespace,
    workloadType: request.workloadType,
    action: request.action,
    names: request.names,
    scaleParams: request.scaleParams,
    setImageParams: request.setImageParams,
    setEnvParams: request.setEnvParams,
    suspendParams: request.suspendParams,
    resumeParams: request.resumeParams,
    // eslint-disable-next-line @typescript-eslint/no-explicit-any -- Wails-generated types expect class instances
  } as any).catch((err: Error) => {
    console.error('[WailsAdapter] ExecuteWorkloadAction error:', err)
    cleanup()
    onError?.(err)
  })
}
