/**
 * grpcWeb-actions.ts — Action and API operations for GrpcWebAdapter.
 * Standalone functions delegated from the main GrpcWebAdapter class.
 * Includes: Resource API, Manifest ops, Bulk/Node/CronJob/Workload actions.
 *
 * Each function receives the relevant gRPC client and activeStreams set as parameters.
 */

import type { Client } from '@connectrpc/connect'
import type { ApiService } from '@/gen/scout/v1/api_pb.js'
import type { ActionService, DeployPreview as ProtoDeployPreview } from '@/gen/scout/v1/action_pb.js'

import { calculateNodeOperationTimeout } from './adapter-utils'
import {
  mapBulkActionType,
  mapBulkActionUpdate,
  mapNodeActionType,
  mapNodeActionUpdate,
  mapCronJobActionType,
  mapCronJobActionUpdate,
  mapJobActionType,
  mapJobActionUpdate,
  mapWorkloadType,
  mapWorkloadActionType,
  buildWorkloadParams,
  mapWorkloadActionUpdate,
} from './grpcWeb-mappers-actions'
import { ApplyManifestResponse_Status, ApplyMode as ProtoApplyMode, DebugProfile as ProtoDebugProfile } from '@/gen/scout/v1/action_pb.js'
import type {
  GetResourceRequest,
  ResourceObject,
  ListResourcesRequest,
  ListResourcesResponse,
  ResourceSchemaRequest,
  ResourceSchemaResponse,
  GetManifestRequest,
  GetManifestResponse,
  ApplyManifestRequest,
  ApplyManifestResponse,
  PatchResourceRequest,
  PatchResourceResponse,
  AddDebugContainerRequest,
  AddDebugContainerResponse,
  DebugProfile,
  DeployPreview,
  FieldConflict,
  FieldCause,
  BulkActionRequest,
  BulkActionCallback,
  NodeActionRequest,
  NodeActionCallback,
  CronJobActionRequest,
  CronJobActionCallback,
  JobActionRequest,
  JobActionCallback,
  WorkloadActionRequest,
  WorkloadActionCallback,
} from './types-actions'

// ============================================================
// Resource API (ApiService)
// ============================================================

export async function getResource(
  client: Client<typeof ApiService>,
  request: GetResourceRequest,
  signal?: AbortSignal
): Promise<ResourceObject> {
  const response = await client.getResource({
    resource: {
      clusterId: request.clusterId,
      namespace: request.namespace,
      resourceType: request.resourceType,
      name: request.name,
    },
  }, { signal })
  return {
    object: response.object ? (response.object as Record<string, unknown>) : {},
  }
}

/** The schema of one kind; signal aborts the HTTP request. */
export async function getResourceSchema(
  client: Client<typeof ApiService>,
  request: ResourceSchemaRequest,
  signal?: AbortSignal
): Promise<ResourceSchemaResponse> {
  const response = await client.getResourceSchema(
    { clusterId: request.clusterId, group: request.group, version: request.version, kind: request.kind },
    { signal }
  )
  return { schemaJson: response.schemaJson, definitionsJson: response.definitionsJson }
}

export async function listResources(
  client: Client<typeof ApiService>,
  request: ListResourcesRequest,
  signal?: AbortSignal
): Promise<ListResourcesResponse> {
  const response = await client.listResources({
    selector: {
      clusterId: request.clusterId,
      namespace: request.namespace,
      resourceType: request.resourceType,
      labelSelector: request.labelSelector ?? '',
      fieldSelector: request.fieldSelector ?? '',
    },
    limit: BigInt(request.limit ?? 0),
    continueToken: request.continueToken ?? '',
  }, { signal })
  return {
    items: response.objects.map((obj) => obj as Record<string, unknown>),
    continueToken: response.continueToken || undefined,
  }
}

// ============================================================
// Manifest Operations (ActionService)
// ============================================================

