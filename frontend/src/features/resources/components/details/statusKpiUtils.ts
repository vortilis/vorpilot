/**
 * statusKpiUtils.ts — Pure KPI computation functions for workload status sections.
 *
 * Each computeXxxKpis() function takes raw spec/status objects and returns KpiItem[].
 * Shared helpers: computeReadyColor, computeSelectorChips, formatDuration.
 * No Vue dependency — all functions are pure and directly testable.
 *
 * LOC note: ~803 lines. If more KPI functions are added in future,
 * split into statusKpiUtils.core.ts and statusKpiUtils.networking.ts etc.
 */
import { formatRelativeTime } from '@/utils/formatRelativeTime'

// =============================================================================
// Types
// =============================================================================

/** Single KPI card data for StatusKpiGrid rendering. */
export interface KpiItem {
  /** Card header label (uppercase, small) */
  label: string
  /** Primary metric value displayed large. Optional for chip-only cards (Selector, Schedule). */
  value?: string
  /** Optional sub-line below value (e.g. "25% / 25%") */
  sub?: string
  /** Tailwind semantic class for value color (e.g. 'text-status-success') */
  valueClass?: string
  /** When true: applies kpi-card--alert border (red border) */
  alert?: boolean
  /** When provided: renders chip row instead of value */
  chips?: string[]
  /** Use kpi-value--small font size for value */
  small?: boolean
}

// =============================================================================
// Shared helpers
// =============================================================================

/**
 * Compute Tailwind color class for ready/desired replica ratio.
 * - ready=0 && desired>0 → error (red)
 * - ready<desired → warning (yellow)
 * - ready>=desired → success (green)
 */
export function computeReadyColor(ready: number, desired: number): string {
  if (ready === 0 && desired > 0) return 'text-status-error'
  if (ready < desired) return 'text-status-warning'
  return 'text-status-success'
}

/**
 * Extract selector matchLabels as "key=value" chip strings.
 * Returns empty array if matchLabels is absent or empty.
 */
export function computeSelectorChips(spec: Record<string, unknown> | undefined): string[] {
  const selector = spec?.selector as Record<string, unknown> | undefined
  const matchLabels = selector?.matchLabels as Record<string, string> | undefined
  if (!matchLabels) return []
  return Object.entries(matchLabels).map(([k, v]) => `${k}=${v}`)
}

/**
 * Format duration between two ISO timestamps as human-readable string.
 * If endISO is absent, computes elapsed time from startISO to now with "(running)" suffix.
 */
export function formatDuration(startISO: string, endISO?: string): string {
  const start = new Date(startISO).getTime()
  const end = endISO ? new Date(endISO).getTime() : Date.now()
  const seconds = Math.floor((end - start) / 1000)
  if (seconds < 0) return '0s'
  const h = Math.floor(seconds / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  const s = seconds % 60
  let label: string
  if (h > 0) label = `${h}h ${m}m`
  else if (m > 0) label = `${m}m ${s}s`
  else label = `${s}s`
  return endISO ? label : `${label} (running)`
}

// =============================================================================
// Per-workload KPI functions
// =============================================================================

/** Deployment KPIs: replicas, strategy (rollingUpdate), selector. */
export function computeDeploymentKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const desired = (spec?.replicas as number) ?? 1
  const ready = (status?.readyReplicas as number) ?? 0
  const available = (status?.availableReplicas as number) ?? 0
  const updated = (status?.updatedReplicas as number) ?? 0
  const unavailable = (status?.unavailableReplicas as number) ?? 0

  const strategyObj = spec?.strategy as Record<string, unknown> | undefined
  const strategyType = (strategyObj?.type as string) ?? 'RollingUpdate'
  const ru = strategyType === 'RollingUpdate'
    ? strategyObj?.rollingUpdate as Record<string, unknown> | undefined
    : undefined
  const rollingUpdate = ru ? `${String(ru.maxSurge ?? '25%')} / ${String(ru.maxUnavailable ?? '25%')}` : undefined

  const items: KpiItem[] = [
    { label: 'Ready', value: `${ready}/${desired}`, valueClass: computeReadyColor(ready, desired) },
    { label: 'Available', value: String(available) },
    { label: 'Updated', value: String(updated) },
    { label: 'Strategy', value: strategyType, small: true, sub: rollingUpdate },
  ]
  if (unavailable > 0) {
    items.push({ label: 'Unavailable', value: String(unavailable), valueClass: 'text-status-error', alert: true })
  }
  const chips = computeSelectorChips(spec)
  if (chips.length > 0) {
    items.push({ label: 'Selector', chips })
  }
  return items
}

