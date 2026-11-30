/**
 * grpcWeb-mappers-actions.ts — Action proto-to-frontend type transformations.
 * Bulk, Node, CronJob, Job, and Workload action mappers.
 * All functions are stateless — they only transform data between proto and frontend types.
 */

import { timestampDate } from '@bufbuild/protobuf/wkt'

// Proto types
import {
  NodeActionRequest_ActionType,
  NodeStatusUpdate_Status,
  CronJobActionRequest_ActionType,
  CronJobStatusUpdate_Status,
  JobActionRequest_ActionType,
  JobStatusUpdate_Status,
  WorkloadType as ProtoWorkloadType,
  WorkloadActionType as ProtoWorkloadActionType,
  WorkloadStatusUpdate_Status,
  WorkloadStatusUpdate_Change,
  type BulkActionUpdate as ProtoBulkUpdate,
  type NodeActionUpdate as ProtoNodeActionUpdate,
  type NodeStatusUpdate as ProtoNodeStatusUpdate,
  type JobSummary as ProtoJobSummary,
  type CronJobActionUpdate as ProtoCronJobActionUpdate,
  type CronJobStatusUpdate as ProtoCronJobStatusUpdate,
  type JobActionUpdate as ProtoJobActionUpdate,
  type JobStatusUpdate as ProtoJobStatusUpdate,
  type WorkloadActionUpdate as ProtoWorkloadActionUpdate,
  type WorkloadStatusUpdate as ProtoWorkloadStatusUpdate,
} from '@/gen/scout/v1/action_pb.js'

// Frontend types
import type {
  NodeStatusUpdate,
  JobSummary,
  CronJobStatusUpdate,
  JobStatusUpdate,
  WorkloadActionRequest,
  WorkloadChange,
  WorkloadStatusUpdate,
} from './types-actions'

// ============================================================
// Bulk Action Mappers
// ============================================================

export function mapBulkActionType(type: string): number {
  switch (type) {
    case 'DELETE':
      return 0
    case 'LABEL':
      return 1
    case 'ANNOTATE':
      return 2
    default:
      return 0
  }
}

/**
 * @param namespace - the namespace of the request. A bulk request targets one
 *   namespace (the caller groups by it) and TargetStatusUpdate carries none, so
 *   per-resource updates take the request's — as the Wails adapter does — and a
 *   caller can match an update to its namespaced resource.
 */
export function mapBulkActionUpdate(update: ProtoBulkUpdate, namespace = ''): {
  resourceName: string
  resourceNamespace: string
  success: boolean
  message: string
  completed: boolean
  totalCount: number
  processedCount: number
} {
  // BulkActionUpdate is oneof: targetStatus or summary
  if (update.update.case === 'targetStatus') {
    const status = update.update.value
    return {
      resourceName: status.resourceName,
      resourceNamespace: namespace,
      success: status.status === 2, // 0=PENDING, 1=IN_PROGRESS, 2=SUCCESS, 3=FAILED
      message: status.errorMessage || '',
      completed: false,
      totalCount: 0,
      processedCount: 0,
    }
  } else if (update.update.case === 'summary') {
    const summary = update.update.value
    return {
      resourceName: '',
      resourceNamespace: '',
      success: summary.failed === 0,
      message: `Completed: ${summary.successful} success, ${summary.failed} failed`,
      completed: true,
      totalCount: summary.totalTargets,
      processedCount: summary.successful + summary.failed,
    }
  }
  return {
    resourceName: '',
    resourceNamespace: '',
    success: false,
    message: 'Unknown update type',
    completed: false,
    totalCount: 0,
    processedCount: 0,
  }
}

// ============================================================
// Node Action Mappers
// ============================================================

export function mapNodeActionType(type: string): NodeActionRequest_ActionType {
  switch (type) {
    case 'CORDON':
      return NodeActionRequest_ActionType.CORDON
    case 'UNCORDON':
      return NodeActionRequest_ActionType.UNCORDON
    case 'DRAIN':
      return NodeActionRequest_ActionType.DRAIN
    default:
      return NodeActionRequest_ActionType.CORDON
  }
}

export function mapNodeActionUpdate(
  update: ProtoNodeActionUpdate
): { case: 'nodeStatus'; value: NodeStatusUpdate } | { case: 'summary'; value: JobSummary } | null {
  if (update.update.case === 'nodeStatus') {
    const status = update.update.value
    return {
      case: 'nodeStatus',
      value: mapNodeStatusUpdate(status),
    }
  } else if (update.update.case === 'summary') {
    const summary = update.update.value
    return {
      case: 'summary',
      value: mapJobSummary(summary),
    }
  }
  return null
}