export async function getManifest(
  client: Client<typeof ActionService>,
  request: GetManifestRequest
): Promise<GetManifestResponse> {
  const response = await client.getManifest({
    resource: {
      clusterId: request.clusterId,
      namespace: request.namespace,
      resourceType: request.resourceType,
      name: request.name,
    },
    format: request.format === 'json' ? 1 : 0, // 0=YAML, 1=JSON
    export: request.exportMode ?? false,
  })
  return {
    manifest: response.manifest,
    resourceVersion: response.resourceVersion,
  }
}

// Apply strategy → the generated proto enum. Omitted or ''
// means SSA (as on the Wails path); an unknown mode throws instead of falling
// back to SSA, so a CREATE can never become a patch of an existing object.
const applyModeMap: Record<string, ProtoApplyMode> = {
  SERVER_SIDE_APPLY: ProtoApplyMode.SERVER_SIDE_APPLY,
  UPDATE: ProtoApplyMode.UPDATE,
  CREATE: ProtoApplyMode.CREATE,
}
export function mapApplyMode(mode: string | undefined): ProtoApplyMode {
  const mapped = applyModeMap[mode || 'SERVER_SIDE_APPLY']
  if (mapped === undefined) throw new Error(`Unknown apply mode: ${mode}`)
  return mapped
}

// Per-field causes of a validation refusal; undefined when none, as
// the Wails path (which omits the key).
function mapFieldErrors(
  causes: { field: string; message: string; type: string }[] | undefined
): FieldCause[] | undefined {
  if (!causes || causes.length === 0) return undefined
  return causes.map((c) => ({ field: c.field, message: c.message, type: c.type }))
}

// Proto enum PatchResourceRequest.PatchType { MERGE = 0, JSON = 1 }.
const patchTypeMap: Record<string, number> = { MERGE: 0, JSON: 1 }
export function mapPatchType(patchType: string): number {
  return patchTypeMap[patchType] ?? 0
}

/** The API server's warnings of a document; none → undefined, as the Wails path. */
function mapWarnings(warnings: string[] | undefined): string[] | undefined {
  if (!warnings || warnings.length === 0) return undefined
  return [...warnings]
}

// Map proto FieldConflict[] → TS FieldConflict[] (camelCase fieldPath/manager).
function mapConflicts(
  cs: { fieldPath: string; manager: string }[] | undefined
): FieldConflict[] {
  return (cs ?? []).map((c) => ({ fieldPath: c.fieldPath, manager: c.manager }))
}

/** A document's preview as plain data, as the Wails path sends it. Replica counts are int64 on the wire. */
function mapDeployPreview(p: ProtoDeployPreview | undefined): DeployPreview | undefined {
  if (!p) return undefined
  return {
    digest: p.digest,
    removedFields: [...p.removedFields],
    removedOmitted: p.removedOmitted,
    changedLists: p.changedLists.map(({ path, from, to }) => ({ path, from, to })),
    replicas: p.replicas && { from: Number(p.replicas.from), to: Number(p.replicas.to) },
    keptFields: p.keptFields.map(({ manager, count, paths }) => ({ manager, count, paths: [...paths] })),
    overriddenFields: [...p.overriddenFields],
    overriddenOmitted: p.overriddenOmitted,
  }
}