/** StatefulSet KPIs: replicas, strategy, pod management, service, revision diff. */
export function computeStatefulSetKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const desired = (spec?.replicas as number) ?? 1
  const ready = (status?.readyReplicas as number) ?? 0
  const current = (status?.currentReplicas as number) ?? 0
  const updated = (status?.updatedReplicas as number) ?? 0
  const available = (status?.availableReplicas as number) ?? 0

  const strategyObj = spec?.updateStrategy as Record<string, unknown> | undefined
  const strategyType = (strategyObj?.type as string) ?? 'RollingUpdate'
  const podManagement = (spec?.podManagementPolicy as string) ?? 'OrderedReady'
  const serviceName = (spec?.serviceName as string) ?? ''
  const currentRevision = (status?.currentRevision as string) ?? ''
  const updateRevision = (status?.updateRevision as string) ?? ''

  const items: KpiItem[] = [
    { label: 'Ready', value: `${ready}/${desired}`, valueClass: computeReadyColor(ready, desired) },
    { label: 'Current', value: String(current) },
    { label: 'Updated', value: String(updated) },
    { label: 'Available', value: String(available) },
    { label: 'Strategy', value: strategyType, small: true },
    { label: 'Pod Mgmt', value: podManagement, small: true },
  ]
  if (serviceName) {
    items.push({ label: 'Service', value: serviceName, small: true })
  }
  if (currentRevision && updateRevision && currentRevision !== updateRevision) {
    items.push({ label: 'Revision', value: '→', small: true, sub: `${currentRevision.slice(-8)} → ${updateRevision.slice(-8)}`, valueClass: 'text-status-warning' })
  }
  const chips = computeSelectorChips(spec)
  if (chips.length > 0) {
    items.push({ label: 'Selector', chips })
  }
  return items
}

/** DaemonSet KPIs: per-node counts, misscheduled/unavailable alerts, strategy. */
export function computeDaemonSetKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const desired = (status?.desiredNumberScheduled as number) ?? 0
  const ready = (status?.numberReady as number) ?? 0
  const currentScheduled = (status?.currentNumberScheduled as number) ?? 0
  const updatedScheduled = (status?.updatedNumberScheduled as number) ?? 0
  const available = (status?.numberAvailable as number) ?? 0
  const misscheduled = (status?.numberMisscheduled as number) ?? 0
  const unavailable = (status?.numberUnavailable as number) ?? 0

  const strategyObj = spec?.updateStrategy as Record<string, unknown> | undefined
  const strategyType = (strategyObj?.type as string) ?? 'RollingUpdate'

  const items: KpiItem[] = [
    { label: 'Nodes Ready', value: `${ready}/${desired}`, valueClass: computeReadyColor(ready, desired) },
    { label: 'Current', value: String(currentScheduled) },
    { label: 'Updated', value: String(updatedScheduled) },
    { label: 'Available', value: String(available) },
    { label: 'Strategy', value: strategyType, small: true },
  ]
  if (misscheduled > 0) {
    items.push({ label: 'Misscheduled', value: String(misscheduled), valueClass: 'text-status-error', alert: true })
  }
  if (unavailable > 0) {
    items.push({ label: 'Unavailable', value: String(unavailable), valueClass: 'text-status-error', alert: true })
  }
  const chips = computeSelectorChips(spec)
  if (chips.length > 0) {
    items.push({ label: 'Selector', chips })
  }
  return items
}

/** ReplicaSet KPIs: replicas, available, fullyLabeled, selector. */
export function computeReplicaSetKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const desired = (spec?.replicas as number) ?? 1
  const ready = (status?.readyReplicas as number) ?? 0
  const available = (status?.availableReplicas as number) ?? 0
  const fullyLabeled = (status?.fullyLabeledReplicas as number) ?? 0

  const items: KpiItem[] = [
    { label: 'Ready', value: `${ready}/${desired}`, valueClass: computeReadyColor(ready, desired) },
    { label: 'Available', value: String(available) },
    { label: 'Fully Labeled', value: String(fullyLabeled) },
  ]
  const chips = computeSelectorChips(spec)
  if (chips.length > 0) {
    items.push({ label: 'Selector', chips })
  }
  return items
}

