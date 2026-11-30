/**
 * usageHistory.test.ts — helpers of the detail-page usage history:
 * error classes on both transports, summaries, formatting, and the charts a
 * history makes for pods, nodes and claims (requests and limits from
 * kube-state-metrics or from the current pods, restart marks).
 */
import { describe, test, expect } from 'vitest'
import { Code, ConnectError } from '@connectrpc/connect'
import type { UsageHistoryResponse } from '@/services/adapters/types-stats'
import {
  allocatableReferences, chartsFor, firstValueIndex, formatCores, formatFillIn, hasUsageHistory, historyErrorClass,
  quotaReferences, retryDelayMs, summarize,
} from '../usageHistory'

describe('quotaReferences', () => {
  test('the tightest of several quotas, cpu as requests, unparsable values skipped', () => {
    const refs = quotaReferences([
      { status: { hard: { 'requests.cpu': '2', 'limits.cpu': '4', 'limits.memory': '8Gi', pods: '20' } } },
      { status: { hard: { cpu: '1500m', 'requests.memory': 'nonsense' } } },
      { spec: { hard: { 'requests.memory': '1Gi' } } }, // no status yet: the spec
    ])
    expect(refs.cpu).toEqual([
      { label: 'Quota requests', tone: 'quota', value: 1.5 },
      { label: 'Quota limits', tone: 'quota', value: 4 },
    ])
    expect(refs.memory).toEqual([
      { label: 'Quota requests', tone: 'quota', value: 1024 ** 3 },
      { label: 'Quota limits', tone: 'quota', value: 8 * 1024 ** 3 },
    ])
    expect(quotaReferences([])).toEqual({ cpu: [], memory: [] })
  })

  test('a scoped quota bounds only some pods: no line for the namespace', () => {
    const refs = quotaReferences([
      { spec: { scopes: ['BestEffort'], hard: { 'requests.cpu': '100m' } }, status: { hard: { 'requests.cpu': '100m' } } },
      { spec: { scopeSelector: { matchExpressions: [] }, hard: { 'limits.cpu': '1' } } },
    ])
    expect(refs).toEqual({ cpu: [], memory: [] })
  })
})

describe('restart marks', () => {
  test('a namespace has none even when kube-state-metrics has restarts', () => {
    const charts = chartsFor('Namespace', {
      source: 'store', reason: '', startMs: 0, stepSeconds: 15, points: 1, series: [{ metric: 'cpu', values: [1] }],
      restartsAvailable: true, restarts: [{ atMs: 0, pod: 'p', container: 'c', oom: false }],
      requestsSource: '', partial: false, tooLarge: false, podsUnknown: false,
    })
    expect(charts[0].markers).toEqual([])
  })
})

function history(overrides: Partial<UsageHistoryResponse> = {}): UsageHistoryResponse {
  return {
    source: 'store', reason: '', startMs: 0, stepSeconds: 15, points: 3, series: [],
    restartsAvailable: false, restarts: [], requestsSource: '', partial: false, tooLarge: false, podsUnknown: false,
    ...overrides,
  }
}

describe('historyErrorClass', () => {
  test('refusals hide the section, the rest is retried', () => {
    expect(historyErrorClass(new ConnectError('old scout', Code.Unimplemented))).toBe('hidden')
    expect(historyErrorClass(new ConnectError('no', Code.PermissionDenied))).toBe('hidden')
    expect(historyErrorClass(new ConnectError('gone', Code.NotFound))).toBe('hidden')
    expect(historyErrorClass(new ConnectError('busy', Code.Unavailable))).toBe('retry')
    // A cluster not ready or wanting a new sign-in comes back.
    expect(historyErrorClass(new ConnectError('not ready', Code.FailedPrecondition))).toBe('retry')
    expect(historyErrorClass(new Error('rpc error: code = FailedPrecondition desc = sign in again'))).toBe('retry')
    expect(historyErrorClass(new Error('GetUsageHistory error: rpc error: code = PermissionDenied desc = x'))).toBe('hidden')
    expect(historyErrorClass(new Error('GetUsageHistory error: rpc error: code = Unavailable desc = no endpoints'))).toBe('retry')
    expect(historyErrorClass(new Error('GetUsageHistory error: kind "Service" has no usage history'))).toBe('hidden')
  })

  test('the retry delay grows and stops growing', () => {
    expect(retryDelayMs(0)).toBe(3000)
    expect(retryDelayMs(1)).toBe(5000)
    expect(retryDelayMs(99)).toBe(30000)
  })
})