function mapNodeStatusUpdate(status: ProtoNodeStatusUpdate): NodeStatusUpdate {
  const statusMap: Record<NodeStatusUpdate_Status, string> = {
    [NodeStatusUpdate_Status.PENDING]: 'PENDING',
    [NodeStatusUpdate_Status.IN_PROGRESS]: 'IN_PROGRESS',
    [NodeStatusUpdate_Status.SUCCESS]: 'SUCCESS',
    [NodeStatusUpdate_Status.FAILED]: 'FAILED',
  }
  return {
    nodeName: status.nodeName,
    status: (statusMap[status.status] || 'PENDING') as NodeStatusUpdate['status'],
    podsToEvict: status.podsToEvict,
    podsEvicted: status.podsEvicted,
    podNames: status.podNames,
    errorMessage: status.errorMessage || undefined,
    timestamp: status.timestamp ? timestampDate(status.timestamp) : undefined,
  }
}

function mapJobSummary(summary: ProtoJobSummary): JobSummary {
  return {
    totalTargets: summary.totalTargets,
    successful: summary.successful,
    failed: summary.failed,
    failedTargets: summary.failedTargets,
    startedAt: summary.startedAt ? timestampDate(summary.startedAt) : new Date(),
    completedAt: summary.completedAt ? timestampDate(summary.completedAt) : new Date(),
  }
}

// ============================================================
// CronJob Action Mappers
// ============================================================

export function mapCronJobActionType(type: string): CronJobActionRequest_ActionType {
  switch (type) {
    case 'SUSPEND':
      return CronJobActionRequest_ActionType.SUSPEND
    case 'RESUME':
      return CronJobActionRequest_ActionType.RESUME
    case 'TRIGGER':
      return CronJobActionRequest_ActionType.TRIGGER
    default:
      return CronJobActionRequest_ActionType.SUSPEND
  }
}

export function mapCronJobActionUpdate(
  update: ProtoCronJobActionUpdate
): { case: 'cronjobStatus'; value: CronJobStatusUpdate } | { case: 'summary'; value: JobSummary } | null {
  if (update.update.case === 'cronjobStatus') {
    const status = update.update.value
    return {
      case: 'cronjobStatus',
      value: mapCronJobStatusUpdate(status),
    }
  } else if (update.update.case === 'summary') {
    const summary = update.update.value
    return {
      case: 'summary',
      value: mapJobSummary(summary),
    }
  }
  return null
}

function mapCronJobStatusUpdate(status: ProtoCronJobStatusUpdate): CronJobStatusUpdate {
  const statusMap: Record<CronJobStatusUpdate_Status, string> = {
    [CronJobStatusUpdate_Status.PENDING]: 'PENDING',
    [CronJobStatusUpdate_Status.IN_PROGRESS]: 'IN_PROGRESS',
    [CronJobStatusUpdate_Status.SUCCESS]: 'SUCCESS',
    [CronJobStatusUpdate_Status.FAILED]: 'FAILED',
  }
  return {
    cronjobName: status.cronjobName,
    status: (statusMap[status.status] || 'PENDING') as CronJobStatusUpdate['status'],
    createdJobName: status.createdJobName || undefined,
    createdJobUid: status.createdJobUid || undefined,
    errorMessage: status.errorMessage || undefined,
    timestamp: status.timestamp ? timestampDate(status.timestamp) : undefined,
  }
}

// ============================================================
// Job Action Mappers
// ============================================================

export function mapJobActionType(type: string): JobActionRequest_ActionType {
  switch (type) {
    case 'RETRIGGER':
      return JobActionRequest_ActionType.RETRIGGER
    default:
      return JobActionRequest_ActionType.ACTION_TYPE_UNSPECIFIED
  }
}

export function mapJobActionUpdate(
  update: ProtoJobActionUpdate
): { case: 'jobStatus'; value: JobStatusUpdate } | { case: 'summary'; value: JobSummary } | null {
  if (update.update.case === 'jobStatus') {
    return { case: 'jobStatus', value: mapJobStatusUpdate(update.update.value) }
  } else if (update.update.case === 'summary') {
    return { case: 'summary', value: mapJobSummary(update.update.value) }
  }
  return null
}

function mapJobStatusUpdate(status: ProtoJobStatusUpdate): JobStatusUpdate {
  const statusMap: Record<JobStatusUpdate_Status, string> = {
    [JobStatusUpdate_Status.PENDING]: 'PENDING',
    [JobStatusUpdate_Status.IN_PROGRESS]: 'IN_PROGRESS',
    [JobStatusUpdate_Status.SUCCESS]: 'SUCCESS',
    [JobStatusUpdate_Status.FAILED]: 'FAILED',
  }
  return {
    sourceJobName: status.sourceJobName,
    status: (statusMap[status.status] || 'PENDING') as JobStatusUpdate['status'],
    createdJobName: status.createdJobName || undefined,
    createdJobUid: status.createdJobUid || undefined,
    errorMessage: status.errorMessage || undefined,
    timestamp: status.timestamp ? timestampDate(status.timestamp) : undefined,
  }
}

// ============================================================
// Workload Action Mappers
// ============================================================