/** Job KPIs: active/succeeded/failed, completions, duration, limits. */
export function computeJobKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const active = (status?.active as number) ?? 0
  const succeeded = (status?.succeeded as number) ?? 0
  const failed = (status?.failed as number) ?? 0
  const completions = spec?.completions as number | undefined
  const parallelism = (spec?.parallelism as number) ?? 1
  const backoffLimit = spec?.backoffLimit as number | undefined
  const activeDeadline = spec?.activeDeadlineSeconds as number | undefined
  const startTime = status?.startTime as string | undefined
  const completionTime = status?.completionTime as string | undefined

  const items: KpiItem[] = [
    { label: 'Active', value: String(active), valueClass: active > 0 ? 'text-status-success' : undefined },
    { label: 'Succeeded', value: String(succeeded), valueClass: succeeded > 0 ? 'text-status-success' : undefined },
  ]
  if (failed > 0) {
    items.push({ label: 'Failed', value: String(failed), valueClass: 'text-status-error', alert: true })
  } else {
    items.push({ label: 'Failed', value: '0' })
  }
  if (completions != null) {
    items.push({ label: 'Completions', value: `${succeeded}/${completions}` })
  }
  if (startTime) {
    items.push({ label: 'Duration', value: formatDuration(startTime, completionTime), small: true })
  }
  items.push({ label: 'Parallelism', value: String(parallelism) })
  if (backoffLimit != null) {
    items.push({ label: 'Backoff Limit', value: String(backoffLimit) })
  }
  if (activeDeadline != null) {
    items.push({ label: 'Deadline', value: `${activeDeadline}s`, small: true })
  }
  return items
}

/**
 * CronJob KPIs: schedule, suspend, active jobs, last run times, history limits.
 * Note: formatRelativeTime produces a static snapshot (e.g. "3m ago") —
 * does not auto-update. Consistent with createdAgo in GenericDetail.
 */
export function computeCronJobKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const schedule = (spec?.schedule as string) ?? ''
  const suspend = (spec?.suspend as boolean) ?? false
  const concurrencyPolicy = (spec?.concurrencyPolicy as string) ?? 'Allow'
  const successLimit = (spec?.successfulJobsHistoryLimit as number) ?? 3
  const failedLimit = (spec?.failedJobsHistoryLimit as number) ?? 1
  const activeJobs = (status?.active as unknown[] | undefined)?.length ?? 0
  const lastSchedule = status?.lastScheduleTime as string | undefined
  const lastSuccessful = status?.lastSuccessfulTime as string | undefined

  const items: KpiItem[] = []
  if (schedule) {
    items.push({ label: 'Schedule', chips: [schedule] })
  }
  items.push({
    label: 'Suspend',
    value: suspend ? 'Yes' : 'No',
    valueClass: suspend ? 'text-status-warning' : 'text-status-success',
  })
  items.push({ label: 'Active Jobs', value: String(activeJobs), valueClass: activeJobs > 0 ? 'text-status-success' : undefined })
  if (lastSchedule) {
    items.push({ label: 'Last Schedule', value: formatRelativeTime(lastSchedule), small: true })
  }
  if (lastSuccessful) {
    items.push({ label: 'Last Successful', value: formatRelativeTime(lastSuccessful), small: true })
  }
  items.push({ label: 'Concurrency', value: concurrencyPolicy, small: true })
  items.push({ label: 'History', value: `${successLimit} / ${failedLimit}`, small: true, sub: 'success / failed' })
  return items
}

// =============================================================================
// KPI functions of the less common kinds
// =============================================================================

/** ServiceAccount KPIs: imagePullSecrets count, secrets count. */
export function computeServiceAccountKpis(
  _spec: Record<string, unknown> | undefined,
  resource: Record<string, unknown> | undefined,
): KpiItem[] {
  // imagePullSecrets and secrets are root-level fields on ServiceAccount (not under spec)
  const pullSecrets = (resource?.imagePullSecrets as unknown[] | undefined) ?? []
  const secrets = (resource?.secrets as unknown[] | undefined) ?? []
  const items: KpiItem[] = [
    { label: 'Image Pull Secrets', value: String(pullSecrets.length) },
    { label: 'Mountable Secrets', value: String(secrets.length) },
  ]
  // Chips for secret names if few enough to display
  if (pullSecrets.length > 0 && pullSecrets.length <= 5) {
    const names = pullSecrets.map(s => (s as Record<string, string>).name).filter(Boolean)
    if (names.length > 0) items.push({ label: 'Pull Secret Names', chips: names, small: true })
  }
  return items
}