export async function applyManifest(
  client: Client<typeof ActionService>,
  request: ApplyManifestRequest
): Promise<ApplyManifestResponse> {
  const response = await client.applyManifest({
    clusterId: request.clusterId,
    manifest: request.manifest,
    dryRun: request.dryRun ?? false,
    force: request.force ?? false,
    mode: mapApplyMode(request.mode), // apply strategy
    fromExport: request.fromExport ?? false,
    removeMissing: request.removeMissing ?? false,
    confirmed: request.confirmed ?? [],
  })
  // status: SUCCESS=0, FAILED=1, UNCHANGED=2 (uppercase to match TypeScript types)
  const statusMap: Record<number, string> = {
    0: 'SUCCESS',
    1: 'FAILED',
    2: 'UNCHANGED',
  }
  // action: UNSPECIFIED=0, CREATED=1, UPDATED=2, UNCHANGED=3
  const actionMap: Record<number, string> = {
    0: 'ACTION_UNSPECIFIED',
    1: 'CREATED',
    2: 'UPDATED',
    3: 'UNCHANGED',
  }
  const success = response.status !== ApplyManifestResponse_Status.FAILED
  return {
    success,
    status: statusMap[response.status] ?? 'FAILED',
    message: response.errorMessage || (success ? 'Applied successfully' : 'Apply failed'),
    resourceVersion: response.resourceVersion,
    // Map results array
    results: response.results.map(r => ({
      documentIndex: r.documentIndex,
      apiVersion: r.apiVersion,
      kind: r.kind,
      name: r.name,
      namespace: r.namespace,
      status: statusMap[r.status] ?? 'FAILED',
      errorMessage: r.errorMessage,
      resourceVersion: r.resourceVersion,
      action: actionMap[r.action] ?? 'ACTION_UNSPECIFIED',
      conflicts: mapConflicts(r.conflicts), // per-doc conflicts
      reason: r.reason || undefined, // proto3 '' (no status) → undefined, as the Wails path
      fieldErrors: mapFieldErrors(r.fieldErrors),
      warnings: mapWarnings(r.warnings),
      warningsOmitted: r.warningsOmitted || undefined, // proto3 0 → undefined, as the Wails path
      preview: mapDeployPreview(r.preview),
    })),
    total: response.total,
    successful: response.successful,
    failed: response.failed,
    unchanged: response.unchanged,
    conflicts: mapConflicts(response.conflicts), // aggregate conflicts
  }
}

// Unary partial update: returns { object, resourceVersion } only.
// The proto patch field is bytes → encode the TS patch string; the response.object is a
// google.protobuf.Struct rendered as a plain JsonObject by Connect-ES (no .toJson() needed).
export async function patchResource(
  client: Client<typeof ActionService>,
  request: PatchResourceRequest
): Promise<PatchResourceResponse> {
  const response = await client.patchResource({
    resource: {
      clusterId: request.clusterId,
      namespace: request.namespace,
      resourceType: request.resourceType,
      name: request.name,
    },
    patchType: mapPatchType(request.patchType),
    patch: new TextEncoder().encode(request.patch), // proto patch is bytes
    dryRun: request.dryRun ?? false,
  })
  return {
    object: (response.object ?? {}) as Record<string, unknown>,
    resourceVersion: response.resourceVersion,
  }
}

/** Total on purpose: a new profile does not compile until it has a proto value. */
const DEBUG_PROFILES: Record<DebugProfile, ProtoDebugProfile> = {
  automatic: ProtoDebugProfile.AUTOMATIC,
  general: ProtoDebugProfile.GENERAL,
  baseline: ProtoDebugProfile.BASELINE,
  restricted: ProtoDebugProfile.RESTRICTED,
  networkAdmin: ProtoDebugProfile.NETWORK_ADMIN,
}

export async function addDebugContainer(
  client: Client<typeof ActionService>,
  request: AddDebugContainerRequest
): Promise<AddDebugContainerResponse> {
  const response = await client.addDebugContainer({
    clusterId: request.clusterId,
    namespace: request.namespace,
    podName: request.podName,
    image: request.image,
    targetContainer: request.targetContainer ?? '',
    profile: DEBUG_PROFILES[request.profile],
    lifetimeSeconds: request.lifetimeSeconds,
  })
  const applied = (Object.keys(DEBUG_PROFILES) as DebugProfile[]).find(p => DEBUG_PROFILES[p] === response.appliedProfile)
  return {
    containerName: response.containerName,
    podUid: response.podUid,
    appliedProfile: applied ?? request.profile,
  }
}

// ============================================================
// Bulk Actions (ActionService - streaming)
// ============================================================

