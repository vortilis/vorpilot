/**
 * usageHistory.ts — pure helpers of the usage history on detail pages
 * which kinds have one, how a failed call is treated, and which
 * charts a history makes (series, reference lines, restart marks, summary).
 * The section (UsageHistorySection.vue) and the poller (useUsagePolling.ts)
 * stay thin over these.
 */
import { Code, ConnectError } from '@connectrpc/connect'
import { formatBytesIEC } from '@/lib/format-utils'
import { parseCpuValue, parseMemValue } from '@/lib/k8sResourceParsers'
import { binaryTicks, decimalTicks, type ValueTick } from '@/components/charts/chartAxes'
import type { SparklineMarker, SparklineReference } from '@/components/charts/sparklineGeometry'
import type {
  UsageHistoryResponse,
  UsageMetric,
  UsageTargetKind,
  UsageWindow,
} from '@/services/adapters/types-stats'

export const USAGE_WINDOWS: UsageWindow[] = ['1h', '6h', '24h', '7d']

/**
 * Kinds with a history, by the API group Scout reads them from: a custom
 * resource with the same Kind (a Volcano Job) has none.
 */
const HISTORY_KINDS: Record<Exclude<UsageTargetKind, 'Cluster'>, string> = {
  Pod: 'v1',
  Node: 'v1',
  PersistentVolumeClaim: 'v1',
  Namespace: 'v1',
  Deployment: 'apps/v1',
  ReplicaSet: 'apps/v1',
  StatefulSet: 'apps/v1',
  DaemonSet: 'apps/v1',
  Job: 'batch/v1',
  CronJob: 'batch/v1',
}

/** Kinds whose history is their pods' (requests, limits, restarts apply). */
const POD_KINDS = new Set<string>(['Pod', 'Deployment', 'ReplicaSet', 'StatefulSet', 'DaemonSet', 'Job', 'CronJob', 'Namespace'])

export function hasUsageHistory(kind: string, apiVersion: string): kind is UsageTargetKind {
  return Object.hasOwn(HISTORY_KINDS, kind) && HISTORY_KINDS[kind as keyof typeof HISTORY_KINDS] === apiVersion
}

export function isPodKind(kind: string): boolean {
  return POD_KINDS.has(kind)
}

/** Kinds with restart marks: a namespace's pods are too many to mark (Scout reads none). */
export function hasRestartMarks(kind: string): boolean {
  return POD_KINDS.has(kind) && kind !== 'Namespace'
}

/**
 * How a failed GetUsageHistory is treated:
 *  - hidden: there is no history for this object for this caller — an older
 *    Scout (Unimplemented), the object refused or gone, a bad request; the
 *    section disappears until the object changes or the identity is renewed;
 *  - retry: the store or Scout is busy or unreachable, or the cluster is not
 *    ready or wants a new sign-in (FailedPrecondition — a flap or an expired
 *    credential); asked again shortly, the last data kept.
 * gRPC-Web gives a ConnectError; Wails a plain Error with Go's "code = X".
 */
export function historyErrorClass(err: unknown): 'hidden' | 'retry' {
  const hiddenCodes = [Code.Unimplemented, Code.PermissionDenied, Code.NotFound, Code.InvalidArgument]
  if (err instanceof ConnectError) return hiddenCodes.includes(err.code) ? 'hidden' : 'retry'
  const message = err instanceof Error ? err.message : typeof err === 'string' ? err : ''
  if (/code\s*=\s*(Unimplemented|PermissionDenied|NotFound|InvalidArgument)\b/i.test(message)) return 'hidden'
  // The Wails binding refuses a kind or window it does not know before calling Scout.
  if (/has no usage history|is not supported/.test(message)) return 'hidden'
  return 'retry'
}

/** Retry delays after failures and while the store is being detected: short, growing. */
export function retryDelayMs(attempt: number): number {
  const delays = [3_000, 5_000, 10_000, 30_000]
  return delays[Math.min(attempt, delays.length - 1)]
}

/** While the cluster has no store, ask rarely: a store installed or back appears without a reload. */
export const NO_STORE_POLL_MS = 60_000

/** Never poll faster than this, whatever the step. */
export const MIN_REFRESH_MS = 15_000

export function seriesOf(history: UsageHistoryResponse, metric: UsageMetric): (number | null)[] | undefined {
  return history.series.find(s => s.metric === metric)?.values
}

export interface SeriesSummary {
  last: number | null
  peak: number | null
}

export function summarize(values: (number | null)[]): SeriesSummary {
  let last: number | null = null
  let peak: number | null = null
  for (const v of values) {
    if (v === null) continue
    last = v
    if (peak === null || v > peak) peak = v
  }
  return { last, peak }
}

