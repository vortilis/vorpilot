/**
 * grpcWeb-helm.ts — HelmService calls for GrpcWebAdapter: the reads, the plan
 * and the streamed operation. Maps the proto messages to the shared types (types-helm.ts):
 * timestamps become ISO strings, '' for none.
 */
import type { Client } from '@connectrpc/connect'
import { timestampDate, type Timestamp } from '@bufbuild/protobuf/wkt'
import {
  HelmOperationKind as PbHelmOperationKind,
  HelmVolumeLoss as PbHelmVolumeLoss,
  type HelmRemovedObject as PbHelmRemovedObject,
  type HelmHook as PbHelmHook,
  type HelmPermissionGap as PbHelmPermissionGap,
  type HelmReleaseSummary as PbHelmReleaseSummary,
  type HelmResource as PbHelmResource,
  type HelmService,
} from '@/gen/scout/v1/helm_pb.js'
import type {
  HelmRemovedObject,
  HelmChartProject,
  HelmChartUpgradePreview,
  HelmHook,
  HelmOperationKind,
  HelmOperationPlan,
  HelmOperationProgress,
  HelmOperationRequest,
  HelmOperationResult,
  HelmPermissionGap,
  HelmReleaseDetail,
  HelmReleaseFailure,
  HelmReleaseHistory,
  HelmReleaseList,
  HelmRevisionRef,
  HelmReleaseSummaries,
  HelmReleaseSummary,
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

function iso(ts: Timestamp | undefined): string {
  return ts ? timestampDate(ts).toISOString() : ''
}

export function mapHelmSummary(s: PbHelmReleaseSummary | undefined): HelmReleaseSummary {
  return {
    name: s?.name ?? '',
    namespace: s?.namespace ?? '',
    revision: s?.revision ?? 0,
    status: s?.status ?? '',
    chart: s?.chart ?? '',
    chartVersion: s?.chartVersion ?? '',
    appVersion: s?.appVersion ?? '',
    updated: iso(s?.updated),
    description: s?.description ?? '',
    chartHome: s?.chartHome ?? '',
    chartSources: [...(s?.chartSources ?? [])],
  }
}

function mapHook(h: PbHelmHook): HelmHook {
  return {
    name: h.name,
    kind: h.kind,
    namespace: h.namespace,
    path: h.path,
    events: [...h.events],
    weight: h.weight,
    deletePolicies: [...h.deletePolicies],
    lastRun: { started: iso(h.lastRun?.started), completed: iso(h.lastRun?.completed), phase: h.lastRun?.phase ?? '' },
  }
}

function mapResource(r: PbHelmResource | undefined): HelmResource {
  return {
    apiVersion: r?.apiVersion ?? '',
    kind: r?.kind ?? '',
    namespace: r?.namespace ?? '',
    name: r?.name ?? '',
    source: r?.source ?? '',
    subchart: r?.subchart ?? '',
    resourceType: r?.resourceType ?? '',
  }
}

function mapRemoved(r: PbHelmRemovedObject): HelmRemovedObject {
  return {
    resource: mapResource(r.resource),
    unreadable: r.unreadable,
    crdObjects: r.crdObjects,
    crdObjectsAtLeast: r.crdObjectsAtLeast,
    crdObjectsUnknown: r.crdObjectsUnknown,
    namespacePods: r.namespacePods,
    namespacePvcs: r.namespacePvcs,
    namespaceUnknown: r.namespaceUnknown,
    releaseNamespace: r.releaseNamespace,
    volumeLoss: r.volumeLoss === PbHelmVolumeLoss.DELETES ? 'deletes' : r.volumeLoss === PbHelmVolumeLoss.MAY_DELETE ? 'may-delete' : '',
  }
}

export async function listHelmReleases(
  client: Client<typeof HelmService>, clusterId: string, namespace = '', labelsOnly = false,
): Promise<HelmReleaseList> {
  const resp = await client.listHelmReleases({ clusterId, namespace, labelsOnly })
  return {
    releases: resp.releases.map(mapHelmSummary), partial: resp.partial, unreadable: resp.unreadable, labelsOnly: resp.labelsOnly,
  }
}

export async function getHelmReleaseSummaries(
  client: Client<typeof HelmService>, clusterId: string, releases: HelmRevisionRef[], signal?: AbortSignal,
): Promise<HelmReleaseSummaries> {
  const resp = await client.getHelmReleaseSummaries({ clusterId, releases }, { signal })
  return { releases: resp.releases.map(mapHelmSummary), unreadable: resp.unreadable }
}

export async function getHelmReleaseHistory(
  client: Client<typeof HelmService>, clusterId: string, namespace: string, name: string,
): Promise<HelmReleaseHistory> {
  const resp = await client.getHelmReleaseHistory({ clusterId, namespace, name })
  return { revisions: resp.revisions.map(mapHelmSummary), labelsOnly: resp.labelsOnly }
}

export async function getHelmRelease(
  client: Client<typeof HelmService>, clusterId: string, namespace: string, name: string, revision = 0,
): Promise<HelmReleaseDetail> {
  const resp = await client.getHelmRelease({ clusterId, namespace, name, revision })
  return {
    summary: mapHelmSummary(resp.summary),
    notes: resp.notes,
    firstDeployed: iso(resp.firstDeployed),
    chartDescription: resp.chartDescription,
    kubeVersion: resp.kubeVersion,
    userValuesYaml: resp.userValuesYaml,
    defaultValuesYaml: resp.defaultValuesYaml,
    computedValuesYaml: resp.computedValuesYaml,
    manifest: resp.manifest,
    subcharts: resp.subcharts.map(sub => ({
      name: sub.name,
      alias: sub.alias,
      version: sub.version,
      repository: sub.repository,
      condition: sub.condition,
      enabled: sub.enabled,
      tags: [...sub.tags],
      valuesKey: sub.valuesKey,
      defaultValuesYaml: sub.defaultValuesYaml,
      userValuesYaml: sub.userValuesYaml,
    })),
    hooks: resp.hooks.map(mapHook),
    resources: resp.resources.map(mapResource),
    readme: resp.readme,
    unservedApis: [...resp.unservedApis],
    operationRunning: resp.operationRunning,
  }
}

export async function getHelmReleaseFailure(
  client: Client<typeof HelmService>, clusterId: string, namespace: string, name: string, revision = 0,
): Promise<HelmReleaseFailure> {
  const resp = await client.getHelmReleaseFailure({ clusterId, namespace, name, revision })
  return {
    summary: mapHelmSummary(resp.summary),
    pendingSeconds: Number(resp.pendingSeconds),
    hooks: resp.hooks.map(mapHook),
    resources: resp.resources.map(state => ({
      resource: mapResource(state.resource),
      state: state.state,
      reason: state.reason,
      message: state.message,
    })),
    resourcesChecked: resp.resourcesChecked,
    truncated: resp.truncated,
  }
}

function mapGap(g: PbHelmPermissionGap): HelmPermissionGap {
  return { verb: g.verb, group: g.group, resource: g.resource, namespace: g.namespace }
}

const OPERATION_KINDS: Record<HelmOperationKind, PbHelmOperationKind> = {
  rollback: PbHelmOperationKind.ROLLBACK,
  uninstall: PbHelmOperationKind.UNINSTALL,
  'upgrade-values': PbHelmOperationKind.UPGRADE_VALUES,
  'upgrade-chart': PbHelmOperationKind.UPGRADE_CHART,
  install: PbHelmOperationKind.INSTALL,
  'map-apis': PbHelmOperationKind.MAP_APIS,
}

export async function searchHelmCharts(client: Client<typeof HelmService>, query: string, signal?: AbortSignal): Promise<HelmChartSearch> {
  const resp = await client.searchHelmCharts({ query }, { signal })
  return {
    results: resp.results.map(r => ({
      source: r.source, name: r.name, version: r.version, appVersion: r.appVersion, description: r.description, deprecated: r.deprecated,
      artifactHubRepository: r.artifactHubRepository, repositoryUrl: r.repositoryUrl, signed: r.signed, official: r.official,
      verifiedPublisher: r.verifiedPublisher,
    })),
    errors: [...resp.errors],
    truncated: resp.truncated,
  }
}

export async function getHelmChart(
  client: Client<typeof HelmService>, origin: HelmChartOrigin, chart: string, version: string,
): Promise<HelmChartDetails> {
  const r = await client.getHelmChart({ source: origin.source, artifactHubRepository: origin.artifactHubRepository, chart, version })
  return {
    name: r.name, version: r.version, appVersion: r.appVersion, description: r.description, readme: r.readme,
    valuesYaml: r.valuesYaml, valuesSchemaJson: r.valuesSchemaJson, kubeVersion: r.kubeVersion, deprecated: r.deprecated,
    crds: [...r.crds], digest: r.digest, home: r.home, sources: [...r.sources], versions: [...r.versions],
    repositoryUrl: r.repositoryUrl, contentUrl: r.contentUrl, signed: r.signed, official: r.official, verifiedPublisher: r.verifiedPublisher,
  }
}

export async function previewHelmInstall(
  client: Client<typeof HelmService>, clusterId: string, namespace: string, name: string,
  origin: HelmChartOrigin, chart: string, chartVersion: string, valuesYaml: string, createNamespace: boolean,
): Promise<HelmInstallPreview> {
  const r = await client.previewHelmInstall({
    clusterId, namespace, name, source: origin.source, artifactHubRepository: origin.artifactHubRepository,
    chart, chartVersion, valuesYaml, createNamespace,
  })
  return {
    blockedReason: r.blockedReason, manifest: r.manifest, hooks: r.hooks.map(mapHook),
    denied: r.denied.map(mapGap), permissionsUnknown: r.permissionsUnknown, applyErrors: [...r.applyErrors],
    notes: [...r.notes], chartDigest: r.chartDigest, namespaceMissing: r.namespaceMissing, timeoutSeconds: r.timeoutSeconds,
  }
}

export async function previewHelmChartUpgrade(
  client: Client<typeof HelmService>, clusterId: string, namespace: string, name: string,
  source: string, chartVersion: string, valuesYaml: string,
): Promise<HelmChartUpgradePreview> {
  const resp = await client.previewHelmChartUpgrade({ clusterId, namespace, name, source, chartVersion, valuesYaml })
  return {
    manifest: resp.manifest, defaultValuesFrom: resp.defaultValuesFromYaml, defaultValuesTo: resp.defaultValuesToYaml,
    droppedValues: [...resp.droppedValues], appVersion: resp.appVersion,
    denied: resp.denied.map(mapGap), permissionsUnknown: resp.permissionsUnknown, applyErrors: [...resp.applyErrors],
    hooks: resp.hooks.map(mapHook),
    chartDigest: resp.chartDigest, revision: resp.revision,
    removedObjects: resp.removedObjects.map(mapRemoved),
    changedDefaults: resp.changedDefaults.map(c => ({ path: c.path, from: c.from, to: c.to })),
    moreChangedDefaults: resp.moreChangedDefaults,
  }
}

export async function previewHelmValues(
  client: Client<typeof HelmService>, clusterId: string, namespace: string, name: string, valuesYaml: string, fullRender = false,
): Promise<HelmValuesPreview> {
  const resp = await client.previewHelmValues({ clusterId, namespace, name, valuesYaml, fullRender })
  return {
    manifest: resp.manifest, parentOnly: resp.parentOnly, globalChanges: [...resp.globalChanges],
    denied: resp.denied.map(mapGap), permissionsUnknown: resp.permissionsUnknown, applyErrors: [...resp.applyErrors],
    hooks: resp.hooks.map(mapHook),
    subchartVersions: resp.subchartVersions.map(v => ({
      valuesKey: v.valuesKey, chart: v.chart, version: v.version, installedVersion: v.installedVersion,
      fromRange: v.fromRange, range: v.range, source: v.source, digest: v.digest,
    })),
    disabledSubcharts: [...resp.disabledSubcharts],
    revision: resp.revision,
    removedObjects: resp.removedObjects.map(mapRemoved),
  }
}

export async function planHelmOperation(
  client: Client<typeof HelmService>, clusterId: string, namespace: string, name: string, kind: HelmOperationKind, revision = 0,
): Promise<HelmOperationPlan> {
  const resp = await client.planHelmOperation({ clusterId, namespace, name, kind: OPERATION_KINDS[kind], revision })
  return {
    currentRevision: resp.currentRevision,
    denied: resp.denied.map(mapGap),
    permissionsUnknown: resp.permissionsUnknown,
    blockedReason: resp.blockedReason,
    removed: resp.removed.map(mapResource),
    kept: resp.kept.map(mapResource),
    gitopsOwner: resp.gitopsOwner,
    timeoutSeconds: resp.timeoutSeconds,
    fullRenderUnavailable: resp.fullRenderUnavailable,
    removedObjects: resp.removedObjects.map(mapRemoved),
    mappedApis: resp.mappedApis.map(m => ({
      resource: mapResource(m.resource), fromApiVersion: m.fromApiVersion, toApiVersion: m.toApiVersion, hook: m.hook,
    })),
    mappingDigest: resp.mappingDigest,
  }
}

export async function listHelmSources(client: Client<typeof HelmService>): Promise<HelmSources> {
  const resp = await client.listHelmSources({})
  return {
    outboundEnabled: resp.outboundEnabled,
    artifactHub: resp.artifactHub,
    sources: resp.sources.map(s => ({ name: s.name, kind: s.kind, url: s.url, origin: s.origin })),
  }
}

export async function getHelmChartUpdates(
  client: Client<typeof HelmService>, charts: HelmChartRef[], signal?: AbortSignal,
): Promise<HelmChartUpdates> {
  const resp = await client.getHelmChartUpdates({
    charts: charts.map(c => ({ name: c.name, version: c.version, home: c.home ?? '', sources: c.sources ?? [] })),
  }, { signal })
  return {
    errors: [...resp.errors],
    updates: resp.updates.map(u => ({
      name: u.name, version: u.version, source: u.source, latest: u.latest,
      latestAppVersion: u.latestAppVersion, newerCount: u.newerCount, ambiguous: u.ambiguous,
    })),
  }
}

export async function getHelmChartVersions(
  client: Client<typeof HelmService>, chart: string, currentVersion: string, project?: HelmChartProject, signal?: AbortSignal,
): Promise<HelmChartSourceVersions[]> {
  const resp = await client.getHelmChartVersions({
    chart, currentVersion, home: project?.home ?? '', sources: project?.sources ?? [],
  }, { signal })
  return resp.sources.map(s => ({
    source: s.source, error: s.error, foreign: s.foreign,
    versions: s.versions.map(v => ({ version: v.version, appVersion: v.appVersion, changelog: v.changelog, newer: v.newer })),
  }))
}

/**
 * Runs an operation and settles with its result. Leaving the page does not
 * stop it (Scout runs it to the end); a stream that ends without a result
 * rejects.
 */
export async function runHelmOperation(
  client: Client<typeof HelmService>, req: HelmOperationRequest, onProgress?: HelmOperationProgress, signal?: AbortSignal,
): Promise<HelmOperationResult> {
  const stream = client.runHelmOperation({
    clusterId: req.clusterId, namespace: req.namespace, name: req.name,
    kind: OPERATION_KINDS[req.kind], revision: req.revision, keepHistory: req.keepHistory, valuesYaml: req.valuesYaml,
    source: req.source ?? '', chartVersion: req.chartVersion ?? '',
    fullRender: req.fullRender ?? false, subchartVersions: req.subchartVersions ?? {},
    expectedRevision: req.expectedRevision ?? 0, chartDigest: req.chartDigest ?? '', subchartDigests: req.subchartDigests ?? {},
    chart: req.chart ?? '', createNamespace: req.createNamespace ?? false, artifactHubRepository: req.artifactHubRepository ?? '',
    mappingDigest: req.mappingDigest ?? '',
  }, { signal })
  for await (const update of stream) {
    if (update.update.case === 'progress') onProgress?.(update.update.value)
    else if (update.update.case === 'result') {
      const r = update.update.value
      return { success: r.success, error: r.error, kept: [...r.kept] }
    }
  }
  throw new Error('the operation ended without a result')
}
