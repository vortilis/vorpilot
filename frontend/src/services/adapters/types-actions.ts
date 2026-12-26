/**
 * types-actions.ts — Action and API operation types for Scout client adapters.
 * Resource API, manifest operations, bulk actions, node/cronjob/workload actions.
 */

// ============================================================
// Extended API Types
// ============================================================

// ApiService types
export interface GetResourceRequest {
  clusterId: string
  namespace: string
  resourceType: string
  name: string
}

export interface ResourceObject {
  object: Record<string, unknown>
}

export interface ListResourcesRequest {
  clusterId: string
  namespace: string
  resourceType: string
  labelSelector?: string
  fieldSelector?: string
  limit?: number
  continueToken?: string
}

export interface ListResourcesResponse {
  items: Record<string, unknown>[]
  continueToken?: string
  remainingItemCount?: number
}

/** Request of GetResourceSchema: the OpenAPI schema of one kind. */
export interface ResourceSchemaRequest {
  clusterId: string
  /** API group, '' for core. */
  group: string
  version: string
  kind: string
}

/**
 * Answer of GetResourceSchema: the kind schema and the components it reaches
 * ("#/components/schemas/<name>"), both JSON text. A thrown error — including
 * Unimplemented from an older hub — means "no schema": the form stays short.
 */
export interface ResourceSchemaResponse {
  schemaJson: string
  definitionsJson: string
}

// ============================================================
// Manifest Operations (ActionService)
// ============================================================

export interface GetManifestRequest {
  clusterId: string
  namespace: string
  resourceType: string
  name: string
  format?: 'yaml' | 'json'
  exportMode?: boolean
}

export interface GetManifestResponse {
  manifest: string
  /** For optimistic locking - store and compare before apply */
  resourceVersion: string
}

/**
 * Apply strategy. SSA = field-managed server-side apply; UPDATE = full PUT with
 * optimistic lock; CREATE = create only: an occupied name fails with
 * reason 'AlreadyExists' and the existing object is never changed. A hub that
 * predates CREATE answers with a non-CREATED action — callers check it.
 */
export type ApplyMode = 'SERVER_SIDE_APPLY' | 'UPDATE' | 'CREATE'

export interface ApplyManifestRequest {
  clusterId: string
  manifest: string
  namespace?: string
  dryRun?: boolean
  force?: boolean
  /** Apply strategy; omit → adapters default to SERVER_SIDE_APPLY. */
  mode?: ApplyMode
  /**
   * The manifest was read with exportMode (the editor's Clean view): UPDATE and
   * removeMissing then keep the annotations and the status that mode hides.
   */
  fromExport?: boolean
  /**
   * Server-side apply only: remove what we wrote before and the manifest no
   * longer has. A dry-run answers with a preview per document; a write takes
   * the ones the user agreed to in `confirmed` and writes no document that
   * would lose something else (reason 'PreviewOutdated').
   */
  removeMissing?: boolean
  confirmed?: ConfirmedPreview[]
}

/** The preview of one document the user agreed to. */
export interface ConfirmedPreview {
  documentIndex: number
  digest: string
}

/** What a removeMissing apply does to an object besides the manifest's values. Paths, never values. */
export interface DeployPreview {
  digest: string
  /** Fields that go, or go back to their default. */
  removedFields: string[]
  removedOmitted: number
  /** Lists written as a whole that get shorter. */
  changedLists: { path: string; from: number; to: number }[]
  /** spec.replicas goes back to its default: the manifest does not set it. */
  replicas?: { from: number; to: number }
  /** Fields the manifest lacks that stay; manager '' → no recorded owner. */
  keptFields: { manager: string; count: number; paths: string[] }[]
  /** Values the cluster changes. */
  overriddenFields: string[]
  overriddenOmitted: number
}

/** A per-field cause of a validation refusal (Invalid / BadRequest). */
export interface FieldCause {
  /** Kubernetes field path, e.g. "spec.template.spec.containers[0].image"; '' if not given. */
  field: string
  message: string
  /** metav1.CauseType, e.g. "FieldValueRequired". */
  type: string
}

/** A single field-ownership conflict reported by the server (SSA). */
export interface FieldConflict {
  /** e.g. "spec.replicas" */
  fieldPath: string
  /** owning field manager; empty string → render "another controller" (D5). */
  manager: string
}