/** PriorityClass KPIs: value, globalDefault, preemptionPolicy. */
export function computePriorityClassKpis(
  resource: Record<string, unknown> | undefined,
): KpiItem[] {
  // PriorityClass has flat fields on the resource root (not under spec)
  const value = resource?.value as number | undefined
  const globalDefault = (resource?.globalDefault as boolean) ?? false
  const preemptionPolicy = (resource?.preemptionPolicy as string) ?? 'PreemptLowerPriority'
  return [
    { label: 'Value', value: value != null ? String(value) : '—' },
    {
      label: 'Global Default',
      value: globalDefault ? 'Yes' : 'No',
      valueClass: globalDefault ? 'text-status-warning' : undefined,
    },
    { label: 'Preemption', value: preemptionPolicy, small: true },
  ]
}

/** IngressClass KPIs: controller, parameters group/kind/name/scope. */
export function computeIngressClassKpis(
  spec: Record<string, unknown> | undefined,
): KpiItem[] {
  // spec.controller = string (required), spec.parameters = { apiGroup?, kind, name, namespace?, scope? }
  const controller = (spec?.controller as string) ?? '—'
  const params = spec?.parameters as Record<string, string> | undefined
  const items: KpiItem[] = [
    { label: 'Controller', value: controller, small: true },
  ]
  if (params) {
    const paramStr = [params.apiGroup, params.kind, params.name].filter(Boolean).join('/')
    items.push({ label: 'Parameters', value: paramStr, small: true })
    if (params.scope) items.push({ label: 'Scope', value: params.scope, small: true })
  }
  return items
}

/** StorageClass KPIs: provisioner, reclaimPolicy, bindingMode, allowVolumeExpansion, parameters count. */
export function computeStorageClassKpis(
  resource: Record<string, unknown> | undefined,
): KpiItem[] {
  // StorageClass has flat fields on resource root (provisioner, reclaimPolicy, etc.)
  const provisioner = (resource?.provisioner as string) ?? '—'
  const reclaimPolicy = (resource?.reclaimPolicy as string) ?? 'Delete'
  const bindingMode = (resource?.volumeBindingMode as string) ?? 'Immediate'
  const allowExpansion = (resource?.allowVolumeExpansion as boolean) ?? false
  const params = resource?.parameters as Record<string, string> | undefined
  const paramCount = params ? Object.keys(params).length : 0
  const items: KpiItem[] = [
    { label: 'Provisioner', value: provisioner, small: true },
    { label: 'Reclaim Policy', value: reclaimPolicy, small: true },
    { label: 'Binding Mode', value: bindingMode, small: true },
    {
      label: 'Allow Expansion',
      value: allowExpansion ? 'Yes' : 'No',
      valueClass: allowExpansion ? 'text-status-success' : undefined,
    },
  ]
  if (paramCount > 0) {
    items.push({ label: 'Parameters', value: String(paramCount), small: true })
  }
  return items
}

/** CertificateSigningRequest KPIs: signerName, requestor (username), status, usages. */
export function computeCsrKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  // spec.signerName, spec.username, spec.usages (string[])
  // status.conditions to derive approval status
  const signerName = (spec?.signerName as string) ?? '—'
  const username = (spec?.username as string) ?? '—'
  const usages = (spec?.usages as string[] | undefined) ?? []
  const conditions = (status?.conditions as Array<Record<string, string>> | undefined) ?? []
  const approved = conditions.some(c => c.type === 'Approved')
  const denied = conditions.some(c => c.type === 'Denied')
  const statusLabel = denied ? 'Denied' : approved ? 'Approved' : 'Pending'
  const statusClass = denied
    ? 'text-status-error'
    : approved
      ? 'text-status-success'
      : 'text-status-warning'
  const items: KpiItem[] = [
    { label: 'Signer', value: signerName, small: true },
    { label: 'Requestor', value: username, small: true },
    { label: 'Status', value: statusLabel, valueClass: statusClass },
  ]
  if (usages.length > 0) {
    items.push({ label: 'Usages', chips: usages })
  }
  return items
}

