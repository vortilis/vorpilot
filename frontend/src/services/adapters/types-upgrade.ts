/**
 * types-upgrade.ts — UpgradeService types shared by both transports: the
 * upgrade-readiness report of a cluster. Enums are lower-case strings, the
 * same the Wails binding sends (desktop/backend/upgrade.go).
 */

export type UpgradeSeverity = 'info' | 'warning' | 'blocker'
export type UpgradeTiming = '' | 'before-control-plane' | 'after-control-plane' | 'before-nodes'
export type UpgradeCoverageState = 'checked' | 'partial' | 'no-access' | 'no-data' | 'not-applicable' | 'failed'

export interface UpgradeStep {
  from: string
  to: string
  /** The platform offers `to`, by the built-in support data. */
  available: boolean
  /** The built-in API lifecycle table does not cover this step. */
  noApiData: boolean
}

export interface UpgradeObject {
  kind: string
  /** Scout's resource key, for a link; '' when the cluster does not serve the kind. */
  resourceType: string
  namespace: string
  name: string
}

export interface UpgradeFinding {
  /** Stable check id. */
  check: string
  severity: UpgradeSeverity
  /** The minor of the finding's step; '' for the cluster as it is. */
  step: string
  title: string
  detail: string
  action: string
  /** What was seen, one plain sentence each: requests by verb, writers, releases, the installer. */
  evidence: string[]
  timing: UpgradeTiming
  /** metric | helm | managed-fields | last-applied | '' */
  signal: string
  /** RFC 3339; '' when none. */
  lastSeen: string
  objects: UpgradeObject[]
  moreObjects: number
}

export interface UpgradeCoverage {
  check: string
  state: UpgradeCoverageState
  note: string
  scanned: number
  total: number
}

export interface UpgradeSupportPhase {
  name: string
  /** YYYY-MM-DD; '' when unknown. */
  end: string
}

export interface UpgradeSupport {
  minor: string
  product: string
  listed: boolean
  released: string
  phases: UpgradeSupportPhase[]
}

/** How a component was installed: an EKS add-on EKS manages, Helm, or by hand. */
export type UpgradeComponentInstall = 'addon' | 'helm' | 'self'
/**
 * How a component fares on a step; `update`: it runs, but follows the control
 * plane; `not-declared`: its project does not declare the target (it may work).
 */
export type UpgradeComponentStatus = 'ok' | 'update' | 'incompatible' | 'not-declared' | 'unknown'

export interface UpgradeComponentStep {
  to: string
  status: UpgradeComponentStatus
  /** The version to move to; '' when none. */
  wanted: string
  timing: UpgradeTiming
}

/** A recognised component (an EKS add-on or a third-party one) and how it fares on each step. */
export interface UpgradeComponent {
  /** The rule's id: the EKS add-on's name ("coredns") or the project's ("cert-manager"). */
  id: string
  title: string
  /**
   * As its image's tag says, or its Helm chart's appVersion; '' when unknown.
   * versionNote says why it is unknown, or where it was read from when not the image.
   */
  version: string
  versionNote: string
  image: string
  install: UpgradeComponentInstall
  /** namespace/name of the Helm release that installed it. */
  helmRelease: string
  workloads: UpgradeObject[]
  /** The version EKS installs by default on the current minor; '' when none. */
  defaultVersion: string
  /** One per step of the report, in order. */
  steps: UpgradeComponentStep[]
  /** The page its compatibility data comes from (https); '' when none. */
  source: string
}

export interface UpgradeReport {
  serverVersion: string
  currentMinor: string
  /** kubernetes | eks | gke | aks | k3s | rke2 | openshift */
  platform: string
  /** Why the check does not apply; '' when it does. */
  notApplicable: string
  steps: UpgradeStep[]
  findings: UpgradeFinding[]
  coverage: UpgradeCoverage[]
  /** The current minor first, then each step's target. */
  support: UpgradeSupport[]
  /** YYYY-MM-DD of the built-in support data. */
  dataDate: string
  apiDataMinor: string
  /** RFC 3339. */
  checkedAt: string
  /** YYYY-MM-DD the built-in node, kube-proxy and volume rules were last checked. */
  rulesDate: string
  /** The recognised components, by title. */
  components: UpgradeComponent[]
}