export interface ApplyManifestResponse {
  success: boolean
  /** 'success' | 'unchanged' | 'failed' | 'partial_success' */
  status: string
  message: string
  /** New resourceVersion after apply */
  resourceVersion?: string
  /** Multi-document support: per-resource results */
  results?: ResourceApplyResult[]
  /** Total number of resources in manifest */
  total?: number
  /** Number of successfully applied resources */
  successful?: number
  /** Number of failed resources */
  failed?: number
  /** Number of unchanged resources */
  unchanged?: number
  /** Aggregate field-ownership conflicts. */
  conflicts?: FieldConflict[]
}

// ============================================================
// Multi-document Apply Results
// ============================================================

/** Action performed on resource (from Scout API) */
export type ResourceApplyAction = 'ACTION_UNSPECIFIED' | 'CREATED' | 'UPDATED' | 'UNCHANGED'

/** Result of applying single resource in multi-doc manifest */
export interface ResourceApplyResult {
  documentIndex: number
  apiVersion: string
  kind: string
  name: string
  namespace: string
  status: 'SUCCESS' | 'FAILED' | 'UNCHANGED' | string
  errorMessage?: string
  resourceVersion?: string
  /** Action: what operation was performed (CREATED, UPDATED, UNCHANGED) */
  action?: ResourceApplyAction | string
  /** Per-document field-ownership conflicts. */
  conflicts?: FieldConflict[]
  /**
   * Why a FAILED document failed — the Kubernetes metav1.StatusReason
   * ('Forbidden', 'NotFound', 'Invalid', 'Conflict', …). Decide on this, never
   * on errorMessage. Undefined when the error carries no Kubernetes status
   * (parse error, cancellation, connection). A webhook denial may come without
   * one, and 'Forbidden' also covers an exceeded quota and a namespace being
   * deleted.
   */
  reason?: string
  /** Per-field causes when reason is 'Invalid' / 'BadRequest'; undefined when none. */
  fieldErrors?: FieldCause[]
  /**
   * The API server's warnings for this document (Pod Security "warn",
   * deprecations, a policy or webhook that warns) — on a dry-run and a FAILED
   * document too. Server text: show it interpolated, never as HTML. At most 5
   * per document; undefined when none or when the hub predates the field.
   */
  warnings?: string[]
  /** How many further distinct warnings were left out; undefined when none. */
  warningsOmitted?: number
  /**
   * Of a removeMissing apply. Undefined when the hub could not work it out, or
   * predates removeMissing — then it removes nothing.
   */
  preview?: DeployPreview
}

/** Extended status for multi-doc applies */
export type ApplyStatus = 'SUCCESS' | 'FAILED' | 'UNCHANGED' | 'PARTIAL_SUCCESS'

// ============================================================
// PatchResource (RFC-7386 merge / RFC-6902 JSON patch)
// ============================================================

/** Patch strategy. MERGE = RFC-7386 JSON Merge Patch; JSON = RFC-6902 JSON Patch. */
export type PatchType = 'MERGE' | 'JSON'

export interface PatchResourceRequest {
  clusterId: string
  namespace: string
  resourceType: string
  name: string
  patchType: PatchType
  /** Minimal patch body — NEVER a full object. */
  patch: string
  dryRun?: boolean
}

/**
 * ONLY { object, resourceVersion }. No success/errorMessage.
 * Contract: a thrown error = failure; a returned response = success.
 */
export interface PatchResourceResponse {
  object: Record<string, unknown>
  resourceVersion: string
}

// ============================================================
// AddDebugContainer (ephemeral container of a running pod)
// ============================================================

/**
 * User and permissions of a debug container. 'automatic' is only asked for:
 * Scout answers with the one it ended up with. All but 'restricted' run as root.
 */
export type DebugProfile = 'automatic' | 'general' | 'baseline' | 'restricted' | 'networkAdmin'

export interface AddDebugContainerRequest {
  clusterId: string
  namespace: string
  podName: string
  image: string
  /** Shares this container's processes and ends when it restarts; none when undefined. */
  targetContainer?: string
  profile: DebugProfile
  /** 60 to 28800 (8 hours): the container then ends by itself. */
  lifetimeSeconds: number
}

/** The API server accepted the container; the kubelet still has to start it. */
export interface AddDebugContainerResponse {
  containerName: string
  /** A pod seen later under the same name with another UID is a replacement. */
  podUid: string
  appliedProfile: DebugProfile
}

// ============================================================
// Bulk Actions (ActionService)
// ============================================================

export type BulkActionType = 'DELETE' | 'LABEL' | 'ANNOTATE'

/** Parameters for DELETE bulk action */
export interface DeleteParams {
  force?: boolean
  gracePeriodSeconds?: number
}