/**
 * ReplicationController KPIs: replicas (same counts as ReplicaSet), flat selector chips.
 * Unlike ReplicaSet, RC uses a flat spec.selector map (not spec.selector.matchLabels).
 * Cannot reuse computeSelectorChips() which expects matchLabels nesting.
 */
export function computeReplicationControllerKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const desired = (spec?.replicas as number) ?? 1
  const ready = (status?.readyReplicas as number) ?? 0
  const available = (status?.availableReplicas as number) ?? 0
  const fullyLabeled = (status?.fullyLabeledReplicas as number) ?? 0

  const items: KpiItem[] = [
    { label: 'Ready', value: `${ready}/${desired}`, valueClass: computeReadyColor(ready, desired) },
    { label: 'Available', value: String(available) },
    { label: 'Fully Labeled', value: String(fullyLabeled) },
  ]
  // RC selector is a flat map at spec.selector (NOT spec.selector.matchLabels)
  const selector = spec?.selector as Record<string, string> | undefined
  if (selector) {
    const chips = Object.entries(selector).map(([k, v]) => `${k}=${v}`)
    if (chips.length > 0) {
      items.push({ label: 'Selector', chips })
    }
  }
  return items
}

// =============================================================================
// KPI functions of autoscalers, volumes and budgets
// =============================================================================

/**
 * HPA KPIs: target reference, min/max/current replicas, behavior summary.
 * spec.scaleTargetRef: { kind, name }
 * spec.minReplicas, spec.maxReplicas
 * status.currentReplicas, status.desiredReplicas
 */
export function computeHpaKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const ref = spec?.scaleTargetRef as Record<string, string> | undefined
  const targetRef = ref ? `${ref.kind}/${ref.name}` : '—'
  const minReplicas = (spec?.minReplicas as number) ?? 1
  const maxReplicas = (spec?.maxReplicas as number) ?? 1
  const current = (status?.currentReplicas as number) ?? 0
  const desired = (status?.desiredReplicas as number) ?? 0

  const items: KpiItem[] = [
    { label: 'Target', value: targetRef, small: true },
    { label: 'Min', value: String(minReplicas) },
    { label: 'Max', value: String(maxReplicas) },
    { label: 'Current', value: String(current), valueClass: computeReadyColor(current, desired) },
    { label: 'Desired', value: String(desired) },
  ]

  // Parse spec.behavior.scaleUp / scaleDown for stabilizationWindowSeconds if present
  const behavior = spec?.behavior as Record<string, unknown> | undefined
  if (behavior) {
    const scaleUp = behavior.scaleUp as Record<string, unknown> | undefined
    const scaleDown = behavior.scaleDown as Record<string, unknown> | undefined
    if (scaleUp?.stabilizationWindowSeconds != null) {
      items.push({ label: 'Scale Up Window', value: `${scaleUp.stabilizationWindowSeconds}s`, small: true })
    }
    if (scaleDown?.stabilizationWindowSeconds != null) {
      items.push({ label: 'Scale Down Window', value: `${scaleDown.stabilizationWindowSeconds}s`, small: true })
    }
  }

  return items
}

/**
 * PersistentVolume KPIs: capacity, access modes, reclaim policy, phase, claim ref, storageClass.
 * Source type chip from spec keys (nfs/hostPath/csi/gcePersistentDisk/awsElasticBlockStore/etc.)
 */
