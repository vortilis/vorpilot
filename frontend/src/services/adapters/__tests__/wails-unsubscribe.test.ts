/**
 * wails-unsubscribe.test.ts — per-subscription cleanup verification
 * for WailsAdapter.watchClusters and WailsAdapter.watchKubernetesApiDiscovery.
 *
 * Every watch{Clusters,KubernetesApiDiscovery} call mints a fresh UUID subId via
 * useSubscriptionLifecycle.register(), subscribes to a per-sub Wails channel
 * (`scout:{family}:{subId}`), and on unsubscribe calls
 * StopWatch{Clusters,ApiDiscovery}(subId) directly. A Stop that cancels the
 * wrong subscription is structurally impossible — UUIDs cannot collide.
 *
 * The deprecated no-arg `stopWatchClusters()` and
 * `stopWatchKubernetesApiDiscovery(req)` adapter methods have been REMOVED
 * from `IScoutAdapter` — see types.ts.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type EventHandler = (...args: any[]) => void
const eventHandlers: Record<string, EventHandler[]> = {}

const mockEventsOff = vi.fn()
const mockStopWatchClusters = vi.fn().mockResolvedValue(undefined)
const mockStopWatchApiDiscovery = vi.fn().mockResolvedValue(undefined)
const mockWatchClusters = vi.fn().mockResolvedValue(undefined)
const mockWatchApiDiscovery = vi.fn().mockResolvedValue(undefined)

vi.mock('../../../../wailsjs/runtime/runtime', () => ({
  EventsOn: vi.fn((eventName: string, handler: EventHandler) => {
    if (!eventHandlers[eventName]) eventHandlers[eventName] = []
    eventHandlers[eventName].push(handler)
    return () => {
      eventHandlers[eventName] = (eventHandlers[eventName] || []).filter(h => h !== handler)
    }
  }),
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  EventsOff: (...args: any[]) => mockEventsOff(...args),
}))

vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  ListClusters: vi.fn().mockResolvedValue([]),
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  WatchClusters: (...args: any[]) => mockWatchClusters(...args),
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  StopWatchClusters: (...args: any[]) => mockStopWatchClusters(...args),
  WatchResources: vi.fn().mockResolvedValue(undefined),
  StopWatchResources: vi.fn().mockResolvedValue(undefined),
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  WatchApiDiscovery: (...args: any[]) => mockWatchApiDiscovery(...args),
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  StopWatchApiDiscovery: (...args: any[]) => mockStopWatchApiDiscovery(...args),
  GetMemoryStats: vi.fn().mockResolvedValue({}),
  ForceGC: vi.fn().mockResolvedValue(undefined),
  GetInformerStats: vi.fn().mockResolvedValue({}),
  ForceRevalidateClusters: vi.fn().mockResolvedValue({ triggered: false, count: 0 }),
  // Session/action/file functions — needed for module resolution
  WatchPodLogs: vi.fn().mockResolvedValue(undefined),
  WatchControllerLogs: vi.fn().mockResolvedValue(undefined),
  WatchNamespaceEvents: vi.fn().mockResolvedValue(undefined),
  WatchResourceEvents: vi.fn().mockResolvedValue(undefined),
  StopWatchPodLogs: vi.fn().mockResolvedValue(undefined),
  StopWatchControllerLogs: vi.fn().mockResolvedValue(undefined),
  StopWatchNamespaceEvents: vi.fn().mockResolvedValue(undefined),
  StopWatchResourceEvents: vi.fn().mockResolvedValue(undefined),
  WatchExecOutput: vi.fn().mockResolvedValue(undefined),
  CreateExecSession: vi.fn().mockResolvedValue({}),
  SendExecInput: vi.fn().mockResolvedValue({}),
  CloseExecSession: vi.fn().mockResolvedValue({}),
  GetTopology: vi.fn().mockResolvedValue({}),
  GetAllPermissions: vi.fn().mockResolvedValue({}),
  GetPermissionsSummary: vi.fn().mockResolvedValue({}),
  CanPortForward: vi.fn().mockResolvedValue({}),
  GetExposedPorts: vi.fn().mockResolvedValue([]),
  CheckLocalPortAvailable: vi.fn().mockResolvedValue(true),
  CreateLocalPortForward: vi.fn().mockResolvedValue({}),
  ListActiveSessions: vi.fn().mockResolvedValue([]),
  ListActiveSessionsWithHealth: vi.fn().mockResolvedValue([]),
  ListAllActiveSessions: vi.fn().mockResolvedValue([]),
  ListAllActiveSessionsWithHealth: vi.fn().mockResolvedValue([]),
  ClosePortForwardSession: vi.fn().mockResolvedValue({}),
  ExecuteNodeAction: vi.fn().mockResolvedValue({}),
  ExecuteCronJobAction: vi.fn().mockResolvedValue({}),
  ExecuteJobAction: vi.fn().mockResolvedValue({}),
  ExecuteBulkAction: vi.fn().mockResolvedValue({}),
  ExecuteWorkloadAction: vi.fn().mockResolvedValue({}),
  GetManifest: vi.fn().mockResolvedValue({}),
  ApplyManifest: vi.fn().mockResolvedValue({}),
  GetResource: vi.fn().mockResolvedValue({}),
  ListResources: vi.fn().mockResolvedValue({}),
  ListFiles: vi.fn().mockResolvedValue([]),
  DownloadFileToDisk: vi.fn().mockResolvedValue(''),
  UploadFileChunk: vi.fn().mockResolvedValue({}),
  UploadFileByPath: vi.fn().mockResolvedValue({}),
  SelectFilesForUpload: vi.fn().mockResolvedValue([]),
  DeleteFiles: vi.fn().mockResolvedValue({}),
  GetDownloadsPath: vi.fn().mockResolvedValue(''),
  SaveTextFile: vi.fn().mockResolvedValue({}),
  RevealInFinder: vi.fn().mockResolvedValue(undefined),
  GetNodeStats: vi.fn().mockResolvedValue({}),
  SyncDiagnostics: vi.fn().mockResolvedValue({}),
  Heartbeat: vi.fn().mockResolvedValue(undefined),
}))

import { WailsAdapter } from '../wails'

function flushMicrotasks() {
  return new Promise<void>(resolve => setTimeout(resolve, 0))
}

/**
 * Find the channel name registered for a given prefix. Adapter generates
 * "scout:{family}:{uuid}" — tests don't know the uuid upfront, so we scan
 * eventHandlers keys instead of hard-coding.
 */