/** Parameters for LABEL bulk action */
export interface LabelParams {
  labels: Record<string, string>  // add/update
  removeLabels: string[]          // remove by key
}

export interface BulkActionRequest {
  clusterId: string
  actionType: BulkActionType
  resources: Array<{
    namespace: string
    resourceType: string
    name: string
  }>
  labels?: Record<string, string>
  annotations?: Record<string, string>
  // Extended params for workload operations
  deleteParams?: DeleteParams
  labelParams?: LabelParams
}

export interface BulkActionUpdate {
  resourceName: string
  resourceNamespace: string
  success: boolean
  message: string
  completed: boolean
  totalCount: number
  processedCount: number
  /**
   * The resource type of the group the update belongs to, set by
   * useBulkAction (the adapters' updates do not carry it). Name + namespace
   * alone collide when one manifest names two kinds alike (a ServiceAccount
   * and a Pod both `vorp-shell-<id>`).
   */
  resourceType?: string
  /**
   * Set on the last update of a stream that ended with an error instead of a
   * summary (an unreachable cluster stops the whole operation); a cancelled
   * stream sends none. `completed` is true with it.
   */
  error?: string
}

export type BulkActionCallback = (update: BulkActionUpdate) => void

// ============================================================
// Node Actions Types (ActionService.ExecuteNodeAction)
// ============================================================

/** Action types for node operations */
export type NodeActionType = 'CORDON' | 'UNCORDON' | 'DRAIN'

/** Request for node action (matches scout.v1.NodeActionRequest) */
export interface NodeActionRequest {
  clusterId: string
  action: NodeActionType
  names?: string[] // explicit node names
  labelSelector?: string
  fieldSelector?: string
  drainOptions?: DrainOptions
}

/** Drain options (matches scout.v1.DrainOptions) */
export interface DrainOptions {
  ignoreDaemonsets?: boolean // default: true
  deleteEmptydirData?: boolean // default: false
  force?: boolean // default: false
  gracePeriodSeconds?: number // default: 30
  timeoutSeconds?: number // default: 300
  disableEviction?: boolean // default: false
}

/** Status of node action (matches scout.v1.NodeStatusUpdate.Status) */
export type NodeStatus = 'PENDING' | 'IN_PROGRESS' | 'SUCCESS' | 'FAILED'

/** Per-node status update (matches scout.v1.NodeStatusUpdate) */
export interface NodeStatusUpdate {
  nodeName: string
  status: NodeStatus
  podsToEvict: number
  podsEvicted: number
  podNames: string[] // REMAINING pods (namespace/name)
  errorMessage?: string
  timestamp?: Date
}

/** Final summary (matches scout.v1.JobSummary) */
export interface JobSummary {
  totalTargets: number
  successful: number
  failed: number
  failedTargets: string[]
  startedAt: Date
  completedAt: Date
}

/** Discriminated union for stream updates (matches scout.v1.NodeActionUpdate) */
export type NodeActionUpdate =
  | { case: 'nodeStatus'; value: NodeStatusUpdate }
  | { case: 'summary'; value: JobSummary }

export type NodeActionCallback = (update: NodeActionUpdate) => void

// ============================================================
// CronJob Actions Types (ActionService.ExecuteCronJobAction)
// ============================================================

/** Action types for CronJob operations */
export type CronJobActionType = 'SUSPEND' | 'RESUME' | 'TRIGGER'

/** Request for CronJob action (matches scout.v1.CronJobActionRequest) */
export interface CronJobActionRequest {
  clusterId: string
  namespace: string
  action: CronJobActionType
  names: string[] // CronJob names
  triggerOptions?: TriggerOptions
}

/** Options for TRIGGER action (matches scout.v1.TriggerOptions) */
export interface TriggerOptions {
  jobNamePrefix?: string
  annotations?: Record<string, string>
}

/** Status of CronJob action (matches scout.v1.Status enum) */
export type CronJobStatus = 'PENDING' | 'IN_PROGRESS' | 'SUCCESS' | 'FAILED'

/** Per-CronJob status update (matches scout.v1.CronJobStatusUpdate) */
export interface CronJobStatusUpdate {
  cronjobName: string
  status: CronJobStatus
  createdJobName?: string // For TRIGGER - created job name
  createdJobUid?: string // For TRIGGER - created job UID
  errorMessage?: string
  timestamp?: Date
}

/** Discriminated union for stream updates (matches scout.v1.CronJobActionUpdate) */
export type CronJobActionUpdate =
  | { case: 'cronjobStatus'; value: CronJobStatusUpdate }
  | { case: 'summary'; value: JobSummary }