export function computePvKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const capacity = spec?.capacity as Record<string, string> | undefined
  const storage = capacity?.storage ?? '—'
  const accessModes = (spec?.accessModes as string[] | undefined) ?? []
  const reclaimPolicy = (spec?.persistentVolumeReclaimPolicy as string) ?? '—'
  const storageClass = (spec?.storageClassName as string) ?? '—'
  const phase = (status?.phase as string) ?? '—'

  // Derive phase color
  const phaseClass =
    phase === 'Bound' ? 'text-status-success'
    : phase === 'Available' ? 'text-status-info'
    : phase === 'Released' ? 'text-status-warning'
    : phase === 'Failed' ? 'text-status-error'
    : undefined

  const claimRef = spec?.claimRef as Record<string, string> | undefined
  const claim = claimRef ? `${claimRef.namespace}/${claimRef.name}` : undefined

  // Detect source type by iterating known source keys in spec
  const SOURCE_KEYS = ['nfs', 'hostPath', 'csi', 'gcePersistentDisk', 'awsElasticBlockStore',
    'azureDisk', 'azureFile', 'fc', 'iscsi', 'local', 'glusterfs', 'rbd']
  const sourceType = SOURCE_KEYS.find(k => spec?.[k] != null) ?? 'unknown'

  const items: KpiItem[] = [
    { label: 'Capacity', value: storage },
    { label: 'Phase', value: phase, valueClass: phaseClass },
    { label: 'Reclaim Policy', value: reclaimPolicy, small: true },
    { label: 'StorageClass', value: storageClass, small: true },
    { label: 'Source', value: sourceType, small: true },
  ]
  if (accessModes.length > 0) {
    items.push({ label: 'Access Modes', chips: accessModes })
  }
  if (claim) {
    items.push({ label: 'Claim', value: claim, small: true })
  }
  return items
}

/**
 * PersistentVolumeClaim KPIs: phase, volume name, capacity, access modes, storageClass, volumeMode.
 */
export function computePvcKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const phase = (status?.phase as string) ?? '—'
  const phaseClass =
    phase === 'Bound' ? 'text-status-success'
    : phase === 'Pending' ? 'text-status-warning'
    : phase === 'Lost' ? 'text-status-error'
    : undefined

  const volumeName = (spec?.volumeName as string) ?? (status?.volumeName as string) ?? '—'
  const storageClass = (spec?.storageClassName as string) ?? '—'
  const volumeMode = (spec?.volumeMode as string) ?? 'Filesystem'

  const capacity = status?.capacity as Record<string, string> | undefined
  const storage = capacity?.storage ?? (spec?.resources as Record<string, Record<string, string>> | undefined)?.requests?.storage ?? '—'

  const accessModes = (status?.accessModes as string[] | undefined) ?? (spec?.accessModes as string[] | undefined) ?? []

  const items: KpiItem[] = [
    { label: 'Phase', value: phase, valueClass: phaseClass },
    { label: 'Volume', value: volumeName, small: true },
    { label: 'Capacity', value: storage },
    { label: 'StorageClass', value: storageClass, small: true },
    { label: 'Volume Mode', value: volumeMode, small: true },
  ]
  if (accessModes.length > 0) {
    items.push({ label: 'Access Modes', chips: accessModes })
  }
  return items
}

/**
 * PodDisruptionBudget KPIs: minAvailable/maxUnavailable, selector chips, status counts.
 * spec.minAvailable or spec.maxUnavailable (one is set, other is absent)
 * status: currentHealthy, desiredHealthy, disruptionsAllowed, expectedPods
 */
export function computePdbKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const minAvailable = spec?.minAvailable as string | number | undefined
  const maxUnavailable = spec?.maxUnavailable as string | number | undefined

  const currentHealthy = (status?.currentHealthy as number) ?? 0
  const desiredHealthy = (status?.desiredHealthy as number) ?? 0
  const disruptionsAllowed = (status?.disruptionsAllowed as number) ?? 0
  const expectedPods = (status?.expectedPods as number) ?? 0

  const items: KpiItem[] = []

  if (minAvailable != null) {
    items.push({ label: 'Min Available', value: String(minAvailable) })
  }
  if (maxUnavailable != null) {
    items.push({ label: 'Max Unavailable', value: String(maxUnavailable) })
  }

  items.push(
    {
      label: 'Healthy',
      value: `${currentHealthy}/${desiredHealthy}`,
      valueClass: computeReadyColor(currentHealthy, desiredHealthy),
    },
    { label: 'Disruptions Allowed', value: String(disruptionsAllowed),
      valueClass: disruptionsAllowed > 0 ? 'text-status-success' : 'text-status-warning' },
    { label: 'Expected Pods', value: String(expectedPods) },
  )

  // Reuse computeSelectorChips for matchLabels selector
  const chips = computeSelectorChips(spec)
  if (chips.length > 0) {
    items.push({ label: 'Selector', chips })
  }

  return items
}

// =============================================================================
// Partial resource KPI functions (Pod, Service, Node, Namespace, Secret)
// =============================================================================