/** Index of the first point with a value; -1 when none. */
export function firstValueIndex(values: (number | null)[]): number {
  return values.findIndex(v => v !== null)
}

/** cores → "250m" below one core, "1.5 cores" above. */
export function formatCores(cores: number): string {
  if (!Number.isFinite(cores) || cores <= 0) return '0'
  if (cores < 1) return `${Math.max(1, Math.round(cores * 1000))}m`
  return `${trimZeros(cores.toFixed(2))} cores`
}

function trimZeros(text: string): string {
  return text.replace(/\.?0+$/, '')
}

export function formatBytesValue(bytes: number): string {
  return formatBytesIEC(bytes)
}

/** The axis of a CPU chart: "200m" below one core, "1.5 cores" above. */
export function coreTicks(yMax: number): ValueTick[] {
  const number = (v: number) => String(Number(v.toPrecision(6)))
  return decimalTicks(yMax).map(value => ({
    value,
    text: value === 0 ? '0' : yMax < 1 ? `${number(value * 1000)}m` : `${number(value)} ${value === 1 ? 'core' : 'cores'}`,
  }))
}

/** The axis of a chart of bytes: "512 MiB", "1.5 GiB". */
export function byteTicks(yMax: number): ValueTick[] {
  return binaryTicks(yMax).map(value => ({ value, text: value === 0 ? '0' : formatBytesIEC(value, 2).replace(/\.?0+ /, ' ') }))
}

/** An estimate in dollars, no more exact than it is: "$0.20", "$46", "$1,410". */
export function formatDollars(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return '$0'
  if (value < 0.01) return '<$0.01'
  if (value < 9.995) return `$${value.toFixed(2)}`
  return `$${Number(value.toPrecision(value < 1000 ? 6 : 3)).toLocaleString('en-US', { maximumFractionDigits: 0 })}`
}

/** The axis of a chart of dollars: "$0.5", "$20", "$1,500". */
export function dollarTicks(yMax: number): ValueTick[] {
  return decimalTicks(yMax).map(value => ({
    value, text: `$${Number(value.toPrecision(6)).toLocaleString('en-US', { maximumFractionDigits: 6 })}`,
  }))
}

/** "about 3 days" / "about 5 hours" / "less than an hour". */
export function formatFillIn(seconds: number): string {
  const hours = seconds / 3600
  if (hours < 1) return 'less than an hour'
  if (hours < 48) return `about ${Math.round(hours)} hours`
  return `about ${Math.round(hours / 24)} days`
}

export interface ChartSpec {
  key: string
  title: string
  values: (number | null)[]
  /** CSS color of the line (a theme token). */
  color: string
  format: (v: number) => string
  /** The value axis when the chart is shown large. */
  ticks: (yMax: number) => ValueTick[]
  /** Requests and limits over time (kube-state-metrics, capacity) or now (the current pods). */
  references: SparklineReference[]
  markers: SparklineMarker[]
  /** What the bars are, in the legend; "Used" when not said. */
  barsLabel?: string
  /** Points whose value is not whole, and why: drawn paler. */
  paleAt?: number[]
  paleLabel?: string
}

/** A chart as UsageChartDialog shows it: apart from its page, so with whose it is. */
export interface EnlargedChart {
  id: string
  chart: ChartSpec
  /** "Pod web-0", a group of nodes. */
  subject: string
  summary: string
}

/** References the page adds from what it already holds (a namespace's quota, the cluster's capacity). */
export interface ExtraReferences {
  cpu?: SparklineReference[]
  memory?: SparklineReference[]
}

/**
 * The tightest quota of a namespace's ResourceQuotas (status.hard, else
 * spec.hard) as references: `requests.cpu` (or `cpu`) and `limits.cpu`, and
 * the same for memory. CPU in cores, memory in bytes. A scoped quota
 * (BestEffort, a PriorityClass…) bounds only some pods, so it is no line for
 * the whole namespace.
 */