export function executeBulkAction(
  client: Client<typeof ActionService>,
  activeStreams: Set<AbortController>,
  request: BulkActionRequest,
  callback: BulkActionCallback
): () => void {
  const abortController = new AbortController()
  activeStreams.add(abortController)

  const firstResource = request.resources[0]

  ;(async () => {
    try {
      for await (const update of client.executeBulkAction(
        {
          clusterId: request.clusterId,
          namespace: firstResource?.namespace ?? '',
          resourceType: firstResource?.resourceType ?? '',
          action: mapBulkActionType(request.actionType),
          targetSelector: {
            case: 'names',
            value: { names: request.resources.map((r) => r.name) },
          },
          // Extended params for workload operations
          labelParams: request.actionType === 'LABEL' && request.labelParams
            ? {
                labels: request.labelParams.labels ?? {},
                removeLabels: request.labelParams.removeLabels ?? [],
              }
            : undefined,
          deleteParams: request.actionType === 'DELETE' && request.deleteParams
            ? {
                gracePeriodSeconds: BigInt(request.deleteParams.gracePeriodSeconds ?? 30),
                force: request.deleteParams.force ?? false,
              }
            : undefined,
        },
        { signal: abortController.signal }
      )) {
        callback(mapBulkActionUpdate(update, firstResource?.namespace ?? ''))
      }
    } catch (error) {
      if (!abortController.signal.aborted) {
        console.error('[GrpcWebAdapter] executeBulkAction error:', error)
        // The stream ended without a summary: say so, as the Wails adapter
        // does, instead of leaving the caller to its timeout.
        const message = error instanceof Error ? error.message : String(error)
        callback({
          resourceName: '',
          resourceNamespace: '',
          success: false,
          message,
          completed: true,
          totalCount: request.resources.length,
          processedCount: 0,
          error: message,
        })
      }
    } finally {
      activeStreams.delete(abortController)
    }
  })()

  return () => {
    abortController.abort()
    activeStreams.delete(abortController)
  }
}

// ============================================================
// Node Actions (ActionService - streaming + timeouts)
// ============================================================

export function executeNodeAction(
  client: Client<typeof ActionService>,
  activeStreams: Set<AbortController>,
  request: NodeActionRequest,
  onUpdate: NodeActionCallback,
  signal?: AbortSignal,
  onComplete?: () => void,
  onError?: (error: Error) => void
): void {
  const abortController = new AbortController()
  activeStreams.add(abortController)

  // Calculate timeouts based on operation type
  const operationTimeoutMs = calculateNodeOperationTimeout(request)
  const updateTimeoutMs = request.action === 'DRAIN' ? 60_000 : 15_000

  let operationTimer: ReturnType<typeof setTimeout> | null = null
  let updateTimer: ReturnType<typeof setTimeout> | null = null

  const handleTimeout = (reason: string) => {
    console.warn(`[GrpcWebAdapter] Node action timeout: ${reason}`)
    abortController.abort()
  }

  const resetUpdateTimer = () => {
    if (updateTimer) clearTimeout(updateTimer)
    updateTimer = setTimeout(() => handleTimeout('No updates received'), updateTimeoutMs)
  }

  const clearTimers = () => {
    if (operationTimer) clearTimeout(operationTimer)
    if (updateTimer) clearTimeout(updateTimer)
  }

  // Start operation timer
  operationTimer = setTimeout(
    () => handleTimeout('Operation timeout'),
    operationTimeoutMs
  )

  // Link external signal to our controller with cleanup
  let externalAbortHandler: (() => void) | null = null
  if (signal) {
    externalAbortHandler = () => abortController.abort()
    signal.addEventListener('abort', externalAbortHandler)
  }

  // Start update timer
  resetUpdateTimer()

  ;(async () => {
    try {
      for await (const update of client.executeNodeAction(
        {
          clusterId: request.clusterId,
          action: mapNodeActionType(request.action),
          targetSelector: request.names
            ? { case: 'names' as const, value: { names: request.names } }
            : request.labelSelector
              ? { case: 'labelSelector' as const, value: request.labelSelector }
              : request.fieldSelector
                ? { case: 'fieldSelector' as const, value: request.fieldSelector }
                : { case: undefined, value: undefined },
          drainOptions: request.drainOptions
            ? {
                ignoreDaemonsets: request.drainOptions.ignoreDaemonsets ?? true,
                deleteEmptydirData: request.drainOptions.deleteEmptydirData ?? false,
                force: request.drainOptions.force ?? false,
                gracePeriodSeconds: BigInt(request.drainOptions.gracePeriodSeconds ?? 30),
                timeoutSeconds: BigInt(request.drainOptions.timeoutSeconds ?? 300),
                disableEviction: request.drainOptions.disableEviction ?? false,
              }
            : undefined,
        },
        { signal: abortController.signal }
      )) {
        resetUpdateTimer() // Reset update timer on each update
        const mapped = mapNodeActionUpdate(update)
        if (mapped) {
          onUpdate(mapped)
        }
      }
      clearTimers()
      onComplete?.()
    } catch (error) {
      clearTimers()
      if (!abortController.signal.aborted) {
        console.error('[GrpcWebAdapter] executeNodeAction error:', error)
        onError?.(error instanceof Error ? error : new Error(String(error)))
      } else {
        // Timeout-triggered abort
        onError?.(new Error('Timeout: Operation was aborted'))
      }
    } finally {
      activeStreams.delete(abortController)
      // Remove abort listener to prevent leaks
      if (signal && externalAbortHandler) {
        signal.removeEventListener('abort', externalAbortHandler)
      }
    }
  })()
}

