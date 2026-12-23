/**
 * k8sResourceParsers.ts - Kubernetes resource value parsers and formatters
 *
 * Parses CPU (millicores) and memory (bytes) values from kubectl-style strings.
 * Formats raw K8s quantities to human-readable units (cores, Mi/Gi).
 * formatCpuSmart: adaptive CPU format (< 2 cores → "250m", >= 2 cores → "2.50").
 * parseRawEnvVar: parse untyped K8s env var manifest entry to {name, value?, source?}.
 * Used by MetricBarCell/NodeMetricBarCell/NsMetricBarCell for rendering and middleware for sorting.
 */

/** Parse Kubernetes CPU value to millicores.
 *  Handles every sub-unit suffix resource.Quantity.String() can emit — milli (m),
 *  micro (u) and nano (n) — because a summed Quantity is canonicalised to the
 *  smallest scale present (e.g. a nano-scaled term drags the whole node total to
 *  "…n"). Missing a suffix and falling through to a bare parseFloat mis-scales by
 *  orders of magnitude (see parseMemValue for the memory-side incident).
 *  Uses parseFloat to preserve fractional units (e.g. "1.5m", "2500.5n"). */
export function parseCpuValue(v: string): number | null {
  if (!v || v === '-' || v === '<none>' || v === '<unknown>') return null
  if (v.endsWith('m')) { const n = parseFloat(v); return Number.isNaN(n) ? null : n }            // milli-cores as-is
  if (v.endsWith('u')) { const n = parseFloat(v); return Number.isNaN(n) ? null : n / 1000 }      // micro → milli
  if (v.endsWith('n')) { const n = parseFloat(v); return Number.isNaN(n) ? null : n / 1_000_000 } // nano → milli
  const cores = Number(v)                          // bare value = whole cores
  return Number.isFinite(cores) ? cores * 1000 : null
}

/** Parse Kubernetes memory value to bytes.
 *  Covers the full suffix set resource.Quantity.String() can emit: binarySI
 *  (Ki…Ei) and decimalSI, INCLUDING the sub-unit suffixes n/u/m. The sub-unit
 *  ones are load-bearing: when Scout sums per-node requests via resource.Quantity
 *  and any term carries milli precision (a pod requesting e.g. "1395864371200m"),
 *  the whole node total canonicalises to milli — String() returns something like
 *  "11980538931200m" (≈11 Gi). Without an 'm' case this fell through to
 *  parseFloat(), which drops the suffix and reads the milli-integer as raw bytes,
 *  over-counting the node 1000× (muc-production Cluster Dashboard showed 11498 Gi of
 *  Requests against 445 Gi Capacity). Order binarySI before decimalSI; the bare
 *  fallback is strict so an unrecognised suffix returns null instead of silently
 *  mis-scaling. Uses parseFloat to preserve fractional units (e.g. "2289.65Gi").
 *  Result is bytes. */
export function parseMemValue(v: string): number | null {
  if (!v || v === '-' || v === '<none>' || v === '<unknown>') return null
  // binarySI (end in 'i') before decimalSI single-letters — no overlap, but keeps intent clear.
  const units: Array<[string, number]> = [
    ['Ki', 1024], ['Mi', 1024 ** 2], ['Gi', 1024 ** 3], ['Ti', 1024 ** 4], ['Pi', 1024 ** 5], ['Ei', 1024 ** 6],
    ['n', 1e-9], ['u', 1e-6], ['m', 1e-3],
    ['k', 1e3], ['K', 1e3], ['M', 1e6], ['G', 1e9], ['T', 1e12], ['P', 1e15], ['E', 1e18],
  ]
  for (const [suffix, multiplier] of units) {
    if (v.endsWith(suffix)) {
      const n = parseFloat(v)
      return Number.isNaN(n) ? null : n * multiplier
    }
  }
  // No suffix → plain byte count. Strict: reject trailing garbage that would
  // otherwise slip through a lenient parseFloat and mis-scale (as milli did).
  const bytes = Number(v)
  return Number.isFinite(bytes) ? bytes : null
}

/** Format CPU value to cores with 2 decimal places. "15800m" → "15.80", "258n" → "0.00", "4" → "4.00" */
export function formatCpuCores(v: string): string {
  const milli = parseCpuValue(v)
  if (milli === null) return v
  return (milli / 1000).toFixed(2)
}

/** Format CPU value with adaptive units. < 2000m → "250m", >= 2000m → "2.50". For namespaces. */
export function formatCpuSmart(v: string): string {
  const milli = parseCpuValue(v)
  if (milli === null) return v
  if (milli < 2000) return `${Math.round(milli)}m`
  return (milli / 1000).toFixed(2)
}

/** Format memory value to Mi or Gi. "4194304Ki" → "4096Mi", "16777216Ki" → "16.00Gi" */
export function formatMemHuman(v: string): string {
  const bytes = parseMemValue(v)
  if (bytes === null) return v
  const mi = bytes / (1024 ** 2)
  if (mi >= 10000) return `${(mi / 1024).toFixed(2)}Gi`
  return `${Math.round(mi)}Mi`
}

// =============================================================================
// Env var parsing (untyped manifest → structured)
// =============================================================================

/** Parsed K8s env var from untyped manifest Record<string, unknown> */
export interface RawEnvVar {
  name: string
  value?: string    // inline value (may be empty string)
  source?: string   // "ConfigMap:name/key", "Secret:name/key", "fieldRef:path", etc.
}

/** Parse a single K8s env var from untyped manifest object.
 *  Handles all 5 K8s env source types: inline, configMapKeyRef, secretKeyRef, fieldRef, resourceFieldRef. */
export function parseRawEnvVar(ev: Record<string, unknown>): RawEnvVar {
  const name = (ev.name as string) ?? ''
  if (ev.value !== undefined) return { name, value: String(ev.value) }
  const vf = ev.valueFrom as Record<string, unknown> | undefined
  if (!vf) return { name }
  if (vf.configMapKeyRef) {
    const ref = vf.configMapKeyRef as Record<string, unknown>
    return { name, source: `ConfigMap:${ref.name ?? ''}/${ref.key ?? ''}` }
  }
  if (vf.secretKeyRef) {
    const ref = vf.secretKeyRef as Record<string, unknown>
    return { name, source: `Secret:${ref.name ?? ''}/${ref.key ?? ''}` }
  }
  if (vf.fieldRef) {
    const ref = vf.fieldRef as Record<string, unknown>
    return { name, source: `fieldRef:${ref.fieldPath ?? ''}` }
  }
  if (vf.resourceFieldRef) {
    const ref = vf.resourceFieldRef as Record<string, unknown>
    return { name, source: `resourceFieldRef:${ref.resource ?? ''}` }
  }
  return { name }
}
