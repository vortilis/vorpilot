/**
 * upgradeView.ts — what the Upgrade tab shows of a report for a target: the
 * targets to pick from, the steps up to the target with their findings, the
 * findings about the cluster as it is, the counts, each component's status on
 * the way to the target, whether the built-in data is old, and the labels of
 * severities, timings, checks, coverage and components. Pure; the tab draws
 * it, the Markdown export (upgradeMarkdown) writes it.
 */
import type {
  UpgradeComponent, UpgradeComponentInstall, UpgradeComponentStatus, UpgradeComponentStep, UpgradeCoverage,
  UpgradeCoverageState, UpgradeFinding, UpgradeReport, UpgradeSeverity, UpgradeStep, UpgradeSupport, UpgradeTiming,
} from '@/services/adapters/types-upgrade'

/** Built-in data older than this is marked: nothing refreshes it at run time. */
export const STALE_DATA_DAYS = 120

export interface StepView {
  step: UpgradeStep
  findings: UpgradeFinding[]
}

/** Check id of the add-ons' deprecated APIs: a group of their own, not the upgrade's. */
export const ADDON_CHECK = 'addon-apis'

export interface UpgradeView {
  /** The steps from the current minor up to the target, each with its findings. */
  steps: StepView[]
  /** Findings about the cluster as it is, whatever the target (add-ons' aside). */
  general: UpgradeFinding[]
  /** Deprecated versions of add-ons' custom resources: a Kubernetes upgrade does not remove them. */
  addons: UpgradeFinding[]
  /** Findings shown (general and the steps up to the target), by severity. */
  counts: Record<UpgradeSeverity, number>
  /** Findings of steps past the target. */
  later: number
}

/** The minors the report can be read for, oldest first. */
export function targetsOf(report: UpgradeReport): string[] {
  return report.steps.map((step) => step.to)
}

/** The target to show: the requested one when the report has it, else the next minor. */
export function resolveTarget(report: UpgradeReport, requested: string | undefined): string | null {
  const targets = targetsOf(report)
  if (requested && targets.includes(requested)) return requested
  return targets[0] ?? null
}

/**
 * The report as seen for target (null: no newer minor known). An add-on API
 * finding due before the upgrade (a provider's CRD, updated with the cluster)
 * is the upgrade's: it goes with the general findings, not the add-ons'.
 */
export function viewOf(report: UpgradeReport, target: string | null): UpgradeView {
  const counts: Record<UpgradeSeverity, number> = { blocker: 0, warning: 0, info: 0 }
  const targetFree = report.findings.filter((f) => f.step === '')
  const isAddon = (f: UpgradeFinding) => f.check === ADDON_CHECK && f.timing === ''
  const general = targetFree.filter((f) => !isAddon(f))
  const addons = targetFree.filter(isAddon)
  const lastIndex = target ? report.steps.findIndex((s) => s.to === target) : -1
  const shown = report.steps.slice(0, lastIndex + 1)
  const steps = shown.map((step) => ({ step, findings: report.findings.filter((f) => f.step === step.to) }))
  for (const finding of [...targetFree, ...steps.flatMap((s) => s.findings)]) counts[finding.severity]++
  const shownSteps = new Set(shown.map((s) => s.to))
  const later = report.findings.filter((f) => f.step !== '' && !shownSteps.has(f.step)).length
  return { steps, general, addons, counts, later }
}

/** Whether a finding's card starts open: blockers are, the rest start folded. */
export function openByDefault(finding: UpgradeFinding): boolean {
  return finding.severity === 'blocker'
}

/**
 * The date the built-in data is as of: the older of the support data's and the
 * rules' (YYYY-MM-DD compares as text). A server that sends no rules date has
 * only the support data.
 */
export function dataAsOf(report: Pick<UpgradeReport, 'dataDate' | 'rulesDate'>): string {
  if (!report.rulesDate) return report.dataDate
  return report.rulesDate < report.dataDate ? report.rulesDate : report.dataDate
}

/** Whether the data dated dataDate (YYYY-MM-DD) is older than STALE_DATA_DAYS at now. */
export function isStale(dataDate: string, now: Date = new Date()): boolean {
  const date = Date.parse(`${dataDate}T00:00:00Z`)
  if (Number.isNaN(date)) return false
  return now.getTime() - date > STALE_DATA_DAYS * 24 * 60 * 60 * 1000
}

export const PLATFORM_TITLES: Record<string, string> = {
  kubernetes: 'Kubernetes', eks: 'Amazon EKS', gke: 'GKE', aks: 'AKS', k3s: 'k3s', rke2: 'RKE2', openshift: 'OpenShift',
}

export const SEVERITY_LABELS: Record<UpgradeSeverity, string> = { blocker: 'Blocker', warning: 'Warning', info: 'Info' }

