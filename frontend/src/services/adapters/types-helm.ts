/**
 * types-helm.ts — HelmService (Helm releases and their operations) types
 * shared by WailsAdapter and GrpcWebAdapter, and the error classification both use.
 *
 * Timestamps are ISO strings ('' for none); YAML fields are '' when empty.
 * Errors: the Wails binding passes Scout's gRPC error text ("code =
 * PermissionDenied"), gRPC-Web a ConnectError — helmErrorKind reads either.
 */
import { Code, ConnectError } from '@connectrpc/connect'

export interface HelmReleaseSummary {
  name: string
  namespace: string
  revision: number
  /** deployed, failed, pending-install, pending-upgrade, pending-rollback, uninstalling, uninstalled, superseded, unknown */
  status: string
  chart: string
  chartVersion: string
  appVersion: string
  updated: string
  /** Helm's description of the revision's operation; '' when read from labels only. */
  description: string
  /** The chart's project (Chart.yaml home and sources); tells a source's same-named chart from another. */
  chartHome?: string
  chartSources?: string[]
}

export interface HelmReleaseList {
  releases: HelmReleaseSummary[]
  /** The caller may not read Secrets across the cluster: only some namespaces are covered. */
  partial: boolean
  /** Releases whose latest record could not be read in full (shown from labels). */
  unreadable: number
  /** The rows are the labels alone, as asked; a Scout that ignored the ask answers full rows and false. */
  labelsOnly?: boolean
}

/** One revision of a release, as getHelmReleaseSummaries takes it. */
export interface HelmRevisionRef {
  namespace: string
  name: string
  revision: number
}

/** The named revisions read in full, in their order; an unreadable one is the ref alone. */
export interface HelmReleaseSummaries {
  releases: HelmReleaseSummary[]
  unreadable: number
}

export interface HelmReleaseHistory {
  revisions: HelmReleaseSummary[]
  /** Older revisions listed from their labels only. */
  labelsOnly: number
}

export interface HelmSubchart {
  name: string
  alias: string
  version: string
  repository: string
  condition: string
  enabled: boolean
  /** Values under tags.<tag> switch the subchart like its condition. */
  tags: string[]
  valuesKey: string
  defaultValuesYaml: string
  userValuesYaml: string
}

export interface HelmLastRun {
  started: string
  completed: string
  /** Unknown, Running, Succeeded, Failed */
  phase: string
}

export interface HelmHook {
  name: string
  kind: string
  namespace: string
  path: string
  events: string[]
  weight: number
  deletePolicies: string[]
  lastRun: HelmLastRun
}

export interface HelmResource {
  apiVersion: string
  kind: string
  /** '' for a cluster-scoped object */
  namespace: string
  name: string
  source: string
  /** '' for the chart itself, 'a' or 'a/b' for subcharts */
  subchart: string
  /** The resource key for navigation ('pods', 'apps.deployments'); '' when the cluster does not serve the kind. */
  resourceType: string
}

export interface HelmReleaseDetail {
  summary: HelmReleaseSummary
  notes: string
  firstDeployed: string
  chartDescription: string
  kubeVersion: string
  userValuesYaml: string
  defaultValuesYaml: string
  computedValuesYaml: string
  manifest: string
  subcharts: HelmSubchart[]
  hooks: HelmHook[]
  resources: HelmResource[]
  /** The chart's README.md as stored with the release; '' when it has none. */
  readme: string
  /** The latest revision: APIs the release uses that the cluster no longer serves ("group/version Kind"); helm upgrade fails until they are mapped. */
  unservedApis: string[]
  /**
   * The latest revision: an operation on the release may still be running (pending-* or uninstalling,
   * recent enough). False for an older such record — the release is stuck — and from a Scout that predates the field.
   */
  operationRunning: boolean
}

/** What deleting a claim does to its volume: '' it stays (or none is bound). */
export type HelmVolumeLoss = '' | 'deletes' | 'may-delete'

