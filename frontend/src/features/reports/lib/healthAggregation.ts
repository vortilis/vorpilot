/**
 * healthAggregation.ts — Pure aggregation functions for Cluster Health Dashboard.
 *
 * No side effects, no Vue reactivity, no API calls.
 * Designed for unit testing without mocking.
 */
import type {
  PvcUsage, NodeDiskUsage, EventGroup, ResourceRef,
  ResourceUsage, PodSummary, PodInfo, EventSeverity, EventCategory,
  StorageSeverity, RawPodData,
  ServiceNetworkIssue, NetworkIssueSeverity,
  IngressHealthIssue, IngressIssueSeverity,
  NetworkPolicyInfo,
  DiskSummary, ServiceSummary,
} from './healthTypes'
import {
  CRITICAL_REASONS, WARNING_REASONS, HEALTH_EVENT_KINDS,
  SCHEDULING_REASONS, IMAGE_REASONS, NODE_REASONS, STORAGE_REASONS,
  STORAGE_WARN_THRESHOLD, STORAGE_CRITICAL_THRESHOLD,
  MIN_POLL_INTERVAL_MS,
} from './healthTypes'
import type { NodeStatsResponse, EventEntry, ResourceRow } from '@/services/adapters/types'

// ============================================================
// Client-side event filter (v2: replaces server-side filter)
// ============================================================

/**
 * isRelevantHealthEvent — Client-side filter for events.
 * Accepts only Pod/Node Warning events with known critical/warning reasons.
 * Defense-in-depth: checks entry.type even though server-side filter sends only Warning.
 */
export function isRelevantHealthEvent(entry: EventEntry): boolean {
  if (entry.type !== 'Warning') return false
  if (!entry.involvedObjectKind || !HEALTH_EVENT_KINDS.has(entry.involvedObjectKind)) return false
  return CRITICAL_REASONS.has(entry.reason) || WARNING_REASONS.has(entry.reason)
}

// ============================================================
// Storage severity helper
// ============================================================

function classifyStorageSeverity(usagePercent: number): StorageSeverity {
  if (usagePercent >= STORAGE_CRITICAL_THRESHOLD) return 'critical'
  if (usagePercent >= STORAGE_WARN_THRESHOLD) return 'warning'
  return 'ok'
}

// ============================================================
// PVC deduplication
// ============================================================

/**
 * deduplicatePvcs — Merge PVC stats from all nodes.
 * ReadWriteMany PVCs appear on multiple nodes.
 * Key: "${namespace}/${pvcName}", keep entry with higher usedBytes (worst case).
 * @param minUsagePercent — filter threshold (default: STORAGE_WARN_THRESHOLD). Pass 0 for all PVCs.
 */
export function deduplicatePvcs(
  nodeStatsResults: NodeStatsResponse[],
  minUsagePercent: number = STORAGE_WARN_THRESHOLD
): PvcUsage[] {
  const map = new Map<string, PvcUsage>()

  for (const nodeStats of nodeStatsResults) {
    for (const pod of nodeStats.pods) {
      for (const vol of pod.volumes) {
        if (!vol.pvcName || !vol.pvcNamespace) continue
        const key = `${vol.pvcNamespace}/${vol.pvcName}`
        const capacity = vol.fs.capacityBytes
        const used = vol.fs.usedBytes
        if (capacity === 0) continue

        const usagePercent = Math.round((used / capacity) * 100)
        const entry: PvcUsage = {
          name: vol.pvcName,
          namespace: vol.pvcNamespace,
          usedBytes: used,
          capacityBytes: capacity,
          // Note: capacity - used may differ from availableBytes on ext4 (5% reserved blocks).
          // We use capacity - used for consistency: same formula for PVC and node disk.
          // availableBytes reflects user-available space; we show total perspective.
          freeBytes: capacity - used,
          usagePercent,
          severity: classifyStorageSeverity(usagePercent),
        }

        // Dedup: within same polling cycle all entries are concurrent.
        // Keep entry with higher usedBytes (conservative: show worst case).
        const existing = map.get(key)
        if (!existing || entry.usedBytes >= existing.usedBytes) {
          map.set(key, entry)
        }
      }
    }
  }

  return Array.from(map.values())
    .filter(pvc => pvc.usagePercent >= minUsagePercent)
    .sort((a, b) => b.usagePercent - a.usagePercent)
}

// ============================================================
// Node disk
// ============================================================

/**
 * extractNodeDiskUsage — Extract root filesystem usage per node.
 * Sorted by usagePercent desc. Pass minUsagePercent=0 for all nodes.
 * @param minUsagePercent — filter threshold (default: STORAGE_WARN_THRESHOLD).
 */