describe('summaries and formatting', () => {
  test('summarize skips gaps', () => {
    expect(summarize([null, 2, 5, null, 3, null])).toEqual({ last: 3, peak: 5 })
    expect(summarize([null])).toEqual({ last: null, peak: null })
    expect(firstValueIndex([null, null, 1])).toBe(2)
  })

  test('cores and fill times', () => {
    expect(formatCores(0.25)).toBe('250m')
    expect(formatCores(0.0001)).toBe('1m')
    expect(formatCores(1.5)).toBe('1.5 cores')
    expect(formatCores(2)).toBe('2 cores')
    expect(formatFillIn(1800)).toBe('less than an hour')
    expect(formatFillIn(5 * 3600)).toBe('about 5 hours')
    expect(formatFillIn(3 * 86400)).toBe('about 3 days')
  })

  test('kinds with a history, by their API group', () => {
    expect(hasUsageHistory('CronJob', 'batch/v1')).toBe(true)
    expect(hasUsageHistory('Service', 'v1')).toBe(false)
    expect(hasUsageHistory('Job', 'batch.volcano.sh/v1alpha1')).toBe(false)
    expect(hasUsageHistory('toString', 'v1')).toBe(false)
  })
})

describe('chartsFor', () => {
  test('a workload without kube-state-metrics: current requests as flat lines, no marks', () => {
    const charts = chartsFor('Deployment', history({
      series: [{ metric: 'cpu', values: [0.1, null, 0.3] }, { metric: 'memory', values: [1, 2, 3] }],
      requestsSource: 'current',
      current: { pods: 2, cpuRequests: 0.5, memoryRequests: 0, cpuLimits: 1 },
      restarts: [{ atMs: 15000, pod: 'p', container: 'c', oom: false }],
    }))
    expect(charts.map(c => c.key)).toEqual(['cpu', 'memory'])
    expect(charts[0].references).toEqual([
      { label: 'Requests now', tone: 'request', value: 0.5 },
      { label: 'Limits now', tone: 'limit', value: 1 },
    ])
    expect(charts[1].references).toEqual([]) // no memory requests, no memory limit
    expect(charts[0].markers).toEqual([]) // restarts are not available
  })

  test('kube-state-metrics: requests and limits over time, restart marks', () => {
    const charts = chartsFor('Pod', history({
      series: [
        { metric: 'cpu', values: [1, 1, 1] },
        { metric: 'cpu_requests', values: [1, 1, 2] },
        { metric: 'cpu_limits', values: [2, 2, 2] },
      ],
      requestsSource: 'history',
      restartsAvailable: true,
      restarts: [{ atMs: 15000, pod: 'p', container: 'app', oom: true }],
    }))
    expect(charts[0].references.map(r => [r.label, r.values])).toEqual([['Requests', [1, 1, 2]], ['Limits', [2, 2, 2]]])
    expect(charts[0].markers).toEqual([{ atMs: 15000, oom: true, label: 'OOM kill and restart: p / app' }])
  })

  test('a node: disk with its capacity, no requests', () => {
    const charts = chartsFor('Node', history({
      series: [
        { metric: 'cpu', values: [1, 2, 3] },
        { metric: 'fs_used', values: [5, 5, 6] },
        { metric: 'fs_capacity', values: [10, 10, 10] },
      ],
      requestsSource: 'current',
      current: { pods: 1, cpuRequests: 1, memoryRequests: 1 },
    }))
    expect(charts.map(c => c.key)).toEqual(['cpu', 'fs'])
    expect(charts[0].references).toEqual([])
    expect(charts[1].references[0]).toMatchObject({ tone: 'capacity', values: [10, 10, 10] })
  })

  test('the cluster: requests over time and the capacity the page holds', () => {
    const charts = chartsFor('Cluster', history({
      series: [
        { metric: 'cpu', values: [1, 2, 3] },
        { metric: 'memory', values: [1, 2, 3] },
        { metric: 'cpu_requests', values: [2, 2, 2] },
      ],
      requestsSource: 'history',
    }), allocatableReferences(8e9, 0))
    expect(charts[0].references).toEqual([
      { label: 'Requests', tone: 'request', values: [2, 2, 2] },
      { label: 'Allocatable', tone: 'capacity', value: 8 },
    ])
    expect(charts[1].references).toEqual([]) // no memory requests, capacity unknown
  })

  test('a series with no value at all makes no chart', () => {
    expect(chartsFor('PersistentVolumeClaim', history({ series: [{ metric: 'pvc_used', values: [null, null] }] }))).toEqual([])
  })
})
