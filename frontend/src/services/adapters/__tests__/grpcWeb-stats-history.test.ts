/**
 * grpcWeb-stats-history.test.ts — GetUsageHistory over gRPC-Web:
 * the request's enums, and the answer mapped to the Wails shape (gaps as
 * null, times in ms, enums as strings, unknown metrics dropped).
 */
import { describe, test, expect, vi } from 'vitest'
import { create } from '@bufbuild/protobuf'
import { getUsageHistory } from '../grpcWeb-stats'
import {
  GetUsageHistoryResponseSchema,
  UsageMetric,
  UsageRequestsSource,
  UsageSource,
  UsageTargetKind,
  UsageWindow,
} from '@/gen/scout/v1/stats_pb.js'

type StatsClient = Parameters<typeof getUsageHistory>[0]

describe('getUsageHistory', () => {
  test('sends the kind and window as enums and maps a store answer', async () => {
    const resp = create(GetUsageHistoryResponseSchema, {
      source: UsageSource.STORE,
      start: { seconds: 1000n, nanos: 0 },
      stepSeconds: 15n,
      points: 3,
      series: [
        { metric: UsageMetric.CPU, values: [1, 0, 3], gaps: [1] },
        { metric: 99 as UsageMetric, values: [7] },
      ],
      restartsAvailable: true,
      restarts: [{ at: { seconds: 1015n, nanos: 0 }, pod: 'p', container: 'c', oom: true }],
      requestsSource: UsageRequestsSource.CURRENT,
      current: { pods: 2, cpuRequests: 1, memoryRequests: 2, cpuLimits: 4 },
      fullInSeconds: 3600n,
    })
    const client = { getUsageHistory: vi.fn().mockResolvedValue(resp) }
    const signal = new AbortController().signal
    const result = await getUsageHistory(client as unknown as StatsClient,
      { clusterId: 'c1', kind: 'CronJob', namespace: 'prod', name: 'backup', window: '7d' }, signal)
    expect(client.getUsageHistory).toHaveBeenCalledWith(
      { clusterId: 'c1', kind: UsageTargetKind.CRON_JOB, namespace: 'prod', name: 'backup', window: UsageWindow.WEEK },
      { signal })
    expect(result).toEqual({
      source: 'store',
      reason: '',
      startMs: 1_000_000,
      stepSeconds: 15,
      points: 3,
      series: [{ metric: 'cpu', values: [1, null, 3] }],
      restartsAvailable: true,
      restarts: [{ atMs: 1_015_000, pod: 'p', container: 'c', oom: true }],
      requestsSource: 'current',
      current: { pods: 2, cpuRequests: 1, memoryRequests: 2, cpuLimits: 4, memoryLimits: undefined },
      podsKnownSinceMs: undefined,
      fullInSeconds: 3600,
      partial: false,
      tooLarge: false,
      podsUnknown: false,
    })
  })

  test('maps none', async () => {
    const none = create(GetUsageHistoryResponseSchema, { source: UsageSource.NONE, reason: 'not_found' })
    const client = { getUsageHistory: vi.fn().mockResolvedValue(none) } as unknown as StatsClient
    expect(await getUsageHistory(client, { clusterId: 'c1', kind: 'Node', namespace: '', name: 'n1', window: '1h' }))
      .toMatchObject({ source: 'none', reason: 'not_found', series: [], requestsSource: '', current: undefined })
  })
})