export function extractNodeDiskUsage(
  nodeStatsResults: NodeStatsResponse[],
  minUsagePercent: number = STORAGE_WARN_THRESHOLD
): NodeDiskUsage[] {
  return nodeStatsResults
    .filter(ns => ns.fs.capacityBytes > 0)
    .map(ns => {
      const used = ns.fs.usedBytes
      const capacity = ns.fs.capacityBytes
      const usagePercent = Math.round((used / capacity) * 100)
      return {
        nodeName: ns.nodeName,
        usedBytes: used,
        capacityBytes: capacity,
        freeBytes: capacity - used,
        usagePercent,
        severity: classifyStorageSeverity(usagePercent),
      }
    })
    .filter(d => d.usagePercent >= minUsagePercent)
    .sort((a, b) => b.usagePercent - a.usagePercent)
}

/**
 * summarizeNodeDisks — peak/total node-disk figures for the Storage header ring.
 * Peak is PRE-filter (the highest usage across ALL reporting nodes, not just the
 * ≥70% ones extractNodeDiskUsage shows). Same capacityBytes>0 guard. Pure.
 */
export function summarizeNodeDisks(nodeStatsResults: NodeStatsResponse[]): DiskSummary {
  let total = 0
  let peakPercent = 0
  for (const ns of nodeStatsResults) {
    if (ns.fs.capacityBytes <= 0) continue   // same guard as extractNodeDiskUsage (line 116)
    total++
    const pct = Math.round((ns.fs.usedBytes / ns.fs.capacityBytes) * 100)
    if (pct > peakPercent) peakPercent = pct
  }
  return { total, peakPercent }              // no disks → { total: 0, peakPercent: 0 }
}

// ============================================================
// CPU / RAM aggregation
// ============================================================

/**
 * aggregateClusterResources — Sum CPU/RAM across all nodes.
 * Note: CPU capacity comes from WatchResources(nodes).allocatable (not StatsService).
 * nodeCapacityMap: Map<nodeName, { cpuNanoCores, memoryBytes }> from WatchResources.
 */
export function aggregateClusterResources(
  nodeStatsResults: NodeStatsResponse[],
  nodeCapacityMap: Map<string, { cpuNanoCores: number; memoryBytes: number }>,
  nodeRequestsMap: Map<string, { cpuNanoCores: number; memoryBytes: number }>
): { cpu: ResourceUsage; ram: ResourceUsage } {
  let cpuUsage = 0
  let cpuCapacity = 0
  let cpuRequests = 0
  let ramUsage = 0
  let ramCapacity = 0
  let ramRequests = 0

  for (const ns of nodeStatsResults) {
    cpuUsage += ns.cpu.usageNanoCores
    ramUsage += ns.memory.workingSetBytes

    const cap = nodeCapacityMap.get(ns.nodeName)
    if (cap) {
      cpuCapacity += cap.cpuNanoCores
      ramCapacity += cap.memoryBytes
    }

    const req = nodeRequestsMap.get(ns.nodeName)
    if (req) {
      cpuRequests += req.cpuNanoCores
      ramRequests += req.memoryBytes
    }
  }

  return {
    cpu: {
      usage: cpuUsage,
      capacity: cpuCapacity,
      requests: cpuRequests,
      usagePercent: cpuCapacity > 0 ? Math.round((cpuUsage / cpuCapacity) * 100) : 0,
    },
    ram: {
      usage: ramUsage,
      capacity: ramCapacity,
      requests: ramRequests,
      usagePercent: ramCapacity > 0 ? Math.round((ramUsage / ramCapacity) * 100) : 0,
    },
  }
}

// ============================================================
// Event grouping
// ============================================================

/**
 * groupEventsByReason — Group events by reason with severity classification.
 * Returns sorted: Critical first, then Warning, then by lastTimestamp desc.
 * Applies isRelevantHealthEvent filter — safe to call with unfiltered input.
 */