function channelFor(prefix: string): string {
  const match = Object.keys(eventHandlers).find(k => k.startsWith(prefix) && !k.endsWith(':error'))
  if (!match) throw new Error(`No channel registered with prefix ${prefix}`)
  return match
}

beforeEach(() => {
  for (const key of Object.keys(eventHandlers)) {
    delete eventHandlers[key]
  }
  mockStopWatchClusters.mockClear()
  mockStopWatchApiDiscovery.mockClear()
  mockWatchClusters.mockClear()
  mockWatchApiDiscovery.mockClear()
  mockEventsOff.mockClear()
})

// ============================================================
// watchClusters — per-subscription cleanup calls StopWatchClusters(subId)
// ============================================================

describe('WailsAdapter.watchClusters — per-sub cleanup', () => {
  test('unsubscribe calls StopWatchClusters with the exact subId minted at register', async () => {
    const adapter = new WailsAdapter()
    const callback = vi.fn()

    const unsubscribe = adapter.watchClusters(callback)
    await flushMicrotasks()

    expect(mockWatchClusters).toHaveBeenCalledTimes(1)
    const callArg = mockWatchClusters.mock.calls[0][0]
    expect(callArg.subscriptionId).toMatch(/^[0-9a-f-]{36}$/)
    expect(callArg.clientSessionId).toMatch(/^[0-9a-f-]{36}$/)

    const channel = channelFor('scout:cluster:')
    const subId = channel.replace('scout:cluster:', '')
    expect(callArg.subscriptionId).toBe(subId)

    unsubscribe()

    expect(mockStopWatchClusters).toHaveBeenCalledWith(subId)
    expect(eventHandlers[channel]).toHaveLength(0)
  })

  test('two concurrent watchClusters subs use distinct subIds and channels', async () => {
    const adapter = new WailsAdapter()
    const cb1 = vi.fn()
    const cb2 = vi.fn()

    const unsub1 = adapter.watchClusters(cb1)
    await flushMicrotasks()
    const channel1 = channelFor('scout:cluster:')
    const sub1 = channel1.replace('scout:cluster:', '')

    const unsub2 = adapter.watchClusters(cb2)
    await flushMicrotasks()
    const allChannels = Object.keys(eventHandlers).filter(
      k => k.startsWith('scout:cluster:') && !k.endsWith(':error'),
    )
    const channel2 = allChannels.find(c => c !== channel1)!
    const sub2 = channel2.replace('scout:cluster:', '')

    expect(sub1).not.toBe(sub2)
    expect(mockWatchClusters).toHaveBeenCalledTimes(2)

    // First unsub stops sub1; sub2 stays untouched.
    unsub1()
    expect(mockStopWatchClusters).toHaveBeenCalledWith(sub1)
    expect(mockStopWatchClusters).not.toHaveBeenCalledWith(sub2)
    expect(eventHandlers[channel2]).toHaveLength(1)

    unsub2()
    expect(mockStopWatchClusters).toHaveBeenCalledWith(sub2)
  })

  test('events emitted on per-sub channel route to that callback only', async () => {
    const adapter = new WailsAdapter()
    const cb = vi.fn()

    adapter.watchClusters(cb)
    await flushMicrotasks()
    const channel = channelFor('scout:cluster:')

    const fakeEvent = { action: 'ADDED', cluster: { name: 'test-cluster' } }
    const handlers = eventHandlers[channel] ?? []
    handlers[0](fakeEvent)

    expect(cb).toHaveBeenCalledWith(fakeEvent)
  })

  /**
   * A WatchClusters that fails after teardown must not report a
   * stream end for a subscription the caller already abandoned.
   *
   * Narrower than the discovery equivalent below: the Go binding registers,
   * opens the stream, spawns its read goroutine and returns immediately, so this
   * promise settles in IPC microseconds rather than living as long as the stream.
   * The consequence is the same though — the store's handler would drop the
   * handle of whatever stream is current by then.
   */
  test('a WatchClusters rejection after unsubscribe does not report a stream end', async () => {
    let fail: (e: Error) => void = () => {}
    mockWatchClusters.mockImplementationOnce(
      () => new Promise<void>((_resolve, reject) => { fail = reject })
    )

    const adapter = new WailsAdapter()
    const onStreamEnd = vi.fn()
    const unsubscribe = adapter.watchClusters(vi.fn(), onStreamEnd)

    unsubscribe()

    fail(new Error('transport gone'))
    await flushMicrotasks()

    expect(onStreamEnd).not.toHaveBeenCalled()
  })

  /**
   * The error channel is deferred by one microtask (see the
   * errorHandler comment in wails.ts), so this pins that the deferral does not
   * swallow the notification on a live subscription.
   */
  test('an error-channel event on a live subscription still reports a stream end', async () => {
    const adapter = new WailsAdapter()
    const onStreamEnd = vi.fn()

    adapter.watchClusters(vi.fn(), onStreamEnd)
    await flushMicrotasks()

    const channel = channelFor('scout:cluster:')
    eventHandlers[`${channel}:error`][0]({ source: 'clusters', message: 'boom' })
    await flushMicrotasks()

    expect(onStreamEnd).toHaveBeenCalledWith('error')
  })

  /**
   * And the mirror: an error-channel event that lands after
   * teardown must stay silent. In production cancelError() has already removed
   * the handler, but Wails' notifyListeners resurrects a listener that cancels
   * itself mid-dispatch (v2.11.0, see the errorHandler comment in wails.ts), so
   * the `disposed` flag is what actually guarantees silence.
   */
  test('an error-channel event after unsubscribe does not report a stream end', async () => {
    const adapter = new WailsAdapter()
    const onStreamEnd = vi.fn()

    const unsubscribe = adapter.watchClusters(vi.fn(), onStreamEnd)
    await flushMicrotasks()

    const channel = channelFor('scout:cluster:')
    // Grab the handler BEFORE tearing down — mirroring the resurrection, where
    // the runtime keeps a reference that cancelError could not take away.
    const errorHandler = eventHandlers[`${channel}:error`][0]

    unsubscribe()
    errorHandler({ source: 'clusters', message: 'boom' })
    await flushMicrotasks()

    expect(onStreamEnd).not.toHaveBeenCalled()
  })
})