/** How many objects a check read: "25000", "20000 of 25000"; '' when it counts none. */
export function countedText(coverage: Pick<UpgradeCoverage, 'scanned' | 'total'>): string {
  if (coverage.total === 0) return ''
  return coverage.scanned === coverage.total ? `${coverage.total}` : `${coverage.scanned} of ${coverage.total}`
}

/** A minor's support phases as one line: "Standard support until 2025-11-26 · …". */
export function phasesText(support: UpgradeSupport): string {
  if (!support.listed) return 'No dates in the data.'
  return support.phases.map((p) => `${p.name} until ${p.end || 'unknown'}`).join(' · ')
}

export const TIMING_LABELS: Record<UpgradeTiming, string> = {
  '': '',
  'before-control-plane': 'Before the control plane upgrade',
  'after-control-plane': 'After the control plane upgrade',
  'before-nodes': 'Before the node upgrade',
}

/** The checks by name, in the order the report lists them. */
export const CHECK_TITLES: Record<string, string> = {
  'support': 'Support dates',
  'node-versions': 'Node versions',
  'kube-proxy': 'kube-proxy version',
  'kube-proxy-mode': 'kube-proxy mode',
  'node-runtime': 'Container runtime',
  'node-cgroup': 'cgroup version',
  'node-os': 'Node OS images',
  'api-requests': 'Requests to deprecated APIs',
  'api-writers': 'Writers of deprecated APIs',
  'helm-apis': 'APIs in Helm releases',
  'helm-kube-version': 'Chart Kubernetes ranges',
  'addon-apis': 'Add-on APIs',
  'drain-pdb': 'PodDisruptionBudgets',
  'drain-pods': 'Pods a drain cannot move',
  'drain-local-volumes': 'Node-local volumes',
  'volume-plugins': 'In-tree volume plugins',
  'components': 'Component versions',
  'unserved-backends': 'Webhooks, APIs and conversions nothing serves',
}

export const INSTALL_LABELS: Record<UpgradeComponentInstall, string> = {
  addon: 'EKS add-on', helm: 'Helm', self: 'By hand or another tool',
}

export const COMPONENT_STATUS_LABELS: Record<UpgradeComponentStatus, string> = {
  'ok': 'Runs',
  'update': 'Update after the upgrade',
  'incompatible': 'Does not run',
  'not-declared': 'Not declared',
  'unknown': 'Unknown',
}

/** A component on the way to a target. */
export interface ComponentView {
  component: UpgradeComponent
  /** The worst of the steps up to the target; null when there is no target. */
  status: UpgradeComponentStatus | null
  /** What to do and when; '' when nothing. */
  action: string
}

const STATUS_RANK: Record<UpgradeComponentStatus, number> = { 'ok': 0, 'unknown': 1, 'update': 2, 'not-declared': 3, 'incompatible': 4 }

/**
 * The component as seen for target: its worst status up to the target — of
 * those steps, the first with something to do (the last, for updates that
 * follow the control plane: the newest version). When none of them has an
 * action (a step a version is merely ahead of), the action is the last one
 * any step up to the target asks for.
 */
export function componentView(component: UpgradeComponent, target: string | null): ComponentView {
  const end = target ? component.steps.findIndex((s) => s.to === target) : -1
  const steps = component.steps.slice(0, end + 1)
  if (steps.length === 0) return { component, status: null, action: '' }
  const worst = Math.max(...steps.map((s) => STATUS_RANK[s.status]))
  const same = steps.filter((s) => STATUS_RANK[s.status] === worst)
  const chosen = same[0].status === 'update' ? same[same.length - 1] : (same.find((s) => componentAction(s)) ?? same[0])
  const fallback = [...steps].reverse().find((s) => componentAction(s))
  return { component, status: chosen.status, action: componentAction(chosen) || (fallback ? componentAction(fallback) : '') }
}

/**
 * What a step asks of a component: the version to move to and when; '' when
 * nothing. A release line ("1.17") is its newest patch.
 */
export function componentAction(step: UpgradeComponentStep): string {
  if (!step.wanted) return ''
  const wanted = /^\d+\.\d+$/.test(step.wanted) ? `${step.wanted} (its newest patch)` : step.wanted
  if (step.status === 'update') return `Update to ${wanted} after the control plane upgrade to ${step.to}`
  if (step.status !== 'incompatible' && step.status !== 'not-declared') return ''
  return step.timing === 'after-control-plane'
    ? `Update to ${wanted} right after the control plane upgrade to ${step.to}`
    : `Update to ${wanted} before the control plane upgrade to ${step.to}`
}

export const COVERAGE_LABELS: Record<UpgradeCoverageState, string> = {
  'checked': 'Checked',
  'partial': 'Partly checked',
  'no-access': 'No access',
  'no-data': 'No data',
  'not-applicable': 'Not applicable',
  'failed': 'Failed',
}