export function quotaReferences(quotas: Record<string, unknown>[]): ExtraReferences {
  const tightest = new Map<string, number>()
  for (const quota of quotas) {
    const status = quota.status as { hard?: Record<string, string> } | undefined
    const spec = quota.spec as { hard?: Record<string, string>; scopes?: unknown[]; scopeSelector?: unknown } | undefined
    if ((spec?.scopes?.length ?? 0) > 0 || spec?.scopeSelector) continue
    const hard = status?.hard ?? spec?.hard ?? {}
    for (const [key, raw] of Object.entries(hard)) {
      const name = key === 'cpu' ? 'requests.cpu' : key === 'memory' ? 'requests.memory' : key
      const value = name.endsWith('.cpu') ? (parseCpuValue(raw) ?? NaN) / 1000 : name.endsWith('.memory') ? parseMemValue(raw) ?? NaN : NaN
      if (!Number.isFinite(value)) continue
      const current = tightest.get(name)
      if (current === undefined || value < current) tightest.set(name, value)
    }
  }
  const pick = (name: string, label: string): SparklineReference[] => {
    const value = tightest.get(name)
    return value === undefined ? [] : [{ label, tone: 'quota', value }]
  }
  return {
    cpu: [...pick('requests.cpu', 'Quota requests'), ...pick('limits.cpu', 'Quota limits')],
    memory: [...pick('requests.memory', 'Quota requests'), ...pick('limits.memory', 'Quota limits')],
  }
}

/**
 * The cluster's allocatable CPU and memory as references — what Cluster
 * Dashboard's gauges sum over the nodes it reads (CPU in nanocores, memory
 * in bytes).
 */
export function allocatableReferences(cpuNanoCores: number, memoryBytes: number): ExtraReferences {
  return {
    cpu: cpuNanoCores > 0 ? [{ label: 'Allocatable', tone: 'capacity', value: cpuNanoCores / 1e9 }] : [],
    memory: memoryBytes > 0 ? [{ label: 'Allocatable', tone: 'capacity', value: memoryBytes }] : [],
  }
}

/** The charts of one history for an object of kind. */
export function chartsFor(kind: UsageTargetKind, history: UsageHistoryResponse, extra: ExtraReferences = {}): ChartSpec[] {
  const charts: ChartSpec[] = []
  const markers = hasRestartMarks(kind) && history.restartsAvailable
    ? history.restarts.map(r => ({
      atMs: r.atMs,
      oom: r.oom,
      label: `${r.oom ? 'OOM kill and restart' : 'Restart'}: ${r.pod} / ${r.container}`,
    }))
    : []
  const add = (spec: Omit<ChartSpec, 'values'>, metric: UsageMetric) => {
    const values = seriesOf(history, metric)
    if (values && firstValueIndex(values) >= 0) charts.push({ ...spec, values })
  }
  const requests = isPodKind(kind) || kind === 'Cluster'
  add({
    key: 'cpu', title: 'CPU', color: 'var(--chart-1)', format: formatCores, ticks: coreTicks, markers,
    references: [...(requests ? resourceReferences(history, 'cpu') : []), ...(extra.cpu ?? [])],
  }, 'cpu')
  add({
    key: 'memory', title: 'Memory', color: 'var(--chart-2)', format: formatBytesValue, ticks: byteTicks, markers,
    references: [...(requests ? resourceReferences(history, 'memory') : []), ...(extra.memory ?? [])],
  }, 'memory')
  add({
    key: 'fs', title: 'Disk', color: 'var(--chart-3)', format: formatBytesValue, ticks: byteTicks, markers: [],
    references: capacityReference(history, 'fs_capacity'),
  }, 'fs_used')
  add({
    key: 'pvc', title: 'Used', color: 'var(--chart-4)', format: formatBytesValue, ticks: byteTicks, markers: [],
    references: capacityReference(history, 'pvc_capacity'),
  }, 'pvc_used')
  return charts
}

function resourceReferences(history: UsageHistoryResponse, resource: 'cpu' | 'memory'): SparklineReference[] {
  const references: SparklineReference[] = []
  if (history.requestsSource === 'history') {
    const requests = seriesOf(history, `${resource}_requests`)
    const limits = seriesOf(history, `${resource}_limits`)
    if (requests) references.push({ label: 'Requests', tone: 'request', values: requests })
    if (limits) references.push({ label: 'Limits', tone: 'limit', values: limits })
    return references
  }
  const current = history.current
  if (history.requestsSource !== 'current' || !current || current.pods === 0) return references
  const request = resource === 'cpu' ? current.cpuRequests : current.memoryRequests
  const limit = resource === 'cpu' ? current.cpuLimits : current.memoryLimits
  if (request > 0) references.push({ label: 'Requests now', tone: 'request', value: request })
  if (limit !== undefined) references.push({ label: 'Limits now', tone: 'limit', value: limit })
  return references
}

function capacityReference(history: UsageHistoryResponse, metric: UsageMetric): SparklineReference[] {
  const values = seriesOf(history, metric)
  return values ? [{ label: 'Capacity', tone: 'capacity', values }] : []
}