export function groupEventsByReason(events: EventEntry[]): EventGroup[] {
  const groupMap = new Map<string, {
    reason: string
    severity: EventSeverity
    category: EventCategory
    count: number
    lastTimestamp: Date
    resourceMap: Map<string, ResourceRef>
  }>()

  for (const event of events) {
    if (!isRelevantHealthEvent(event)) continue
    const { severity, category } = classifyReason(event.reason)
    let group = groupMap.get(event.reason)
    if (!group) {
      group = {
        reason: event.reason,
        severity,
        category,
        count: 0,
        lastTimestamp: new Date(0),
        resourceMap: new Map(),
      }
      groupMap.set(event.reason, group)
    }

    group.count += event.count
    const ts = event.lastTimestamp ? new Date(event.lastTimestamp) : new Date(0)
    if (ts > group.lastTimestamp) group.lastTimestamp = ts

    // Track affected resources
    const kind = event.involvedObjectKind ?? ''
    const name = event.involvedObjectName ?? ''
    const ns = event.involvedObjectNamespace ?? ''
    const resKey = `${kind}/${ns}/${name}`
    const existing = group.resourceMap.get(resKey)
    if (existing) {
      existing.count += event.count
    } else {
      group.resourceMap.set(resKey, { kind, name, namespace: ns, count: event.count })
    }
  }

  return Array.from(groupMap.values())
    .map(g => ({
      reason: g.reason,
      severity: g.severity,
      category: g.category,
      count: g.count,
      lastTimestamp: g.lastTimestamp,
      affectedResources: Array.from(g.resourceMap.values()),
    }))
    .sort((a, b) => {
      // Critical first, then Warning
      if (a.severity !== b.severity) return a.severity === 'critical' ? -1 : 1
      // Then by lastTimestamp desc
      return b.lastTimestamp.getTime() - a.lastTimestamp.getTime()
    })
}

function classifyReason(reason: string): { severity: EventSeverity; category: EventCategory } {
  const severity: EventSeverity = CRITICAL_REASONS.has(reason) ? 'critical' : 'warning'

  // Category classification — uses module-level Sets from healthTypes.ts (no per-call allocation)
  let category: EventCategory = 'runtime' // default
  if (SCHEDULING_REASONS.has(reason)) category = 'scheduling'
  else if (IMAGE_REASONS.has(reason)) category = 'image'
  else if (NODE_REASONS.has(reason)) category = 'node'
  else if (STORAGE_REASONS.has(reason)) category = 'storage'

  return { severity, category }
}

// ============================================================
// Pod counting
// ============================================================

/**
 * countPodsByPhase — Count pods by phase, detect CrashLoopBackOff and Pending.
 * CrashLoopBackOff detected via containerStatuses[].state.waiting.reason.
 */
export function countPodsByPhase(pods: RawPodData[]): PodSummary {
  let running = 0
  let pending = 0
  let failed = 0
  const crashLooping: PodInfo[] = []
  const pendingPods: PodInfo[] = []

  for (const pod of pods) {
    switch (pod.phase) {
      case 'Running': {
        running++
        // Check containers for CrashLoopBackOff even if pod phase is Running
        const crashContainer = pod.containerStatuses.find(
          c => c.state?.waiting?.reason === 'CrashLoopBackOff'
        )
        if (crashContainer) {
          crashLooping.push({
            name: pod.name,
            namespace: pod.namespace,
            restartCount: crashContainer.restartCount,
            reason: 'CrashLoopBackOff',
          })
        }
        break
      }
      case 'Pending': {
        pending++
        // Find reason from first waiting container (if available)
        const waitingContainer = pod.containerStatuses.find(c => c.state?.waiting)
        pendingPods.push({
          name: pod.name,
          namespace: pod.namespace,
          restartCount: waitingContainer?.restartCount ?? 0,
          reason: waitingContainer?.state?.waiting?.reason,
        })
        break
      }
      case 'Failed':
        failed++
        break
      case 'Succeeded':
        // Completed pods are expected, not counted
        break
      default:
        // Unknown phase — count as pending
        pending++
        pendingPods.push({
          name: pod.name,
          namespace: pod.namespace,
          restartCount: 0,
          reason: `Unknown phase: ${pod.phase}`,
        })
        break
    }
  }

  return { running, pending, failed, crashLooping, pendingPods }
}

// ============================================================
// Concurrency-limited polling (semaphore pattern)
// ============================================================

/**
 * pollWithConcurrencyLimit — True semaphore: slot releases immediately on completion.
 * Results array preserves input order. Reports progress via onProgress per-item.
 * AbortSignal prevents dispatch of new items; in-flight items complete normally.
 */