/** One object an operation deletes, and what goes with it. */
export interface HelmRemovedObject {
  resource: HelmResource
  /** It could not be read, so Helm leaves it. */
  unreadable: boolean
  /** A CRD: the objects of its kind, deleted with it. */
  crdObjects: number
  crdObjectsAtLeast: boolean
  crdObjectsUnknown: boolean
  /** A Namespace: what it holds, deleted with it; releaseNamespace when it is the release's own. */
  namespacePods: number
  namespacePvcs: number
  namespaceUnknown: boolean
  releaseNamespace: boolean
  volumeLoss: HelmVolumeLoss
}

/** A chart default the new version changes for a value the user does not set ('' not declared). */
export interface HelmChangedDefault {
  path: string
  from: string
  to: string
}

/** An object whose API the cluster no longer serves, and the version it moves to ('' removed from the records). */
export interface HelmAPIMapping {
  resource: HelmResource
  fromApiVersion: string
  toApiVersion: string
  hook: boolean
}

export type HelmResourceStateName = 'READY' | 'NOT_READY' | 'MISSING' | 'FORBIDDEN' | 'UNKNOWN'

export interface HelmResourceState {
  resource: HelmResource
  state: HelmResourceStateName | string
  reason: string
  message: string
}

export interface HelmReleaseFailure {
  summary: HelmReleaseSummary
  /** How long a pending-* revision has waited, in seconds (0 otherwise). */
  pendingSeconds: number
  /** Failed and running hooks first. */
  hooks: HelmHook[]
  /** Resources that are not ready, or could not be judged. */
  resources: HelmResourceState[]
  resourcesChecked: number
  truncated: boolean
}

export type HelmOperationKind = 'rollback' | 'uninstall' | 'upgrade-values' | 'upgrade-chart' | 'install' | 'map-apis'

/** One chart a search found (SearchHelmCharts). */
export interface HelmChartSearchResult {
  /** The chart source's name; '' for a chart Artifact Hub lists. */
  source: string
  name: string
  /** The newest release version (a pre-release only when there is nothing else). */
  version: string
  appVersion: string
  description: string
  deprecated: boolean
  /** A chart Artifact Hub lists: its repository there, the repository's address and the catalog's marks. */
  artifactHubRepository: string
  repositoryUrl: string
  signed: boolean
  official: boolean
  verifiedPublisher: boolean
}

/** Where a chart to install is: a source, or (instead) an Artifact Hub repository. */
export interface HelmChartOrigin {
  source: string
  artifactHubRepository: string
}

export interface HelmChartSearch {
  results: HelmChartSearchResult[]
  /** "source: reason" for sources not read. */
  errors: string[]
  /** More matched than the answer holds. */
  truncated: boolean
}

/** One version of a chart from a source or Artifact Hub (GetHelmChart). */
export interface HelmChartDetails {
  name: string
  version: string
  appVersion: string
  description: string
  readme: string
  /** The chart's default values, as written. */
  valuesYaml: string
  /** values.schema.json, '' when none. */
  valuesSchemaJson: string
  /** Chart.yaml kubeVersion, '' when none. */
  kubeVersion: string
  deprecated: boolean
  /** Names of the definitions in crds/. */
  crds: string[]
  digest: string
  home: string
  sources: string[]
  /** A chart from Artifact Hub: its versions (newest first), the repository, where the archive is (https:// or oci://) and the marks. */
  versions: string[]
  repositoryUrl: string
  contentUrl: string
  signed: boolean
  official: boolean
  verifiedPublisher: boolean
}

/** What an install would create (PreviewHelmInstall). */
export interface HelmInstallPreview {
  /** Why the install cannot run at all; nothing else is set when it is. */
  blockedReason: string
  manifest: string
  /** The install hooks (pre- and post-install) it would run. */
  hooks: HelmHook[]
  denied: HelmPermissionGap[]
  permissionsUnknown: boolean
  /** "Kind name: reason" the install would fail on. */
  applyErrors: string[]
  /** What is checked later, or left alone. */
  notes: string[]
  /** The archive previewed: the run installs only it. */
  chartDigest: string
  namespaceMissing: boolean
  timeoutSeconds: number
}