// ============================================================
// watchKubernetesApiDiscovery — per-subscription cleanup calls StopWatchApiDiscovery(subId)
// ============================================================

describe('WailsAdapter.watchKubernetesApiDiscovery — per-sub cleanup', () => {
  test('unsubscribe calls StopWatchApiDiscovery with the exact subId', async () => {
    const adapter = new WailsAdapter()
    const callback = vi.fn()
    const request = { clusterId: 'cluster-1' }

    const unsubscribe = adapter.watchKubernetesApiDiscovery(request, callback)
    await flushMicrotasks()

    expect(mockWatchApiDiscovery).toHaveBeenCalledTimes(1)
    const callArg = mockWatchApiDiscovery.mock.calls[0][0]
    expect(callArg.subscriptionId).toMatch(/^[0-9a-f-]{36}$/)
    expect(callArg.clusterId).toBe('cluster-1')

    const channel = channelFor('scout:discovery:')
    const subId = channel.replace('scout:discovery:', '')
    expect(callArg.subscriptionId).toBe(subId)

    unsubscribe()
    expect(mockStopWatchApiDiscovery).toHaveBeenCalledWith(subId)
  })

  test('two concurrent discovery subs (same cluster) use distinct subIds', async () => {
    const adapter = new WailsAdapter()
    const cb1 = vi.fn()
    const cb2 = vi.fn()
    const request = { clusterId: 'cluster-1' }

    const unsub1 = adapter.watchKubernetesApiDiscovery(request, cb1)
    await flushMicrotasks()
    const channel1 = channelFor('scout:discovery:')
    const sub1 = channel1.replace('scout:discovery:', '')

    const unsub2 = adapter.watchKubernetesApiDiscovery(request, cb2)
    await flushMicrotasks()
    const allChannels = Object.keys(eventHandlers).filter(
      k => k.startsWith('scout:discovery:') && !k.endsWith(':error'),
    )
    const channel2 = allChannels.find(c => c !== channel1)!
    const sub2 = channel2.replace('scout:discovery:', '')

    expect(sub1).not.toBe(sub2)
    expect(mockWatchApiDiscovery).toHaveBeenCalledTimes(2)

    unsub1()
    expect(mockStopWatchApiDiscovery).toHaveBeenCalledWith(sub1)
    expect(mockStopWatchApiDiscovery).not.toHaveBeenCalledWith(sub2)
    expect(eventHandlers[channel2]).toHaveLength(1)

    unsub2()
    expect(mockStopWatchApiDiscovery).toHaveBeenCalledWith(sub2)
  })

  test('discovery snapshot delivered on per-sub channel routes to its callback', async () => {
    const adapter = new WailsAdapter()
    const cbCluster1 = vi.fn()

    adapter.watchKubernetesApiDiscovery({ clusterId: 'c1' }, cbCluster1)
    await flushMicrotasks()
    const channel = channelFor('scout:discovery:')

    const snapshot = { clusterId: 'c1', resources: [], resourceCount: 0, isHeartbeat: false }
    const handlers = eventHandlers[channel] ?? []
    handlers[0](snapshot)

    expect(cbCluster1).toHaveBeenCalledWith(snapshot)
  })

  /**
   * The WatchApiDiscovery promise settling after teardown must not
   * resurrect the activity timer.
   *
   * Production shape: the store replaces a discovery subscription while its
   * initial RPC is still in flight. unsubscribe() clears the 70s activity timer
   * and will never run again — but the pending .then re-armed that timer inside
   * the now-dead closure. On expiry it called onStreamEnd('closed') for a
   * long-replaced subscription, and the store's handler dropped the handle of
   * the CURRENT stream. That stream then ran to process exit with nothing
   * holding a reference to it.
   */
  test('a WatchApiDiscovery promise settling after unsubscribe does not re-arm the activity timer', async () => {
    vi.useFakeTimers()
    try {
      let settle: () => void = () => {}
      mockWatchApiDiscovery.mockImplementationOnce(
        () => new Promise<void>((resolve) => { settle = resolve })
      )

      const adapter = new WailsAdapter()
      const onStreamEnd = vi.fn()
      const unsubscribe = adapter.watchKubernetesApiDiscovery(
        { clusterId: 'cluster-1' },
        vi.fn(),
        onStreamEnd
      )

      // Torn down while the RPC is still in flight.
      unsubscribe()

      // ...and only now does the RPC settle.
      settle()
      await Promise.resolve()
      await Promise.resolve()

      // Well past ACTIVITY_TIMEOUT_MS (70s).
      vi.advanceTimersByTime(120_000)

      expect(onStreamEnd).not.toHaveBeenCalled()
    } finally {
      vi.useRealTimers()
    }
  })

  /**
   * The same guard on the rejection path: a WatchApiDiscovery that
   * fails after teardown must not report a stream end for a subscription the
   * caller already abandoned.
   */
  test('a WatchApiDiscovery rejection after unsubscribe does not report a stream end', async () => {
    let fail: (e: Error) => void = () => {}
    mockWatchApiDiscovery.mockImplementationOnce(
      () => new Promise<void>((_resolve, reject) => { fail = reject })
    )

    const adapter = new WailsAdapter()
    const onStreamEnd = vi.fn()
    const unsubscribe = adapter.watchKubernetesApiDiscovery(
      { clusterId: 'cluster-1' },
      vi.fn(),
      onStreamEnd
    )

    unsubscribe()

    fail(new Error('transport gone'))
    await flushMicrotasks()

    expect(onStreamEnd).not.toHaveBeenCalled()
  })
})
