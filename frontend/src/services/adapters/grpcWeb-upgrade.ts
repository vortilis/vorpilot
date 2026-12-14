/**
 * grpcWeb-upgrade.ts — UpgradeService for GrpcWebAdapter: the unary
 * CheckUpgradeReadiness and the mapping of its answer to the shared types
 * (the same shape the Wails binding gives).
 */
import type { Client } from '@connectrpc/connect'
import { timestampDate, type Timestamp } from '@bufbuild/protobuf/wkt'
import {
  UpgradeComponentInstall as PbInstall,
  UpgradeComponentStatus as PbComponentStatus,
  UpgradeCoverageState as PbCoverageState,
  UpgradeSeverity as PbSeverity,
  UpgradeTiming as PbTiming,
} from '@/gen/scout/v1/upgrade_pb.js'
import type {
  CheckUpgradeReadinessResponse,
  UpgradeComponent as PbComponent,
  UpgradeObject as PbObject,
  UpgradeService,
} from '@/gen/scout/v1/upgrade_pb.js'
import type {
  UpgradeComponent,
  UpgradeComponentInstall,
  UpgradeComponentStatus,
  UpgradeCoverageState,
  UpgradeObject,
  UpgradeReport,
  UpgradeSeverity,
  UpgradeTiming,
} from './types-upgrade'

export async function checkUpgradeReadiness(
  client: Client<typeof UpgradeService>,
  clusterId: string,
  signal?: AbortSignal,
): Promise<UpgradeReport> {
  return mapUpgradeReport(await client.checkUpgradeReadiness({ clusterId }, { signal }))
}

const SEVERITIES: Record<number, UpgradeSeverity> = {
  [PbSeverity.INFO]: 'info',
  [PbSeverity.WARNING]: 'warning',
  [PbSeverity.BLOCKER]: 'blocker',
}

const TIMINGS: Record<number, UpgradeTiming> = {
  [PbTiming.BEFORE_CONTROL_PLANE]: 'before-control-plane',
  [PbTiming.AFTER_CONTROL_PLANE]: 'after-control-plane',
  [PbTiming.BEFORE_NODES]: 'before-nodes',
}

const COVERAGE: Record<number, UpgradeCoverageState> = {
  [PbCoverageState.CHECKED]: 'checked',
  [PbCoverageState.PARTIAL]: 'partial',
  [PbCoverageState.NO_ACCESS]: 'no-access',
  [PbCoverageState.NO_DATA]: 'no-data',
  [PbCoverageState.NOT_APPLICABLE]: 'not-applicable',
  [PbCoverageState.FAILED]: 'failed',
}

const INSTALLS: Record<number, UpgradeComponentInstall> = {
  [PbInstall.ADDON]: 'addon',
  [PbInstall.HELM]: 'helm',
  [PbInstall.SELF]: 'self',
}

const COMPONENT_STATUSES: Record<number, UpgradeComponentStatus> = {
  [PbComponentStatus.OK]: 'ok',
  [PbComponentStatus.UPDATE]: 'update',
  [PbComponentStatus.INCOMPATIBLE]: 'incompatible',
  [PbComponentStatus.NOT_DECLARED]: 'not-declared',
  [PbComponentStatus.UNKNOWN]: 'unknown',
}

function iso(ts: Timestamp | undefined): string {
  return ts ? timestampDate(ts).toISOString() : ''
}

function mapObject(o: PbObject): UpgradeObject {
  return { kind: o.kind, resourceType: o.resourceType, namespace: o.namespace, name: o.name }
}

function mapComponent(c: PbComponent): UpgradeComponent {
  return {
    id: c.id,
    title: c.title,
    version: c.version,
    versionNote: c.versionNote,
    image: c.image,
    install: INSTALLS[c.install] ?? 'self',
    helmRelease: c.helmRelease,
    workloads: c.workloads.map(mapObject),
    defaultVersion: c.defaultVersion,
    steps: c.steps.map(step => ({
      to: step.to, status: COMPONENT_STATUSES[step.status] ?? 'unknown', wanted: step.wanted, timing: TIMINGS[step.timing] ?? '',
    })),
    source: c.source,
  }
}

/** Maps the proto answer to the shared report. */
export function mapUpgradeReport(resp: CheckUpgradeReadinessResponse): UpgradeReport {
  return {
    serverVersion: resp.serverVersion,
    currentMinor: resp.currentMinor,
    platform: resp.platform,
    notApplicable: resp.notApplicable,
    steps: resp.steps.map(step => ({ from: step.from, to: step.to, available: step.available, noApiData: step.noApiData })),
    findings: resp.findings.map(finding => ({
      check: finding.check,
      severity: SEVERITIES[finding.severity] ?? 'info',
      step: finding.step,
      title: finding.title,
      detail: finding.detail,
      action: finding.action,
      evidence: [...finding.evidence],
      timing: TIMINGS[finding.timing] ?? '',
      signal: finding.signal,
      lastSeen: iso(finding.lastSeen),
      objects: finding.objects.map(mapObject),
      moreObjects: finding.moreObjects,
    })),
    coverage: resp.coverage.map(c => ({
      check: c.check, state: COVERAGE[c.state] ?? 'failed', note: c.note, scanned: c.scanned, total: c.total,
    })),
    support: resp.support.map(s => ({
      minor: s.minor, product: s.product, listed: s.listed, released: s.released,
      phases: s.phases.map(p => ({ name: p.name, end: p.end })),
    })),
    dataDate: resp.dataDate,
    apiDataMinor: resp.apiDataMinor,
    checkedAt: iso(resp.checkedAt),
    rulesDate: resp.rulesDate,
    components: resp.components.map(mapComponent),
  }
}
