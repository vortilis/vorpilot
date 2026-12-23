/**
 * nodeCapacityRows.ts — pure view logic for the node Capacity / Allocatable / Requests / Limits table.
 *
 * Owns everything the NodeCapacitySection component renders, so it can be unit-tested
 * without mounting Vue:
 *  - classifyResourceKind: cpu (millicores) / memory-like (bytes) / count (unitless integer).
 *  - isRequestable: whether a resource carries container Requests/Limits (vs node-scheduling
 *    resources like attachable-volumes-* and pods, which get "—").
 *  - formatNodeAllocationCell: one Requests/Limits cell as "abs (pct-of-allocatable)".
 *  - formatNodeUsageCell: one Usage cell as "pods% (node%)" — pod-summed and node-level
 *    (kubectl top nodes) usage side by side; the gap is the node's system overhead.
 *  - buildCapacityRows: the full row set (Capacity/Allocatable from node.status; generic
 *    per-resource Requests/Limits from the Scout enricher nested maps; Usage from the
 *    flat cpu_usage/_usage_node keys).
 *
 * Data source (Scout): structuredData.metrics carries hybrid emission — 12 flat keys
 * (cpu_requests/…, backward-compat) plus nested requests/limits/allocatable maps over ALL
 * resource types. Nested maps are omitted when empty; allocatable mirrors node.status.allocatable.
 */
import { parseCpuValue, parseMemValue, formatCpuSmart, formatMemHuman } from '@/lib/k8sResourceParsers'
import type { NodeMetricsMap } from '@/composables/useNodeMetrics'

export interface CapacityRow {
  resource: string
  capacity: string
  allocatable: string
  usage: string
  requests: string
  limits: string
}

/** A metrics value as it can appear in NodeMetricsMap (flat scalar or nested per-resource map). */
type MetricValue = string | number | unknown[] | Record<string, string> | undefined

type ResourceKind = 'cpu' | 'memory' | 'count'

/**
 * Classify a resource key for formatting: cpu → millicores, memory-like (memory,
 * ephemeral-storage, hugepages-*) → bytes, everything else (GPUs, extended/custom) → a
 * unitless integer count.
 */
function classifyResourceKind(key: string): ResourceKind {
  if (key === 'cpu') return 'cpu'
  if (key === 'memory' || key === 'ephemeral-storage' || key.startsWith('hugepages-')) return 'memory'
  return 'count' // nvidia.com/gpu, aliyun.com/gpu-*, extended/custom — integer count, no unit
}

/**
 * Whether a resource carries container Requests/Limits. Node-scheduling resources
 * (attachable-volumes-*, pods) are not requested by containers → they render "—" instead
 * of a meaningless "0 (0%)". A resource actually present in the requests/limits maps counts
 * as requestable even if the heuristic below wouldn't otherwise recognise it.
 */
export function isRequestable(
  key: string,
  reqMap?: Record<string, string>,
  limMap?: Record<string, string>,
): boolean {
  if (key === 'pods') return false
  if (key === 'cpu' || key === 'memory' || key === 'ephemeral-storage' || key.startsWith('hugepages-')) return true
  if (reqMap?.[key] != null || limMap?.[key] != null) return true // actually requested by some pod
  return key.includes('/') // vendor-domain extended resource (nvidia.com/gpu); attachable-volumes-* have no "/"
}

/**
 * Format one Requests/Limits cell: absolute value + percent-of-allocatable in parentheses,
 * e.g. "12.50 (16%)" (cpu), "420.10Gi (50%)" (memory), "4 (50%)" (count).
 *
 * Returns "—" when the value is absent (readiness signal) or unparseable. A genuine zero
 * formats to "0m (0%)" / "0Mi (0%)" / "0 (0%)" — 0 of any allocatable (including a
 * zero/absent allocatable, e.g. unused hugepages) is 0%, matching `kubectl describe node`.
 *
 * The formatter classifies by resourceKey (cpu/memory/count) internally, so callers pass
 * the raw resource name. Values are coerced via String() because the metrics map is typed
 * string | number | unknown[] | Record<string,string>.
 */
export function formatNodeAllocationCell(
  valueRaw: MetricValue,
  allocatableRaw: MetricValue,
  resourceKey: string,
): string {
  if (valueRaw == null) return '—'
  const kind = classifyResourceKind(resourceKey)
  // count: bare integer, with a decimalSI fallback (k/M/G) for large summed counts that
  // resource.Quantity.String() canonicalises with a suffix; parseMemValue covers those.
  const parse = (v: string): number | null =>
    kind === 'cpu'
      ? parseCpuValue(v)
      : kind === 'memory'
        ? parseMemValue(v)
        : Number.isFinite(Number(v))
          ? Number(v)
          : parseMemValue(v)

  const num = parse(String(valueRaw))
  if (num == null) return '—'

  const denom = allocatableRaw == null ? null : parse(String(allocatableRaw))
  // num === 0 → 0% (avoids "—" for legitimately-zero resources whose allocatable is 0/absent).
  const pct = num === 0 ? '0%' : denom && denom > 0 ? `${Math.round((num / denom) * 100)}%` : '—'

  const abs =
    kind === 'cpu'
      ? formatCpuSmart(String(valueRaw))
      : kind === 'memory'
        ? formatMemHuman(String(valueRaw))
        : String(num)

  return `${abs} (${pct})`
}