export async function pollWithConcurrencyLimit<T>(
  items: string[],
  fn: (item: string, signal: AbortSignal) => Promise<T>,
  options: {
    maxConcurrent: number
    signal: AbortSignal          // required — caller always provides AbortController.signal
    onProgress?: (completed: number, total: number) => void
  }
): Promise<{ results: PromiseSettledResult<T>[]; failed: string[]; aborted: boolean }> {
  const { maxConcurrent, signal, onProgress } = options
  const total = items.length
  const results: PromiseSettledResult<T>[] = new Array(total)
  const failed: string[] = []
  let completed = 0
  let nextIndex = 0

  return new Promise((resolve) => {
    let inFlight = 0

    function tryDispatchNext() {
      while (inFlight < maxConcurrent && nextIndex < total && !signal.aborted) {
        const idx = nextIndex++
        inFlight++
        fn(items[idx], signal).then(
          (value) => { results[idx] = { status: 'fulfilled', value } },
          (reason) => { results[idx] = { status: 'rejected', reason }; failed.push(items[idx]) }
        ).finally(() => {
          inFlight--
          completed++
          onProgress?.(completed, total)
          if (inFlight === 0 && (nextIndex >= total || signal.aborted)) {
            resolve({ results: results.slice(0, nextIndex), failed, aborted: signal.aborted })
          } else {
            tryDispatchNext()
          }
        })
      }
      // Edge case: empty items or already aborted before any dispatch
      if (inFlight === 0) {
        resolve({ results: results.slice(0, nextIndex), failed, aborted: signal.aborted })
      }
    }

    tryDispatchNext()
  })
}

// ============================================================
// Dynamic poll interval
// ============================================================

/**
 * calculatePollInterval — Compute next polling interval based on cycle duration.
 *
 * Fast cycles (≤ minInterval): returns minInterval (default 60s).
 * Slow cycles (> minInterval): rounds up to next full minute + 60s buffer.
 * Formula: ceil(duration / 60s) * 60s + 60s.
 */
export function calculatePollInterval(cycleDurationMs: number, minIntervalMs: number = MIN_POLL_INTERVAL_MS): number {
  if (cycleDurationMs <= minIntervalMs) return minIntervalMs
  return Math.ceil(cycleDurationMs / 60_000) * 60_000 + 60_000
}

// ============================================================
// Network endpoint analysis
// ============================================================

/**
 * analyzeServiceEndpoints — Classify services by endpoint health.
 *
 * Zero-noise: only returns services with problems (dead, no-backends, degraded).
 * Excludes services without selector (ExternalName, headless without selector).
 * Sort order: dead first, then no-backends, then degraded by readyPercent ascending.
 *
 * @param rows — ResourceRow[] from ClusterCacheStore slot (services, all namespaces)
 */
export function analyzeServiceEndpoints(rows: ResourceRow[]): ServiceNetworkIssue[] {
  const issues: ServiceNetworkIssue[] = []

  for (const row of rows) {
    const sd = row.structuredData
    // Exclude services without selector — ExternalName, headless w/o selector,
    // or services where Scout did not populate structuredData yet.
    // Scout only adds selector to structuredData when non-empty (buildServiceStructuredData in Scout's service extractor),
    // so sd.selector is either undefined or a non-empty Record — no need for Object.keys check.
    if (!sd?.selector) continue

    const endpoints = sd.endpoints ?? []
    const total = endpoints.length
    const ready = endpoints.filter(e => e.ready).length

    let severity: NetworkIssueSeverity
    if (total === 0) {
      severity = 'no-backends'
    } else if (ready === 0) {
      severity = 'dead'
    } else if (ready < total) {
      severity = 'degraded'
    } else {
      // All ready — healthy, skip
      continue
    }

    issues.push({
      name: row.name,
      namespace: row.namespace ?? '',
      severity,
      readyEndpoints: ready,
      totalEndpoints: total,
      readyPercent: total > 0 ? Math.round((ready / total) * 100) : 0,
    })
  }

  // Sort: dead first, then no-backends, then degraded by readyPercent ascending
  const severityOrder: Record<NetworkIssueSeverity, number> = { dead: 0, 'no-backends': 1, degraded: 2 }
  return issues.sort((a, b) => {
    const orderDiff = severityOrder[a.severity] - severityOrder[b.severity]
    if (orderDiff !== 0) return orderDiff
    return a.readyPercent - b.readyPercent
  })
}

/**
 * summarizeServiceHealth — monitored/healthy/all service counts for the Network header ring.
 * monitoredTotal counts services WITH a selector (same exclusion analyzeServiceEndpoints
 * applies). monitoredHealthy reuses analyzeServiceEndpoints(rows).length so the
 * ring and the issue badge derive from one source. Pure.
 */
export function summarizeServiceHealth(rows: ResourceRow[]): ServiceSummary {
  const monitoredTotal = rows.filter(r => !!r.structuredData?.selector).length
  const monitoredHealthy = monitoredTotal - analyzeServiceEndpoints(rows).length
  return { monitoredTotal, monitoredHealthy, allTotal: rows.length }
}