/**
 * Pod Status KPIs: phase, QoS class, node name, pod IPs, start time.
 * Fields are at status.* (phase, qosClass, podIPs, startTime) except nodeName at spec.nodeName.
 * status.phase: string (Running/Pending/Succeeded/Failed/Unknown)
 * status.qosClass: string (Guaranteed/Burstable/BestEffort)
 * status.podIPs: [{ip}]
 * status.startTime: ISO string
 */
export function computePodStatusKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const phase = (status?.phase as string) ?? '—'
  const phaseClass =
    phase === 'Running' ? 'text-status-success'
    : phase === 'Pending' ? 'text-status-warning'
    : phase === 'Succeeded' ? 'text-status-info'
    : phase === 'Failed' ? 'text-status-error'
    : undefined

  const qosClass = (status?.qosClass as string) ?? '—'
  // Node name is at spec.nodeName (K8s API), not status
  const nodeName = (spec?.nodeName as string) ?? '—'

  const podIPs = (status?.podIPs as Array<{ ip: string }> | undefined) ?? []
  const ipChips = podIPs.map(p => p.ip).filter(Boolean)

  const startTime = status?.startTime as string | undefined

  const items: KpiItem[] = [
    { label: 'Phase', value: phase, valueClass: phaseClass, small: true },
    { label: 'QoS Class', value: qosClass, small: true },
    { label: 'Node', value: nodeName, small: true },
  ]
  if (startTime) {
    items.push({ label: 'Start Time', value: formatRelativeTime(startTime), small: true })
  }
  if (ipChips.length > 0) {
    items.push({ label: 'Pod IPs', chips: ipChips })
  }
  return items
}

/**
 * Service KPIs: type, clusterIP, external IPs, ports, sessionAffinity, selector chips.
 * spec.selector is a flat map (NOT matchLabels) — cannot use computeSelectorChips().
 * spec.ports[]: { port, targetPort, protocol, name? }
 * status.loadBalancer.ingress[]: { ip?, hostname? }
 */
export function computeServiceKpis(
  spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const svcType = (spec?.type as string) ?? 'ClusterIP'
  const clusterIP = (spec?.clusterIP as string) ?? '—'
  const sessionAffinity = (spec?.sessionAffinity as string) ?? 'None'

  // External IPs: from spec.externalIPs or status.loadBalancer.ingress
  const specExternalIPs = (spec?.externalIPs as string[] | undefined) ?? []
  const lbIngress = (status?.loadBalancer as Record<string, unknown> | undefined)?.ingress as
    Array<{ ip?: string; hostname?: string }> | undefined ?? []
  const lbIPs = lbIngress.map(i => i.ip ?? i.hostname ?? '').filter(Boolean)
  const externalIPs = [...specExternalIPs, ...lbIPs]

  // Ports: format as "port:targetPort/protocol"
  const ports = (spec?.ports as Array<Record<string, unknown>> | undefined) ?? []
  const portChips = ports.map(p => {
    const port = p.port as number
    const target = p.targetPort as string | number
    const proto = p.protocol as string ?? 'TCP'
    return target != null ? `${port}:${target}/${proto}` : `${port}/${proto}`
  })

  // Selector: flat map (not matchLabels)
  const selector = spec?.selector as Record<string, string> | undefined
  const selectorChips = selector ? Object.entries(selector).map(([k, v]) => `${k}=${v}`) : []

  const items: KpiItem[] = [
    { label: 'Type', value: svcType, small: true },
    { label: 'Cluster IP', value: clusterIP, small: true },
    { label: 'Session Affinity', value: sessionAffinity, small: true },
  ]
  if (portChips.length > 0) {
    items.push({ label: 'Ports', chips: portChips })
  }
  if (externalIPs.length > 0) {
    items.push({ label: 'External IPs', chips: externalIPs })
  }
  if (selectorChips.length > 0) {
    items.push({ label: 'Selector', chips: selectorChips })
  }
  return items
}

/**
 * Node Status KPIs: addresses (InternalIP, Hostname), OS image, kernel version,
 * container runtime, kubelet version.
 * All fields live at status.nodeInfo.* and status.addresses[].
 * spec is unused — kept for signature parity with other compute functions.
 */
