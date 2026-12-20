/**
 * helm-adapters.test.ts — HelmService on both transports: the error
 * classification of a Wails error text and of a ConnectError (Unimplemented
 * included), and the gRPC-Web mapping of the proto messages (timestamps to
 * ISO, '' for none).
 */
import { describe, expect, it, vi } from 'vitest'
import { Code, ConnectError } from '@connectrpc/connect'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import {
  GetHelmReleaseResponseSchema,
  GetHelmReleaseSummariesResponseSchema,
  HelmOperationKind,
  HelmVolumeLoss,
  HelmOperationUpdateSchema,
  HelmReleaseSummarySchema,
  ListHelmReleasesResponseSchema,
  PlanHelmOperationResponseSchema,
  PreviewHelmChartUpgradeResponseSchema,
  PreviewHelmValuesResponseSchema,
} from '@/gen/scout/v1/helm_pb.js'
import { helmErrorKind, helmErrorMessage, helmUnimplemented } from '../types-helm'
import {
  getHelmRelease, getHelmReleaseSummaries, listHelmReleases, mapHelmSummary, planHelmOperation, previewHelmChartUpgrade,
  previewHelmValues, runHelmOperation,
} from '../grpcWeb-helm'

describe('helmErrorKind / helmErrorMessage', () => {
  it('reads a Wails error text', () => {
    expect(helmErrorKind(new Error('rpc error: code = PermissionDenied desc = no'))).toBe('denied')
    expect(helmErrorKind(new Error('rpc error: code = NotFound desc = gone'))).toBe('notFound')
    expect(helmErrorKind(new Error('rpc error: code = DataLoss desc = damaged'))).toBe('damaged')
    expect(helmErrorKind(new Error('boom'))).toBe('other')
    expect(helmErrorMessage(new Error('rpc error: code = NotFound desc = gone'))).toBe('gone')
  })

  it('reads a ConnectError', () => {
    expect(helmErrorKind(new ConnectError('no', Code.PermissionDenied))).toBe('denied')
    expect(helmErrorKind(new ConnectError('x', Code.Unavailable))).toBe('other')
    expect(helmErrorMessage(new ConnectError('gone', Code.NotFound))).toBe('gone')
  })
})