export type CronJobActionCallback = (update: CronJobActionUpdate) => void

// ===================================================================
// Job Actions Types (ActionService.ExecuteJobAction)
// ===================================================================

export type JobActionType = 'RETRIGGER'

/** Request for Job action (matches scout.v1.JobActionRequest) */
export interface JobActionRequest {
  clusterId: string
  namespace: string
  action: JobActionType
  names: string[]
  retriggerOptions?: RetriggerOptions
}

/** Options for RETRIGGER action (matches scout.v1.RetriggerOptions) */
export interface RetriggerOptions {
  jobNamePrefix?: string
  annotations?: Record<string, string>
}

/** Status of Job action (matches scout.v1.JobStatusUpdate.Status) */
export type JobStatus = 'PENDING' | 'IN_PROGRESS' | 'SUCCESS' | 'FAILED'

/** Per-Job status update (matches scout.v1.JobStatusUpdate) */
export interface JobStatusUpdate {
  sourceJobName: string
  status: JobStatus
  createdJobName?: string
  createdJobUid?: string
  errorMessage?: string
  timestamp?: Date
}

/** Discriminated union for stream updates (matches scout.v1.JobActionUpdate) */
export type JobActionUpdate =
  | { case: 'jobStatus'; value: JobStatusUpdate }
  | { case: 'summary'; value: JobSummary }

export type JobActionCallback = (update: JobActionUpdate) => void

// ============================================================
// Workload Actions Types (ActionService.ExecuteWorkloadAction)
// ============================================================

/** Workload types that support actions */
export type WorkloadType = 'DEPLOYMENT' | 'STATEFULSET' | 'DAEMONSET' | 'REPLICASET'

/** Action types for workload operations */
export type WorkloadActionType = 'SCALE' | 'RESTART' | 'SET_IMAGE' | 'SET_ENV' | 'SUSPEND' | 'RESUME'

/** Parameters for SUSPEND action (optional) */
export interface SuspendParams {
  /** Fail a workload whose count cannot be recorded instead of scaling it to 0 unrecorded */
  requireRecord?: boolean
}

/** Parameters for RESUME action (optional) */
export interface ResumeParams {
  /** Replicas for a workload at 0 with nothing recorded; unset leaves it as it is */
  defaultReplicas?: number
}

/**
 * What a SUCCESS of SUSPEND or RESUME changed (scout.v1.WorkloadStatusUpdate.Change
 * without its CHANGE_ prefix): APPLIED, NONE (already in that state) or
 * UNRECORDED (scaled to 0 without a record).
 */
export type WorkloadChange = 'APPLIED' | 'NONE' | 'UNRECORDED'

/** Parameters for SCALE action */
export interface ScaleParams {
  replicas: number
}

/** Parameters for SET_IMAGE action */
export interface SetImageParams {
  containerName: string
  image: string
}

/** Parameters for SET_ENV action */
export interface SetEnvParams {
  containerName: string
  envVars: Array<{ name: string; value: string }>
  removeVars: string[]
}

/** Request for workload action (matches scout.v1.WorkloadActionRequest) */
export interface WorkloadActionRequest {
  clusterId: string
  namespace: string
  workloadType: WorkloadType
  action: WorkloadActionType
  names: string[]
  scaleParams?: ScaleParams
  setImageParams?: SetImageParams
  setEnvParams?: SetEnvParams
  suspendParams?: SuspendParams
  resumeParams?: ResumeParams
}

/** Status of workload action (matches scout.v1.Status enum) */
export type WorkloadStatus = 'PENDING' | 'IN_PROGRESS' | 'SUCCESS' | 'FAILED'

/** Per-workload status update (matches scout.v1.WorkloadStatusUpdate) */
export interface WorkloadStatusUpdate {
  workloadName: string
  status: WorkloadStatus
  currentReplicas?: number
  targetReplicas?: number
  errorMessage?: string
  timestamp?: Date
  /** With a SUCCESS: a remark for the row ("already at 0"…) */
  note?: string
  /** With a SUCCESS: what it changed */
  change?: WorkloadChange
}

/** Discriminated union for stream updates (matches scout.v1.WorkloadActionUpdate) */
export type WorkloadActionUpdate =
  | { case: 'workloadStatus'; value: WorkloadStatusUpdate }
  | { case: 'summary'; value: JobSummary }

export type WorkloadActionCallback = (update: WorkloadActionUpdate) => void