export function computeNodeKpis(
  _spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const nodeInfo = status?.nodeInfo as Record<string, string> | undefined
  const addresses = (status?.addresses as Array<{ type: string; address: string }> | undefined) ?? []

  const internalIP = addresses.find(a => a.type === 'InternalIP')?.address ?? '—'
  const hostname = addresses.find(a => a.type === 'Hostname')?.address ?? '—'

  const osImage = nodeInfo?.osImage ?? '—'
  const kernelVersion = nodeInfo?.kernelVersion ?? '—'
  const containerRuntime = nodeInfo?.containerRuntimeVersion ?? '—'
  const kubeletVersion = nodeInfo?.kubeletVersion ?? '—'

  return [
    { label: 'Internal IP', value: internalIP, small: true },
    { label: 'Hostname', value: hostname, small: true },
    { label: 'OS Image', value: osImage, small: true },
    { label: 'Kernel', value: kernelVersion, small: true },
    { label: 'Runtime', value: containerRuntime, small: true },
    { label: 'Kubelet', value: kubeletVersion, small: true },
  ]
}

/**
 * Namespace Status KPIs: phase only.
 * 1 item — auto-compact triggered in StatusKpiGrid (items.length <= 2).
 * status.phase: "Active" | "Terminating"
 * spec is unused — kept for signature parity.
 */
export function computeNamespaceKpis(
  _spec: Record<string, unknown> | undefined,
  status: Record<string, unknown> | undefined,
): KpiItem[] {
  const phase = (status?.phase as string) ?? '—'
  const phaseClass =
    phase === 'Active' ? 'text-status-success'
    : phase === 'Terminating' ? 'text-status-error'
    : undefined
  return [
    { label: 'Phase', value: phase, valueClass: phaseClass },
  ]
}

/**
 * Secret Status KPIs: type only.
 * 1 item — auto-compact triggered in StatusKpiGrid (items.length <= 2).
 * Secret.type is a root-level field (not under spec or status).
 * Receives full resource as first arg (caller passes resource cast to Record).
 */
export function computeSecretKpis(
  resource: Record<string, unknown> | undefined,
): KpiItem[] {
  const secretType = (resource?.type as string) ?? 'Opaque'
  return [
    { label: 'Type', value: secretType, small: true },
  ]
}

// =============================================================================
// Webhook KPI functions
// =============================================================================

/**
 * Webhook Configuration KPIs: webhook count, failure policy summary, sideEffects summary.
 *
 * webhooks[] at resource root (not under spec) — same root-level pattern as RBAC.
 * Summarizes policy distribution across all webhooks.
 * failurePolicy: "Fail" | "Ignore" — show "Fail", "Ignore", or "Mixed"
 * sideEffects: "None" | "NoneOnDryRun" | "Some" | "Unknown" — show unique values
 *
 * @param resource - webhook configuration resource root (webhooks[] at top level)
 */
export function computeWebhookKpis(
  resource: Record<string, unknown> | undefined,
): KpiItem[] {
  const webhooks = (resource?.webhooks as Record<string, unknown>[] | undefined) ?? []
  const count = webhooks.length

  // Failure policy summary
  const failurePolicies = new Set(webhooks.map(w => (w.failurePolicy as string) ?? 'Fail'))
  let failurePolicyLabel: string
  if (failurePolicies.size === 0) failurePolicyLabel = '—'
  else if (failurePolicies.size === 1) failurePolicyLabel = [...failurePolicies][0]
  else failurePolicyLabel = 'Mixed'

  // sideEffects summary — show unique values as chips if mixed, single value otherwise
  const sideEffectsSet = new Set(webhooks.map(w => (w.sideEffects as string) ?? 'Unknown'))
  const sideEffectsArr = [...sideEffectsSet]

  const items: KpiItem[] = [
    { label: 'Webhooks', value: String(count) },
    {
      label: 'Failure Policy',
      value: failurePolicyLabel,
      valueClass: failurePolicyLabel === 'Fail' ? 'text-status-warning'
        : failurePolicyLabel === 'Mixed' ? 'text-status-warning'
        : undefined,
    },
  ]

  if (sideEffectsArr.length === 1) {
    items.push({ label: 'Side Effects', value: sideEffectsArr[0], small: true })
  } else if (sideEffectsArr.length > 1) {
    items.push({ label: 'Side Effects', chips: sideEffectsArr })
  }

  return items
}