export function mapWorkloadType(type: string): ProtoWorkloadType {
  switch (type) {
    case 'DEPLOYMENT':
      return ProtoWorkloadType.DEPLOYMENT
    case 'STATEFULSET':
      return ProtoWorkloadType.STATEFULSET
    case 'DAEMONSET':
      return ProtoWorkloadType.DAEMONSET
    case 'REPLICASET':
      return ProtoWorkloadType.REPLICASET
    default:
      return ProtoWorkloadType.DEPLOYMENT
  }
}

export function mapWorkloadActionType(type: string): ProtoWorkloadActionType {
  switch (type) {
    case 'SCALE':
      return ProtoWorkloadActionType.SCALE
    case 'RESTART':
      return ProtoWorkloadActionType.RESTART
    case 'SET_IMAGE':
      return ProtoWorkloadActionType.SET_IMAGE
    case 'SET_ENV':
      return ProtoWorkloadActionType.SET_ENV
    case 'SUSPEND':
      return ProtoWorkloadActionType.SUSPEND
    case 'RESUME':
      return ProtoWorkloadActionType.RESUME
    default:
      // Never another action in its place (it used to become SCALE)
      throw new Error(`Unknown workload action: ${type}`)
  }
}

export function buildWorkloadParams(
  request: WorkloadActionRequest
): { case: 'scale'; value: { replicas: number } }
  | { case: 'image'; value: { containerName: string; image: string } }
  | { case: 'env'; value: { containerName: string; envVars: Array<{ name: string; value: string }>; removeVars: string[] } }
  | { case: 'suspend'; value: { requireRecord: boolean } }
  | { case: 'resume'; value: { defaultReplicas?: number } }
  | { case: undefined; value: undefined } {
  if (request.suspendParams) {
    return { case: 'suspend' as const, value: { requireRecord: request.suspendParams.requireRecord ?? false } }
  }
  if (request.resumeParams) {
    // An unset default stays unset: a workload with nothing recorded is left as it is
    return { case: 'resume' as const, value: { defaultReplicas: request.resumeParams.defaultReplicas } }
  }
  if (request.scaleParams) {
    return {
      case: 'scale' as const,
      value: { replicas: request.scaleParams.replicas },
    }
  }
  if (request.setImageParams) {
    return {
      case: 'image' as const,
      value: {
        containerName: request.setImageParams.containerName,
        image: request.setImageParams.image,
      },
    }
  }
  if (request.setEnvParams) {
    return {
      case: 'env' as const,
      value: {
        containerName: request.setEnvParams.containerName,
        envVars: request.setEnvParams.envVars.map((e) => ({
          name: e.name,
          value: e.value,
        })),
        removeVars: request.setEnvParams.removeVars,
      },
    }
  }
  // RESTART has no params
  return { case: undefined, value: undefined }
}

export function mapWorkloadActionUpdate(
  update: ProtoWorkloadActionUpdate
): { case: 'workloadStatus'; value: WorkloadStatusUpdate } | { case: 'summary'; value: JobSummary } | null {
  if (update.update.case === 'workloadStatus') {
    const status = update.update.value
    return {
      case: 'workloadStatus',
      value: mapWorkloadStatusUpdate(status),
    }
  } else if (update.update.case === 'summary') {
    const summary = update.update.value
    return {
      case: 'summary',
      value: mapJobSummary(summary),
    }
  }
  return null
}

function mapWorkloadStatusUpdate(status: ProtoWorkloadStatusUpdate): WorkloadStatusUpdate {
  const statusMap: Record<WorkloadStatusUpdate_Status, string> = {
    [WorkloadStatusUpdate_Status.PENDING]: 'PENDING',
    [WorkloadStatusUpdate_Status.IN_PROGRESS]: 'IN_PROGRESS',
    [WorkloadStatusUpdate_Status.SUCCESS]: 'SUCCESS',
    [WorkloadStatusUpdate_Status.FAILED]: 'FAILED',
  }
  return {
    workloadName: status.workloadName,
    status: (statusMap[status.status] || 'PENDING') as WorkloadStatusUpdate['status'],
    currentReplicas: status.currentReplicas || undefined,
    targetReplicas: status.targetReplicas || undefined,
    errorMessage: status.errorMessage || undefined,
    timestamp: status.timestamp ? timestampDate(status.timestamp) : undefined,
    ...(status.status === WorkloadStatusUpdate_Status.SUCCESS
      ? { note: status.note || undefined, change: CHANGE_NAMES[status.change] }
      : {}),
  }
}

/**
 * A SUCCESS's change as the Wails transport names it: the proto value without
 * its CHANGE_ prefix (protobuf-es already drops it from the enum's names)
 */
const CHANGE_NAMES: Record<WorkloadStatusUpdate_Change, WorkloadChange> = {
  [WorkloadStatusUpdate_Change.APPLIED]: 'APPLIED',
  [WorkloadStatusUpdate_Change.NONE]: 'NONE',
  [WorkloadStatusUpdate_Change.UNRECORDED]: 'UNRECORDED',
}

