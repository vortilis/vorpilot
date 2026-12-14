/**
 * upgrade-adapters.test.ts — UpgradeService on both transports: gRPC-Web maps
 * the proto answer to the shared report (enums to the Wails strings,
 * timestamps to ISO, '' for none) and passes the abort signal; Wails hands its
 * binding's answer through.
 */
import { describe, expect, it, vi } from 'vitest'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import {
  CheckUpgradeReadinessResponseSchema,
  UpgradeComponentInstall,
  UpgradeComponentStatus,
  UpgradeCoverageState,
  UpgradeSeverity,
  UpgradeTiming,
} from '@/gen/scout/v1/upgrade_pb.js'
import { checkUpgradeReadiness, mapUpgradeReport } from '../grpcWeb-upgrade'

const CheckUpgradeReadiness = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({ CheckUpgradeReadiness: (id: string) => CheckUpgradeReadiness(id) }))

import { checkUpgradeReadiness as wailsCheck } from '../wails-upgrade'

const seen = new Date('2026-11-01T10:00:00Z')

function response() {
  return create(CheckUpgradeReadinessResponseSchema, {
    serverVersion: 'v1.31.4', currentMinor: '1.31', platform: 'kubernetes', dataDate: '2026-12-13', apiDataMinor: '1.37',
    checkedAt: timestampFromDate(seen), rulesDate: '2026-12-01',
    steps: [{ from: '1.31', to: '1.32', available: true, noApiData: false }],
    findings: [
      {
        check: 'api-writers', severity: UpgradeSeverity.WARNING, step: '1.32', title: 't', timing: UpgradeTiming.BEFORE_CONTROL_PLANE,
        signal: 'managed-fields', lastSeen: timestampFromDate(seen), moreObjects: 2, evidence: ['Written by flux (Apply), 3 objects.'],
        objects: [{ kind: 'FlowSchema', resourceType: 'flowcontrol.apiserver.k8s.io.flowschemas', name: 'fs' }],
      },
      { check: 'drain-pods', severity: UpgradeSeverity.BLOCKER, timing: UpgradeTiming.BEFORE_NODES },
    ],
    coverage: [{ check: 'drain-pdb', state: UpgradeCoverageState.NO_ACCESS, note: 'n' }],
    support: [{ minor: '1.31', product: 'Kubernetes', listed: true, phases: [{ name: 'Active support', end: '2025-08-28' }] }],
    components: [
      {
        id: 'coredns', title: 'CoreDNS', version: 'v1.11.1-eksbuild.3', install: UpgradeComponentInstall.HELM, helmRelease: 'kube-system/dns',
        defaultVersion: 'v1.11.1-eksbuild.3', workloads: [{ kind: 'Deployment', resourceType: 'apps.deployments', namespace: 'kube-system', name: 'coredns' }],
        steps: [{ to: '1.32', status: UpgradeComponentStatus.INCOMPATIBLE, wanted: 'v1.12.1-eksbuild.2', timing: UpgradeTiming.BEFORE_CONTROL_PLANE }],
        source: 'https://docs.aws.amazon.com/eks/',
      },
      { id: 'x', install: 99 as UpgradeComponentInstall, steps: [{ status: 99 as UpgradeComponentStatus }] },
      { id: 'cert-manager', install: UpgradeComponentInstall.SELF, steps: [{ to: '1.32', status: UpgradeComponentStatus.NOT_DECLARED, wanted: '1.19' }] },
    ],
  })
}

describe('gRPC-Web UpgradeService', () => {
  it('maps the answer to the shared report', () => {
    const report = mapUpgradeReport(response())
    expect(report.checkedAt).toBe(seen.toISOString())
    expect(report.rulesDate).toBe('2026-12-01')
    expect(report.steps).toEqual([{ from: '1.31', to: '1.32', available: true, noApiData: false }])
    expect(report.findings[0]).toMatchObject({
      severity: 'warning', timing: 'before-control-plane', lastSeen: seen.toISOString(), moreObjects: 2,
      evidence: ['Written by flux (Apply), 3 objects.'],
      objects: [{ kind: 'FlowSchema', resourceType: 'flowcontrol.apiserver.k8s.io.flowschemas', namespace: '', name: 'fs' }],
    })
    expect(report.findings[1]).toMatchObject({ severity: 'blocker', timing: 'before-nodes', step: '', lastSeen: '', evidence: [] })
    expect(report.coverage[0].state).toBe('no-access')
    expect(report.support[0].phases).toEqual([{ name: 'Active support', end: '2025-08-28' }])
    expect(report.components[0]).toMatchObject({
      id: 'coredns', install: 'helm', helmRelease: 'kube-system/dns', defaultVersion: 'v1.11.1-eksbuild.3',
      workloads: [{ kind: 'Deployment', resourceType: 'apps.deployments', namespace: 'kube-system', name: 'coredns' }],
      steps: [{ to: '1.32', status: 'incompatible', wanted: 'v1.12.1-eksbuild.2', timing: 'before-control-plane' }],
      source: 'https://docs.aws.amazon.com/eks/',
    })
    expect(report.components[1]).toMatchObject({ install: 'self', steps: [{ status: 'unknown', timing: '' }], source: '' })
    expect(report.components[2].steps[0]).toMatchObject({ status: 'not-declared', wanted: '1.19' })
  })

  it('passes the cluster and the abort signal', async () => {
    const client = { checkUpgradeReadiness: vi.fn(async () => response()) }
    const signal = new AbortController().signal
    await checkUpgradeReadiness(client as never, 'prod', signal)
    expect(client.checkUpgradeReadiness).toHaveBeenCalledWith({ clusterId: 'prod' }, { signal })
  })
})

describe('Wails UpgradeService', () => {
  it('hands the binding\'s answer through: it is already the shared shape', async () => {
    // As desktop/backend/upgrade.go writes it (JSON keys and enum strings).
    const binding = {
      serverVersion: 'v1.31.4', currentMinor: '1.31', platform: 'kubernetes', notApplicable: '',
      steps: [{ from: '1.31', to: '1.32', available: true, noApiData: false }],
      findings: [{
        check: 'removed-apis', severity: 'blocker', step: '1.32', title: 't', detail: '', action: '',
        evidence: ['Requests since the API server started: WATCH 7.'], timing: 'before-control-plane',
        signal: 'metric', lastSeen: '', objects: [], moreObjects: 0,
      }],
      coverage: [{ check: 'api-requests', state: 'checked', note: '', scanned: 0, total: 0 }],
      support: [], dataDate: '2026-12-13', apiDataMinor: '1.37', checkedAt: '2026-12-13T12:00:00Z', rulesDate: '2026-12-13',
      components: [],
    }
    CheckUpgradeReadiness.mockResolvedValue(binding)
    const report = await wailsCheck('prod')
    expect(CheckUpgradeReadiness).toHaveBeenCalledWith('prod')
    expect(report.findings[0].severity).toBe('blocker')
    expect(report.findings[0].evidence).toEqual(['Requests since the API server started: WATCH 7.'])
    expect(Object.keys(report).sort()).toEqual(Object.keys(mapUpgradeReport(response())).sort())
  })
})
