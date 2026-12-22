/**
 * wails-helm.ts — HelmService calls for WailsAdapter via embedded Scout: the
 * reads and the plan are unary, an operation streams as session events. Go
 * omits empty slices as null: every list falls back to [] here.
 */
import {
  GetHelmRelease,
  GetHelmReleaseFailure,
  GetHelmReleaseHistory,
  GetHelmReleaseSummaries,
  ListHelmReleases,
  GetHelmChartUpdates,
  GetHelmChartVersions,
  ListHelmSources,
  PlanHelmOperation,
  PreviewHelmChartUpgrade,
  PreviewHelmInstall,
  PreviewHelmValues,
  RunHelmOperation,
  SearchHelmCharts,
  GetHelmChart,
} from '../../../wailsjs/go/backend/ScoutBackend'
import { EventsOn } from '../../../wailsjs/runtime/runtime'
import type {
  HelmAPIMapping,
  HelmRemovedObject,
  HelmVolumeLoss,
  HelmChartProject,
  HelmChartUpgradePreview,
  HelmHook,
  HelmOperationKind,
  HelmOperationPlan,
  HelmOperationProgress,
  HelmOperationRequest,
  HelmOperationResult,
  HelmReleaseDetail,
  HelmReleaseFailure,
  HelmReleaseHistory,
  HelmReleaseList,
  HelmRevisionRef,
  HelmReleaseSummaries,
  HelmResource,
  HelmValuesPreview,
  HelmChartRef,
  HelmChartSourceVersions,
  HelmChartUpdates,
  HelmSources,
  HelmChartSearch,
  HelmChartDetails,
  HelmChartOrigin,
  HelmInstallPreview,
} from './types-helm'

export async function searchHelmCharts(query: string): Promise<HelmChartSearch> {
  const resp = await SearchHelmCharts(query)
  return { results: resp.results ?? [], errors: resp.errors ?? [], truncated: resp.truncated }
}

export async function getHelmChart(origin: HelmChartOrigin, chart: string, version: string): Promise<HelmChartDetails> {
  const resp = await GetHelmChart(origin.source, origin.artifactHubRepository, chart, version)
  return { ...resp, crds: resp.crds ?? [], sources: resp.sources ?? [], versions: resp.versions ?? [] }
}

export async function previewHelmInstall(
  clusterId: string, namespace: string, name: string, origin: HelmChartOrigin, chart: string, chartVersion: string,
  valuesYaml: string, createNamespace: boolean,
): Promise<HelmInstallPreview> {
  const resp = await PreviewHelmInstall(clusterId, namespace, name, origin.source, origin.artifactHubRepository, chart, chartVersion,
    valuesYaml, createNamespace)
  return {
    ...resp, denied: resp.denied ?? [], applyErrors: resp.applyErrors ?? [], notes: resp.notes ?? [],
    hooks: hooks(resp.hooks as HelmHook[] | null),
  }
}

export async function listHelmSources(): Promise<HelmSources> {
  const resp = await ListHelmSources()
  return { ...resp, sources: resp.sources ?? [] }
}

export async function getHelmChartUpdates(charts: HelmChartRef[]): Promise<HelmChartUpdates> {
  const resp = await GetHelmChartUpdates(charts.map(c => ({ ...c, home: c.home ?? '', sources: c.sources ?? [] })))
  return { updates: resp.updates ?? [], errors: resp.errors ?? [] }
}

export async function getHelmChartVersions(chart: string, currentVersion: string, project?: HelmChartProject): Promise<HelmChartSourceVersions[]> {
  const resp = await GetHelmChartVersions(chart, currentVersion, project?.home ?? '', project?.sources ?? [])
  return (resp ?? []).map(s => ({ ...s, versions: s.versions ?? [] }))
}

export async function previewHelmValues(
  clusterId: string, namespace: string, name: string, valuesYaml: string, fullRender = false,
): Promise<HelmValuesPreview> {
  const resp = await PreviewHelmValues(clusterId, namespace, name, valuesYaml, fullRender)
  return {
    ...resp, globalChanges: resp.globalChanges ?? [], denied: resp.denied ?? [], applyErrors: resp.applyErrors ?? [],
    hooks: hooks(resp.hooks as HelmHook[] | null),
    subchartVersions: resp.subchartVersions ?? [], disabledSubcharts: resp.disabledSubcharts ?? [],
    removedObjects: removedObjects(resp.removedObjects as HelmRemovedObject[] | null),
  }
}

function removedObjects(list: HelmRemovedObject[] | null | undefined): HelmRemovedObject[] {
  return (list ?? []).map(r => ({ ...r, volumeLoss: (r.volumeLoss ?? '') as HelmVolumeLoss }))
}