/**
 * A usage value as an integer percent of allocatable ("48%"), or null when it is
 * absent / unparseable / has no usable allocatable base. A genuine zero → "0%".
 * Usage is cpu/memory only (metrics-server node coverage), so only those parsers apply.
 */
function usagePct(valueRaw: MetricValue, allocatableRaw: MetricValue, resourceKey: string): string | null {
  if (valueRaw == null) return null
  const parse = classifyResourceKind(resourceKey) === 'cpu' ? parseCpuValue : parseMemValue
  const v = parse(String(valueRaw))
  if (v == null) return null
  if (v === 0) return '0%'
  const a = allocatableRaw == null ? null : parse(String(allocatableRaw))
  if (!a || a <= 0) return null
  return `${Math.round((v / a) * 100)}%`
}

/**
 * Format the Usage cell: pod-summed usage as a percent of allocatable, with the
 * node-level (metrics-server / `kubectl top nodes`) percent in parentheses when a
 * node-level sample exists — e.g. "48% (49%)". The gap between the two is the node's
 * system overhead (kubelet, container runtime, kernel, non-pod processes).
 *
 * Degrades gracefully: no node-level sample (older Scout, or not sampled yet) → the
 * pod percent alone ("48%"). Returns "—" when pod usage is absent / unparseable /
 * has no allocatable base — i.e. not applicable (non-cpu/memory rows, enricher cold).
 */
export function formatNodeUsageCell(
  usagePodsRaw: MetricValue,
  usageNodeRaw: MetricValue,
  allocatableRaw: MetricValue,
  resourceKey: string,
): string {
  const pods = usagePct(usagePodsRaw, allocatableRaw, resourceKey)
  if (pods == null) return '—'
  const node = usagePct(usageNodeRaw, allocatableRaw, resourceKey)
  return node == null ? pods : `${pods} (${node})`
}

/**
 * Build the Capacity/Allocatable/Usage/Requests/Limits rows for a node.
 *
 * Capacity/Allocatable columns come from node.status (the enricher does not compute
 * pods/ephemeral capacity). Requests/Limits are generic over every resource in the Scout
 * nested maps:
 *  - metrics === null (enricher not ready / degraded) → all Requests/Limits "—".
 *  - non-requestable rows (pods, attachable-volumes-*) → "—".
 *  - requestable resource absent from the map while the enricher is ready → "0 (0%)".
 *  - percent base is metrics.allocatable[key] (same enricher event as the numerator → it
 *    matches Cluster Dashboard and never desyncs).
 *
 * Version-skew fallback: an older Scout emits only the flat cpu_* and memory_* keys
 * (no nested maps). In that case cpu/memory fall back to the flat keys (backward-compat) and
 * other resources render "—" (honestly "no data", not a false "0").
 */
export function buildCapacityRows(
  status: Record<string, unknown> | undefined,
  metrics: NodeMetricsMap | null,
): CapacityRow[] {
  const capacity = status?.capacity as Record<string, string> | undefined
  const allocatable = status?.allocatable as Record<string, string> | undefined
  if (!capacity) return []

  const m = metrics
  const reqMap = m?.requests as Record<string, string> | undefined
  const limMap = m?.limits as Record<string, string> | undefined
  const allocMap = m?.allocatable as Record<string, string> | undefined
  const hasNested = !!(reqMap || limMap || allocMap) // an older Scout emits no nested maps

  const RESOURCE_ORDER = ['cpu', 'memory', 'pods', 'ephemeral-storage']
  const allKeys = [...new Set([...RESOURCE_ORDER, ...Object.keys(capacity)])]

  return allKeys
    .filter(key => capacity[key] != null)
    .map(key => {
      const cap = capacity[key] ?? '—'
      const alloc = allocatable?.[key] ?? '—'
      let capFmt = cap
      let allocFmt = alloc
      if (key === 'cpu') {
        capFmt = formatCpuSmart(cap)
        allocFmt = alloc !== '—' ? formatCpuSmart(alloc) : '—'
      } else if (key === 'memory' || key === 'ephemeral-storage' || key.startsWith('hugepages-')) {
        capFmt = formatMemHuman(cap)
        allocFmt = alloc !== '—' ? formatMemHuman(alloc) : '—'
      }

      let requests = '—'
      let limits = '—'
      if (m != null) {
        if (hasNested) {
          if (isRequestable(key, reqMap, limMap)) {
            requests = formatNodeAllocationCell(reqMap?.[key] ?? '0', allocMap?.[key], key)
            limits = formatNodeAllocationCell(limMap?.[key] ?? '0', allocMap?.[key], key)
          }
        } else if (key === 'cpu' || key === 'memory') {
          // skew fallback: only flat cpu/memory keys are available
          requests = formatNodeAllocationCell(m[`${key}_requests`], m[`${key}_allocatable`], key)
          limits = formatNodeAllocationCell(m[`${key}_limits`], m[`${key}_allocatable`], key)
        }
      }

      // Usage (cpu/memory only): pod-summed % of allocatable, node-level % in parens
      // when a node-level sample exists. Always flat keys (usage has no nested map).
      let usage = '—'
      if (m != null && (key === 'cpu' || key === 'memory')) {
        const usageBase = allocMap?.[key] ?? m[`${key}_allocatable`]
        usage = formatNodeUsageCell(m[`${key}_usage`], m[`${key}_usage_node`], usageBase, key)
      }

      return { resource: key, capacity: capFmt, allocatable: allocFmt, usage, requests, limits }
    })
}