describe('grpcWeb-helm mapping', () => {
  it('maps a summary', () => {
    const summary = create(HelmReleaseSummarySchema, {
      name: 'web', namespace: 'apps', revision: 3, status: 'deployed', chart: 'web', chartVersion: '1.2.3',
      updated: timestampFromDate(new Date('2026-11-25T10:00:00Z')),
    })
    expect(mapHelmSummary(summary)).toMatchObject({ name: 'web', revision: 3, updated: '2026-11-25T10:00:00.000Z', appVersion: '' })
    expect(mapHelmSummary(undefined).updated).toBe('')
  })

  it('lists and reads through the client', async () => {
    const client = {
      listHelmReleases: vi.fn().mockResolvedValue(create(ListHelmReleasesResponseSchema, { partial: true, unreadable: 1, releases: [{ name: 'a' }] })),
      getHelmRelease: vi.fn().mockResolvedValue(create(GetHelmReleaseResponseSchema, {
        summary: { name: 'web' },
        readme: '# Web',
        hooks: [{ name: 'migrate', kind: 'Job', events: ['pre-upgrade'], lastRun: { phase: 'Failed' } }],
        resources: [{ kind: 'Deployment', name: 'web', resourceType: 'apps.deployments' }],
      })),
    }
    const listed = await listHelmReleases(client as never, 'c1')
    expect(client.listHelmReleases).toHaveBeenCalledWith({ clusterId: 'c1', namespace: '', labelsOnly: false })
    expect(listed).toMatchObject({ partial: true, unreadable: 1, releases: [{ name: 'a' }] })
    await listHelmReleases(client as never, 'c1', '', true)
    expect(client.listHelmReleases).toHaveBeenLastCalledWith({ clusterId: 'c1', namespace: '', labelsOnly: true })

    const detail = await getHelmRelease(client as never, 'c1', 'apps', 'web', 2)
    expect(client.getHelmRelease).toHaveBeenCalledWith({ clusterId: 'c1', namespace: 'apps', name: 'web', revision: 2 })
    expect(detail.hooks[0]).toMatchObject({ name: 'migrate', events: ['pre-upgrade'], lastRun: { phase: 'Failed', started: '' } })
    expect(detail.resources[0].resourceType).toBe('apps.deployments')
    expect(detail.readme).toBe('# Web')
  })

  it('reads named revisions in full', async () => {
    const client = {
      getHelmReleaseSummaries: vi.fn().mockResolvedValue(create(GetHelmReleaseSummariesResponseSchema, {
        releases: [{ name: 'web', namespace: 'apps', revision: 2, chart: 'web', chartVersion: '1.2.3' }], unreadable: 1,
      })),
    }
    const signal = new AbortController().signal
    const refs = [{ namespace: 'apps', name: 'web', revision: 2 }]
    const read = await getHelmReleaseSummaries(client as never, 'c1', refs, signal)
    expect(client.getHelmReleaseSummaries).toHaveBeenCalledWith({ clusterId: 'c1', releases: refs }, { signal })
    expect(read).toMatchObject({ unreadable: 1, releases: [{ name: 'web', chart: 'web', chartVersion: '1.2.3', updated: '' }] })
  })

  it('tells a call Scout does not know', () => {
    expect(helmUnimplemented(new ConnectError('x', Code.Unimplemented))).toBe(true)
    expect(helmUnimplemented(new Error('rpc error: code = Unimplemented desc = unknown method'))).toBe(true)
    expect(helmUnimplemented(new ConnectError('x', Code.Unavailable))).toBe(false)
    expect(helmUnimplemented(new Error('boom'))).toBe(false)
  })

  it('plans an operation', async () => {
    const client = {
      planHelmOperation: vi.fn().mockResolvedValue(create(PlanHelmOperationResponseSchema, {
        currentRevision: 4,
        denied: [{ verb: 'delete', resource: 'deployments', group: 'apps', namespace: 'apps' }],
        kept: [{ kind: 'ConfigMap', name: 'settings' }],
        gitopsOwner: 'Flux HelmRelease flux-system/web',
        removedObjects: [{ resource: { kind: 'CustomResourceDefinition', name: 'widgets.example.com' }, crdObjects: 90 }],
        mappedApis: [{ resource: { kind: 'HorizontalPodAutoscaler', name: 'web' }, fromApiVersion: 'autoscaling/v2beta2', toApiVersion: 'autoscaling/v2' }],
        mappingDigest: 'sha256:m',
      })),
    }
    const plan = await planHelmOperation(client as never, 'c1', 'apps', 'web', 'uninstall')
    expect(client.planHelmOperation).toHaveBeenCalledWith({
      clusterId: 'c1', namespace: 'apps', name: 'web', kind: HelmOperationKind.UNINSTALL, revision: 0,
    })
    expect(plan).toMatchObject({
      currentRevision: 4, blockedReason: '', permissionsUnknown: false, removed: [],
      denied: [{ verb: 'delete', resource: 'deployments' }], kept: [{ kind: 'ConfigMap', name: 'settings' }],
      gitopsOwner: 'Flux HelmRelease flux-system/web',
      removedObjects: [{ resource: { kind: 'CustomResourceDefinition', name: 'widgets.example.com' }, crdObjects: 90, volumeLoss: '' }],
      mappedApis: [{ resource: { kind: 'HorizontalPodAutoscaler' }, fromApiVersion: 'autoscaling/v2beta2', toApiVersion: 'autoscaling/v2', hook: false }],
      mappingDigest: 'sha256:m',
    })
  })

  it('streams an operation to its result', async () => {
    async function* updates() {
      yield create(HelmOperationUpdateSchema, { update: { case: 'progress', value: 'performing rollback' } })
      yield create(HelmOperationUpdateSchema, { update: { case: 'result', value: { success: true, kept: [] } } })
    }
    const client = { runHelmOperation: vi.fn().mockReturnValue(updates()) }
    const lines: string[] = []
    const result = await runHelmOperation(client as never, {
      clusterId: 'c1', namespace: 'apps', name: 'web', kind: 'rollback', revision: 2, keepHistory: false, valuesYaml: '',
    }, line => lines.push(line))
    expect(client.runHelmOperation.mock.calls[0][0]).toMatchObject({ kind: HelmOperationKind.ROLLBACK, revision: 2 })
    expect(lines).toEqual(['performing rollback'])
    expect(result).toEqual({ success: true, error: '', kept: [] })
  })

  it('rejects a stream that ends without a result', async () => {
    async function* updates() {
      yield create(HelmOperationUpdateSchema, { update: { case: 'progress', value: 'x' } })
    }
    const client = { runHelmOperation: vi.fn().mockReturnValue(updates()) }
    await expect(runHelmOperation(client as never, {
      clusterId: 'c1', namespace: 'apps', name: 'web', kind: 'uninstall', revision: 0, keepHistory: true, valuesYaml: '',
    })).rejects.toThrow('without a result')
  })

  it('previews values', async () => {
    const client = {
      previewHelmValues: vi.fn().mockResolvedValue(create(PreviewHelmValuesResponseSchema, {
        manifest: 'kind: ConfigMap', parentOnly: true, globalChanges: ['global.region'],
        removedObjects: [{ resource: { kind: 'PersistentVolumeClaim', name: 'data' }, volumeLoss: HelmVolumeLoss.DELETES }],
      })),
    }
    const preview = await previewHelmValues(client as never, 'c1', 'apps', 'web', 'message: hi\n')
    expect(client.previewHelmValues).toHaveBeenCalledWith({
      clusterId: 'c1', namespace: 'apps', name: 'web', valuesYaml: 'message: hi\n', fullRender: false,
    })
    expect(preview).toEqual({
      manifest: 'kind: ConfigMap', parentOnly: true, globalChanges: ['global.region'],
      denied: [], permissionsUnknown: false, applyErrors: [], hooks: [], subchartVersions: [], disabledSubcharts: [],
      revision: 0,
      removedObjects: [{
        resource: { apiVersion: '', kind: 'PersistentVolumeClaim', namespace: '', name: 'data', source: '', subchart: '', resourceType: '' },
        unreadable: false, crdObjects: 0, crdObjectsAtLeast: false, crdObjectsUnknown: false,
        namespacePods: 0, namespacePvcs: 0, namespaceUnknown: false, releaseNamespace: false, volumeLoss: 'deletes',
      }],
    })
  })

  it('previews and runs a chart upgrade with its source and version', async () => {
    const client = {
      previewHelmChartUpgrade: vi.fn().mockResolvedValue(create(PreviewHelmChartUpgradeResponseSchema, {
        manifest: 'kind: B', defaultValuesFromYaml: 'a: 1\n', defaultValuesToYaml: 'b: 1\n', droppedValues: ['a'], appVersion: '2.0',
        chartDigest: 'sha256:abc', revision: 4,
        changedDefaults: [{ path: 'crds.enabled', from: 'true', to: 'false' }], moreChangedDefaults: 2,
      })),
      runHelmOperation: vi.fn().mockReturnValue((async function* () {
        yield create(HelmOperationUpdateSchema, { update: { case: 'result', value: { success: true, kept: [] } } })
      })()),
    }
    const preview = await previewHelmChartUpgrade(client as never, 'c1', 'apps', 'web', 'repo', '2.0.0', 'x: 1\n')
    expect(client.previewHelmChartUpgrade).toHaveBeenCalledWith({
      clusterId: 'c1', namespace: 'apps', name: 'web', source: 'repo', chartVersion: '2.0.0', valuesYaml: 'x: 1\n',
    })
    expect(preview).toEqual({
      manifest: 'kind: B', defaultValuesFrom: 'a: 1\n', defaultValuesTo: 'b: 1\n', droppedValues: ['a'], appVersion: '2.0',
      denied: [], permissionsUnknown: false, applyErrors: [], hooks: [], chartDigest: 'sha256:abc', revision: 4,
      removedObjects: [], changedDefaults: [{ path: 'crds.enabled', from: 'true', to: 'false' }], moreChangedDefaults: 2,
    })
    await runHelmOperation(client as never, {
      clusterId: 'c1', namespace: 'apps', name: 'web', kind: 'upgrade-chart', revision: 0, keepHistory: false,
      valuesYaml: 'x: 1\n', source: 'repo', chartVersion: '2.0.0', expectedRevision: 4, chartDigest: 'sha256:abc',
    })
    expect(client.runHelmOperation.mock.calls[0][0]).toMatchObject({
      kind: HelmOperationKind.UPGRADE_CHART, source: 'repo', chartVersion: '2.0.0', expectedRevision: 4, chartDigest: 'sha256:abc',
    })
  })
})