// ============================================================
// CronJob Actions (ActionService - streaming)
// ============================================================

/**
 * A CronJob action's stream. No time limit of its own: a bulk run over many
 * CronJobs takes as long as it takes, Scout ends the stream, and the caller
 * stops it with signal. An aborted stream reports nothing more.
 */
export function executeCronJobAction(
  client: Client<typeof ActionService>,
  activeStreams: Set<AbortController>,
  request: CronJobActionRequest,
  onUpdate: CronJobActionCallback,
  signal?: AbortSignal,
  onComplete?: () => void,
  onError?: (error: Error) => void
): void {
  if (signal?.aborted) return // aborted before it started: nothing is sent
  const abortController = new AbortController()
  activeStreams.add(abortController)

  // Link external signal to our controller with cleanup
  let externalAbortHandler: (() => void) | null = null
  if (signal) {
    externalAbortHandler = () => abortController.abort()
    signal.addEventListener('abort', externalAbortHandler)
  }

  ;(async () => {
    try {
      for await (const update of client.executeCronJobAction(
        {
          clusterId: request.clusterId,
          namespace: request.namespace,
          action: mapCronJobActionType(request.action),
          targetSelector: { case: 'names' as const, value: { names: request.names } },
          triggerOptions: request.triggerOptions
            ? {
                jobNamePrefix: request.triggerOptions.jobNamePrefix ?? '',
                annotations: request.triggerOptions.annotations ?? {},
              }
            : undefined,
        },
        { signal: abortController.signal }
      )) {
        if (abortController.signal.aborted) return
        const mapped = mapCronJobActionUpdate(update)
        if (mapped) {
          onUpdate(mapped)
        }
      }
      if (!abortController.signal.aborted) onComplete?.()
    } catch (error) {
      if (!abortController.signal.aborted) {
        console.error('[GrpcWebAdapter] executeCronJobAction error:', error)
        onError?.(error instanceof Error ? error : new Error(String(error)))
      }
    } finally {
      activeStreams.delete(abortController)
      // Remove abort listener to prevent leaks
      if (signal && externalAbortHandler) {
        signal.removeEventListener('abort', externalAbortHandler)
      }
    }
  })()
}

// ============================================================
// Job Actions (ActionService - streaming)
// ============================================================