export async function previewHelmChartUpgrade(
  clusterId: string, namespace: string, name: string, source: string, chartVersion: string, valuesYaml: string,
): Promise<HelmChartUpgradePreview> {
  const resp = await PreviewHelmChartUpgrade(clusterId, namespace, name, source, chartVersion, valuesYaml)
  return {
    ...resp, droppedValues: resp.droppedValues ?? [], denied: resp.denied ?? [], applyErrors: resp.applyErrors ?? [],
    hooks: hooks(resp.hooks as HelmHook[] | null),
    removedObjects: removedObjects(resp.removedObjects as HelmRemovedObject[] | null), changedDefaults: resp.changedDefaults ?? [],
  }
}

function hooks(list: HelmHook[] | null | undefined): HelmHook[] {
  return (list ?? []).map(hook => ({ ...hook, events: hook.events ?? [], deletePolicies: hook.deletePolicies ?? [] }))
}

export async function listHelmReleases(clusterId: string, namespace = '', labelsOnly = false): Promise<HelmReleaseList> {
  const resp = await ListHelmReleases(clusterId, namespace, labelsOnly)
  return { ...resp, releases: resp.releases ?? [] } as HelmReleaseList
}

export async function getHelmReleaseSummaries(clusterId: string, releases: HelmRevisionRef[]): Promise<HelmReleaseSummaries> {
  const resp = await GetHelmReleaseSummaries(clusterId, releases)
  return { ...resp, releases: resp.releases ?? [] } as HelmReleaseSummaries
}

export async function getHelmReleaseHistory(clusterId: string, namespace: string, name: string): Promise<HelmReleaseHistory> {
  const resp = await GetHelmReleaseHistory(clusterId, namespace, name)
  return { ...resp, revisions: resp.revisions ?? [] } as HelmReleaseHistory
}

export async function getHelmRelease(clusterId: string, namespace: string, name: string, revision = 0): Promise<HelmReleaseDetail> {
  const resp = await GetHelmRelease(clusterId, namespace, name, revision)
  return {
    ...resp,
    subcharts: (resp.subcharts ?? []).map(sub => ({ ...sub, tags: sub.tags ?? [] })),
    hooks: hooks(resp.hooks as HelmHook[] | null),
    resources: resp.resources ?? [],
    unservedApis: resp.unservedApis ?? [],
    // operationRunning rides the spread: a Go bool is always in the JSON.
  } as HelmReleaseDetail
}

export async function getHelmReleaseFailure(clusterId: string, namespace: string, name: string, revision = 0): Promise<HelmReleaseFailure> {
  const resp = await GetHelmReleaseFailure(clusterId, namespace, name, revision)
  return {
    ...resp,
    hooks: hooks(resp.hooks as HelmHook[] | null),
    resources: resp.resources ?? [],
  } as HelmReleaseFailure
}

export async function planHelmOperation(
  clusterId: string, namespace: string, name: string, kind: HelmOperationKind, revision = 0,
): Promise<HelmOperationPlan> {
  const resp = await PlanHelmOperation(clusterId, namespace, name, kind, revision)
  return {
    ...resp,
    denied: resp.denied ?? [],
    removed: (resp.removed ?? []) as HelmResource[],
    kept: (resp.kept ?? []) as HelmResource[],
    removedObjects: removedObjects(resp.removedObjects as HelmRemovedObject[] | null),
    mappedApis: (resp.mappedApis ?? []) as HelmAPIMapping[],
  } as HelmOperationPlan
}

/**
 * Runs an operation: progress lines and the result arrive as events of this
 * call's session; the promise settles with the result (a call that fails
 * before the operation starts rejects).
 */
export async function runHelmOperation(req: HelmOperationRequest, onProgress?: HelmOperationProgress): Promise<HelmOperationResult> {
  const sessionId = crypto.randomUUID()
  let result: HelmOperationResult | null = null
  let failure: string | null = null
  const offs = [
    EventsOn(`helm-operation-progress:${sessionId}`, (line: string) => onProgress?.(line)),
    EventsOn(`helm-operation-result:${sessionId}`, (r: HelmOperationResult) => { result = { ...r, kept: r.kept ?? [] } }),
    EventsOn(`helm-operation-error:${sessionId}`, (message: string) => { failure = message }),
  ]
  try {
    await RunHelmOperation({
      sessionId, ...req, source: req.source ?? '', chartVersion: req.chartVersion ?? '',
      fullRender: req.fullRender ?? false, subchartVersions: req.subchartVersions ?? {},
      expectedRevision: req.expectedRevision ?? 0, chartDigest: req.chartDigest ?? '', subchartDigests: req.subchartDigests ?? {},
      chart: req.chart ?? '', createNamespace: req.createNamespace ?? false, artifactHubRepository: req.artifactHubRepository ?? '',
      mappingDigest: req.mappingDigest ?? '',
    })
  } finally {
    offs.forEach(off => off())
  }
  if (result) return result
  throw new Error(failure ?? 'the operation ended without a result')
}