/** What an upgrade to another chart version would apply (PreviewHelmChartUpgrade). */
export interface HelmChartUpgradePreview {
  manifest: string
  /** The chart's default values before and after, subcharts' merged in as a release stores them (YAML, sorted keys). */
  defaultValuesFrom: string
  defaultValuesTo: string
  /** User value paths the old defaults declared and the new ones do not. */
  droppedValues: string[]
  /** The new chart's appVersion. */
  appVersion: string
  denied: HelmPermissionGap[]
  permissionsUnknown: boolean
  applyErrors: string[]
  /** The upgrade hooks the new version would run. */
  hooks: HelmHook[]
  /** The archive previewed and the latest revision previewed against: the run expects both unchanged. */
  chartDigest: string
  revision: number
  /** What the upgrade deletes, with what goes with each. */
  removedObjects: HelmRemovedObject[]
  /** Defaults the new version changes for values the user does not set, switches first; moreChangedDefaults beyond the list. */
  changedDefaults: HelmChangedDefault[]
  moreChangedDefaults: number
}

/** What new values would apply (PreviewHelmValues, a server dry run). */
export interface HelmValuesPreview {
  manifest: string
  /** The chart has subcharts: only the parent is rendered, they stay as they were. */
  parentOnly: boolean
  /** Leaf paths under "global" that change ("global.region"). */
  globalChanges: string[]
  /** Permissions applying the new manifest and running its upgrade hooks need that the caller lacks. */
  denied: HelmPermissionGap[]
  permissionsUnknown: boolean
  /** What the API server refused in the per-object dry run of manifest and hooks ("Kind name: message"). */
  applyErrors: string[]
  /** The upgrade hooks (pre- and post-upgrade) applying would run. */
  hooks: HelmHook[]
  /** A full render: the subcharts fetched, and the disabled ones it cannot turn on. */
  subchartVersions: HelmSubchartVersion[]
  disabledSubcharts: string[]
  /** The latest revision previewed against, which the run expects. */
  revision: number
  /** What the upgrade deletes, with what goes with each. */
  removedObjects: HelmRemovedObject[]
}

/** The version of a subchart a full render fetches. */
export interface HelmSubchartVersion {
  /** Alias, else name. */
  valuesKey: string
  chart: string
  version: string
  /** What the cluster runs now (helm.sh/chart label); '' unknown. */
  installedVersion: string
  /** Neither the lock nor the running version pins it: version is the newest within range, to be confirmed. */
  fromRange: boolean
  range: string
  source: string
  /** The archive's "sha256:<hex>", which the run must fetch again. */
  digest: string
}

/** A permission the operation needs and the caller lacks. */
export interface HelmPermissionGap {
  verb: string
  group: string
  resource: string
  /** '' for a cluster-scoped resource */
  namespace: string
}

/** The checks before an operation (PlanHelmOperation). */
export interface HelmOperationPlan {
  currentRevision: number
  denied: HelmPermissionGap[]
  /** Some permissions could not be checked: the operation may still fail on them. */
  permissionsUnknown: boolean
  /** Why the operation is refused whatever the permissions; '' when it is not. */
  blockedReason: string
  /** Uninstall: what it deletes and what stays by its resource policy. */
  removed: HelmResource[]
  kept: HelmResource[]
  /** The GitOps object that will undo the operation on its next sync; '' when none. */
  gitopsOwner: string
  /** The server's operation timeout (helm --timeout), for the equivalent command. */
  timeoutSeconds: number
  /** A values upgrade of a chart with subcharts: why they cannot be fetched for a full render ('' when they can). */
  fullRenderUnavailable: string
  /** A rollback or an uninstall: what it deletes, with what goes with each. */
  removedObjects: HelmRemovedObject[]
  /** map-apis: the objects whose API moves, and their digest, which the run sends back. */
  mappedApis: HelmAPIMapping[]
  mappingDigest: string
}