/**
 * A Job action's stream; as executeCronJobAction: no time limit of its own,
 * stopped by signal, nothing reported once aborted.
 */
export function executeJobAction(
  client: Client<typeof ActionService>,
  activeStreams: Set<AbortController>,
  request: JobActionRequest,
  onUpdate: JobActionCallback,
  signal?: AbortSignal,
  onComplete?: () => void,
  onError?: (error: Error) => void
): void {
  if (signal?.aborted) return // aborted before it started: nothing is sent
  const abortController = new AbortController()
  activeStreams.add(abortController)

  // Link external signal to our controller with cleanup
  let externalAbortHandler: (() => void) | null = null
  if (signal) {
    externalAbortHandler = () => abortController.abort()
    signal.addEventListener('abort', externalAbortHandler)
  }

  ;(async () => {
    try {
      for await (const update of client.executeJobAction(
        {
          clusterId: request.clusterId,
          namespace: request.namespace,
          action: mapJobActionType(request.action),
          targetSelector: { case: 'names' as const, value: { names: request.names } },
          retriggerOptions: request.retriggerOptions
            ? {
                jobNamePrefix: request.retriggerOptions.jobNamePrefix ?? '',
                annotations: request.retriggerOptions.annotations ?? {},
              }
            : undefined,
        },
        { signal: abortController.signal }
      )) {
        if (abortController.signal.aborted) return
        const mapped = mapJobActionUpdate(update)
        if (mapped) {
          onUpdate(mapped)
        }
      }
      if (!abortController.signal.aborted) onComplete?.()
    } catch (error) {
      if (!abortController.signal.aborted) {
        console.error('[GrpcWebAdapter] executeJobAction error:', error)
        onError?.(error instanceof Error ? error : new Error(String(error)))
      }
    } finally {
      activeStreams.delete(abortController)
      // Remove abort listener to prevent leaks
      if (signal && externalAbortHandler) {
        signal.removeEventListener('abort', externalAbortHandler)
      }
    }
  })()
}

// ============================================================
// Workload Actions (ActionService - streaming)
// ============================================================

export function executeWorkloadAction(
  client: Client<typeof ActionService>,
  activeStreams: Set<AbortController>,
  request: WorkloadActionRequest,
  onUpdate: WorkloadActionCallback,
  signal?: AbortSignal,
  onComplete?: () => void,
  onError?: (error: Error) => void
): void {
  if (signal?.aborted) return // aborted before it started: nothing is sent
  const abortController = new AbortController()
  activeStreams.add(abortController)

  // Link external signal to our controller with cleanup
  let externalAbortHandler: (() => void) | null = null
  if (signal) {
    externalAbortHandler = () => abortController.abort()
    signal.addEventListener('abort', externalAbortHandler)
  }

  ;(async () => {
    try {
      // Build params oneof based on action type
      const params = buildWorkloadParams(request)

      for await (const update of client.executeWorkloadAction(
        {
          clusterId: request.clusterId,
          namespace: request.namespace,
          workloadType: mapWorkloadType(request.workloadType),
          action: mapWorkloadActionType(request.action),
          targetSelector: { case: 'names' as const, value: { names: request.names } },
          params,
        },
        { signal: abortController.signal }
      )) {
        if (abortController.signal.aborted) return
        const mapped = mapWorkloadActionUpdate(update)
        if (mapped) {
          onUpdate(mapped)
        }
      }
      if (!abortController.signal.aborted) onComplete?.()
    } catch (error) {
      if (!abortController.signal.aborted) {
        // Expected errors (permission denied, not found) - use warn instead of error
        console.warn('[GrpcWebAdapter] executeWorkloadAction:', error)
        onError?.(error instanceof Error ? error : new Error(String(error)))
      }
    } finally {
      activeStreams.delete(abortController)
      // Remove abort listener to prevent leaks
      if (signal && externalAbortHandler) {
        signal.removeEventListener('abort', externalAbortHandler)
      }
    }
  })()
}