// ============================================================
// Ingress health analysis
// ============================================================

/**
 * analyzeIngressHealth — Classify ingresses by health status.
 *
 * Zero-noise: only returns ingresses with problems.
 * One severity per ingress, worst wins.
 * Severity priority: no-address > no-backends > no-tls
 *
 * no-tls rule: flagged only when ingress has named hosts (sd.backends?.some(b => b.host !== '')).
 * Ingresses with only defaultBackend (all hosts are "") are NOT flagged for missing TLS.
 *
 * Sort order: no-address first, then no-backends, then no-tls.
 *
 * @param rows — ResourceRow[] from ClusterCacheStore slot (ingresses, all namespaces)
 */
export function analyzeIngressHealth(rows: ResourceRow[]): IngressHealthIssue[] {
  const issues: IngressHealthIssue[] = []

  for (const row of rows) {
    const sd = row.structuredData
    if (!sd) continue

    const hasAddress = (sd.addresses?.length ?? 0) > 0
    const hasBackends = (sd.backends?.length ?? 0) > 0
    // hasTLS: absent means no TLS — never false in Scout output
    const hasTLS = !!sd.hasTLS
    // Named hosts: backends with non-empty host (excludes defaultBackend)
    const hasNamedHosts = sd.backends?.some(b => b.host !== '') ?? false

    // Pick worst severity
    let severity: IngressIssueSeverity | null = null
    if (!hasAddress) {
      severity = 'no-address'
    } else if (!hasBackends) {
      severity = 'no-backends'
    } else if (!hasTLS && hasNamedHosts) {
      severity = 'no-tls'
    }

    // Skip healthy ingresses
    if (severity === null) continue

    const hosts = (sd.backends ?? [])
      .map(b => b.host)
      .filter(h => h !== '')
      .join(', ')
    const addresses = (sd.addresses ?? []).join(', ')

    issues.push({
      name: row.name,
      namespace: row.namespace ?? '',
      severity,
      hosts,
      addresses,
      hasTLS,
    })
  }

  const severityOrder: Record<IngressIssueSeverity, number> = {
    'no-address': 0,
    'no-backends': 1,
    'no-tls': 2,
  }
  return issues.sort((a, b) => severityOrder[a.severity] - severityOrder[b.severity])
}

// ============================================================
// NetworkPolicy audit
// ============================================================

/**
 * analyzeNetworkPolicies — Identify noteworthy network policies.
 *
 * Zero-noise: only returns policies that are default-deny or namespace-wide (isSelectAll).
 * Policies without these properties are excluded.
 *
 * Default-deny guard: uses optional chaining on policyTypes — absent when not specified
 * in manifest. If policyTypes is absent, skip default-deny detection for that policy.
 *
 * Sort order: default-deny-both first, then ingress-only deny, then egress-only deny,
 * then namespace-wide only (isSelectAll without default-deny).
 *
 * @param rows — ResourceRow[] from ClusterCacheStore slot (networkpolicies, all namespaces)
 */
export function analyzeNetworkPolicies(rows: ResourceRow[]): NetworkPolicyInfo[] {
  const results: NetworkPolicyInfo[] = []

  for (const row of rows) {
    const sd = row.structuredData
    if (!sd) continue

    // Guard: optional chaining on policyTypes (absent when not specified in manifest)
    const isDefaultDenyIngress = (sd.policyTypes?.includes('Ingress') ?? false) && !(sd.hasIngressRules ?? false)
    const isDefaultDenyEgress = (sd.policyTypes?.includes('Egress') ?? false) && !(sd.hasEgressRules ?? false)
    // isSelectAll always present for netpol rows but typed optional in shared interface
    const isSelectAll = sd.isSelectAll ?? false

    // Zero-noise: skip unremarkable policies
    if (!isDefaultDenyIngress && !isDefaultDenyEgress && !isSelectAll) continue

    results.push({
      name: row.name,
      namespace: row.namespace ?? '',
      isDefaultDenyIngress,
      isDefaultDenyEgress,
      isSelectAll,
    })
  }

  // Sort: default-deny-both > ingress-only > egress-only > namespace-wide only
  return results.sort((a, b) => {
    const scoreOf = (p: NetworkPolicyInfo) => {
      if (p.isDefaultDenyIngress && p.isDefaultDenyEgress) return 0
      if (p.isDefaultDenyIngress) return 1
      if (p.isDefaultDenyEgress) return 2
      return 3 // isSelectAll only
    }
    return scoreOf(a) - scoreOf(b)
  })
}