export interface HelmOperationRequest {
  clusterId: string
  namespace: string
  name: string
  kind: HelmOperationKind
  /** Rollback target; the current revision for a redeploy. */
  revision: number
  keepHistory: boolean
  /** An upgrade: the new user values, whole ('' otherwise). */
  valuesYaml: string
  /** upgrade-chart: the chart source's name and the version to upgrade to. */
  source?: string
  chartVersion?: string
  /** upgrade-values rendered in full, with the confirmed versions of unlocked subcharts (values key → version). */
  fullRender?: boolean
  subchartVersions?: Record<string, string>
  /** What the preview or the plan showed, which the run must still find (the server refuses otherwise). */
  expectedRevision?: number
  chartDigest?: string
  subchartDigests?: Record<string, string>
  /** map-apis: the plan's mappingDigest. */
  mappingDigest?: string
  /** install: the chart's name (with source and chartVersion), and whether to create the namespace. */
  chart?: string
  createNamespace?: boolean
  /** install from Artifact Hub: the catalog's repository, instead of source. */
  artifactHubRepository?: string
}

export interface HelmOperationResult {
  success: boolean
  error: string
  /** Uninstall: "Kind/name" left by resource policy. */
  kept: string[]
}

/** Receives a running operation's progress lines. */
export type HelmOperationProgress = (line: string) => void

/** A chart source: an HTTP repository or an OCI registry repository. */
export interface HelmSource {
  name: string
  kind: 'http' | 'oci' | string
  url: string
  /** 'server' (the administrator's list) or 'helm' (the user's Helm). */
  origin: string
}

export interface HelmSources {
  sources: HelmSource[]
  /** false on a server with no sources: no outbound chart request at all. */
  outboundEnabled: boolean
  /** The search also covers Artifact Hub and its charts install. */
  artifactHub: boolean
}

/** An installed chart's project (Chart.yaml home and sources). */
export interface HelmChartProject {
  home: string
  sources: string[]
}

export interface HelmChartRef {
  name: string
  version: string
  /** The installed chart's project: a source whose same-named chart names other addresses is skipped. */
  home?: string
  sources?: string[]
}

/** The newest version of a chart above the installed one. */
export interface HelmChartUpdate {
  name: string
  version: string
  /** The source holding the newest version; '' when no source holds the chart. */
  source: string
  /** '' when up to date. */
  latest: string
  latestAppVersion: string
  newerCount: number
  /** Several sources hold the chart. */
  ambiguous: boolean
}

export interface HelmChartUpdates {
  updates: HelmChartUpdate[]
  /** Sources that could not be read ("name: message"). */
  errors: string[]
}

export interface HelmChartVersion {
  version: string
  appVersion: string
  /** A changelog link from the chart's annotations; '' when none. */
  changelog: string
  newer: boolean
}

export interface HelmChartSourceVersions {
  source: string
  /** Newest first. */
  versions: HelmChartVersion[]
  error: string
  /** Another project's chart of that name: listed, not offered. */
  foreign?: boolean
}

/** What a failed Helm call means for the UI. */
export type HelmErrorKind = 'denied' | 'notFound' | 'damaged' | 'other'

const WAILS_CODES: Record<string, HelmErrorKind> = {
  PermissionDenied: 'denied',
  NotFound: 'notFound',
  DataLoss: 'damaged',
}

/** Classifies an error of a HelmService call, from either transport. */
export function helmErrorKind(err: unknown): HelmErrorKind {
  if (err instanceof ConnectError) {
    if (err.code === Code.PermissionDenied) return 'denied'
    if (err.code === Code.NotFound) return 'notFound'
    if (err.code === Code.DataLoss) return 'damaged'
    return 'other'
  }
  const text = String((err as { message?: string })?.message ?? err)
  const code = /code = (\w+)/.exec(text)?.[1]
  return (code && WAILS_CODES[code]) || 'other'
}

/** Whether Scout does not know the call (a replica of an earlier version), from either transport. */
export function helmUnimplemented(err: unknown): boolean {
  if (err instanceof ConnectError) return err.code === Code.Unimplemented
  return /code = Unimplemented\b/.test(String((err as { message?: string })?.message ?? err))
}

/** The human part of an error, without the gRPC prefix. */
export function helmErrorMessage(err: unknown): string {
  if (err instanceof ConnectError) return err.rawMessage
  const text = String((err as { message?: string })?.message ?? err)
  return text.replace(/^rpc error: code = \w+ desc = /, '')
}
