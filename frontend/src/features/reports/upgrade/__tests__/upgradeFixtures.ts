/**
 * upgradeFixtures.ts — a sample upgrade report for the Upgrade tab's tests:
 * an EKS cluster at 1.31 with three steps (1.34 not out on EKS yet), a blocker
 * and a warning on the first step, one finding on each later one, one about
 * the cluster as it is, an add-on's deprecated API, one refused check, and
 * two components: CoreDNS too old from 1.33, kube-proxy following the control
 * plane; and a third-party component apart.
 */
import type { UpgradeComponent, UpgradeFinding, UpgradeReport } from '@/services/adapters/types-upgrade'

export function finding(step: string, severity: UpgradeFinding['severity'], over: Partial<UpgradeFinding> = {}): UpgradeFinding {
  return {
    check: 'removed-apis', severity, step, title: `${severity} ${step}`, detail: '', action: '', evidence: [], timing: '',
    signal: '', lastSeen: '', objects: [], moreObjects: 0,
    ...over,
  }
}

export function sampleComponents(): UpgradeComponent[] {
  const workload = (name: string) => ({ kind: 'Deployment', resourceType: 'apps.deployments', namespace: 'kube-system', name })
  return [
    {
      id: 'coredns', title: 'CoreDNS', version: 'v1.11.1-eksbuild.3', versionNote: '', image: 'eks/coredns:v1.11.1-eksbuild.3',
      install: 'addon', helmRelease: '', workloads: [workload('coredns')], defaultVersion: 'v1.11.1-eksbuild.3',
      steps: [
        { to: '1.32', status: 'ok', wanted: '', timing: '' },
        { to: '1.33', status: 'incompatible', wanted: 'v1.12.1-eksbuild.2', timing: 'before-control-plane' },
        { to: '1.34', status: 'incompatible', wanted: 'v1.12.1-eksbuild.2', timing: 'before-control-plane' },
      ],
      source: 'https://docs.aws.amazon.com/eks/',
    },
    {
      id: 'kube-proxy', title: 'kube-proxy', version: '', versionNote: 'The image is named by digest alone: its version is unknown.',
      image: 'eks/kube-proxy@sha256:abc', install: 'self', helmRelease: '', workloads: [workload('kube-proxy')], defaultVersion: 'v1.31.2-eksbuild.3',
      steps: [
        { to: '1.32', status: 'unknown', wanted: '', timing: '' },
        { to: '1.33', status: 'unknown', wanted: '', timing: '' },
        { to: '1.34', status: 'unknown', wanted: '', timing: '' },
      ],
      source: '',
    },
  ]
}

/** cert-manager by its Helm chart: not declared from 1.33, its version from the chart. */
export function thirdPartyComponent(): UpgradeComponent {
  return {
    id: 'cert-manager', title: 'cert-manager', version: 'v1.15.3', versionNote: 'The version is the Helm chart\'s appVersion.',
    image: 'harbor.corp/library/cm-controller:v1.15.3', install: 'helm', helmRelease: 'infra/cm',
    workloads: [{ kind: 'Deployment', resourceType: 'apps.deployments', namespace: 'infra', name: 'cm' }], defaultVersion: '',
    steps: [
      { to: '1.32', status: 'ok', wanted: '', timing: '' },
      { to: '1.33', status: 'not-declared', wanted: '1.17', timing: 'before-control-plane' },
      { to: '1.34', status: 'not-declared', wanted: '1.19', timing: 'before-control-plane' },
    ],
    source: 'https://cert-manager.io/docs/releases/',
  }
}

export function sampleReport(over: Partial<UpgradeReport> = {}): UpgradeReport {
  return {
    serverVersion: 'v1.31.4-eks-a737599', currentMinor: '1.31', platform: 'eks', notApplicable: '',
    steps: [
      { from: '1.31', to: '1.32', available: true, noApiData: false },
      { from: '1.32', to: '1.33', available: true, noApiData: false },
      { from: '1.33', to: '1.34', available: false, noApiData: false },
    ],
    findings: [
      finding('', 'warning'),
      finding('', 'info', { check: 'addon-apis', title: 'Widget example.com/v1beta1 is deprecated and still used',
        evidence: ['Installed by Helm release kube-system/widget-operator.', 'Requests since the API server started: WATCH 40.'] }),
      finding('1.32', 'blocker', { evidence: ['Requests since the API server started: WATCH 7.'] }),
      finding('1.32', 'warning', { title: 'warning 1.32 second' }),
      finding('1.33', 'info'),
      finding('1.34', 'blocker'),
    ],
    coverage: [{ check: 'drain-pdb', state: 'no-access', note: 'No permission to list PodDisruptionBudgets.', scanned: 0, total: 0 }],
    support: [
      { minor: '1.31', product: 'Amazon EKS', listed: true, released: '2024-09-26', phases: [{ name: 'Standard support', end: '2025-11-26' }] },
      { minor: '1.32', product: 'Amazon EKS', listed: true, released: '2025-01-23', phases: [{ name: 'Standard support', end: '2026-03-23' }] },
    ],
    dataDate: '2026-12-13', apiDataMinor: '1.37', checkedAt: '2026-12-13T12:00:00Z', rulesDate: '2026-12-13',
    components: sampleComponents(),
    ...over,
  }
}
