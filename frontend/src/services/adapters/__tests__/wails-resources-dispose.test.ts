/**
 * wails-resources-dispose.test.ts — WailsAdapter.watchResources
 * cleanup inside a dispatch of its own channel.
 *
 * The runtime mock models Wails v2.11.0 notifyListeners
 * (internal/frontend/runtime/desktop/events.js): it snapshots the listener
 * array, runs the callbacks, then writes the snapshot back. A synchronous
 * EventsOff from inside a callback (a consumer unsubscribing on an event) was
 * undone by that write-back and the listener stayed for the life of the
 * process. Also: an unsubscribe before Go answers WatchResources must not arm
 * the activity timer for a subscription nobody holds.
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Listener = (...args: any[]) => void
const listeners: Record<string, Listener[]> = {}

/** Wails notifyListeners: snapshot, dispatch, write the snapshot back. */
function emit(channel: string, data: unknown): void {
  const snapshot = listeners[channel]?.slice() ?? []
  if (!snapshot.length) return
  for (const listener of snapshot) listener(data)
  listeners[channel] = snapshot
}

vi.mock('../../../../wailsjs/runtime/runtime', () => ({
  EventsOn: vi.fn((channel: string, listener: Listener) => {
    (listeners[channel] ??= []).push(listener)
    return () => { listeners[channel] = (listeners[channel] ?? []).filter(l => l !== listener) }
  }),
  EventsOff: vi.fn((channel: string) => { delete listeners[channel] }),
}))

const backend = vi.hoisted(() => ({
  watchResources: null as unknown as ReturnType<typeof vi.fn>,
  stopWatchResources: null as unknown as ReturnType<typeof vi.fn>,
}))

vi.mock('../../../../wailsjs/go/backend/ScoutBackend', async () => {
  const { vi: v } = await import('vitest')
  backend.watchResources = v.fn().mockResolvedValue(undefined)
  backend.stopWatchResources = v.fn().mockResolvedValue(undefined)
  const names = [
    'ListClusters', 'WatchClusters', 'StopWatchClusters', 'WatchApiDiscovery', 'StopWatchApiDiscovery',
    'GetMemoryStats', 'ForceGC', 'GetInformerStats', 'ForceRevalidateClusters',
    'WatchPodLogs', 'WatchControllerLogs', 'WatchNamespaceEvents', 'WatchResourceEvents',
    'StopWatchPodLogs', 'StopWatchControllerLogs', 'StopWatchNamespaceEvents', 'StopWatchResourceEvents',
    'WatchExecOutput', 'CreateExecSession', 'SendExecInput', 'CloseExecSession', 'GetTopology',
    'GetAllPermissions', 'GetPermissionsSummary', 'CanPortForward', 'GetExposedPorts',
    'CheckLocalPortAvailable', 'CreateLocalPortForward', 'ListActiveSessions', 'ListActiveSessionsWithHealth',
    'ListAllActiveSessions', 'ListAllActiveSessionsWithHealth', 'ClosePortForwardSession', 'ExecuteNodeAction',
    'ExecuteCronJobAction', 'ExecuteJobAction', 'ExecuteBulkAction', 'ExecuteWorkloadAction', 'GetManifest',
    'ApplyManifest', 'GetResource', 'ListResources', 'ListFiles', 'DownloadFileToDisk', 'UploadFileChunk',
    'UploadFileByPath', 'SelectFilesForUpload', 'DeleteFiles', 'GetDownloadsPath', 'SaveTextFile', 'RevealInFinder',
    'GetNodeStats', 'SyncDiagnostics', 'Heartbeat',
  ]
  return {
    ...Object.fromEntries(names.map(name => [name, v.fn().mockResolvedValue(undefined)])),
    WatchResources: backend.watchResources,
    StopWatchResources: backend.stopWatchResources,
  }
})

import { WailsAdapter } from '../wails'

const request = { clusterId: 'c1', resourceType: 'pods', namespace: '' }

function resourceChannel(): string {
  const channel = Object.keys(listeners).find(k => k.startsWith('scout:resources:'))
  if (!channel) throw new Error('no scout:resources channel registered')
  return channel
}

const flush = () => new Promise<void>(resolve => setTimeout(resolve, 0))

describe('WailsAdapter.watchResources — dispose', () => {
  beforeEach(() => {
    for (const key of Object.keys(listeners)) delete listeners[key]
    backend.watchResources.mockReset().mockResolvedValue(undefined)
    backend.stopWatchResources.mockClear()
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  test('unsubscribing from inside an event callback leaves no listener behind', async () => {
    const adapter = new WailsAdapter()
    let unsubscribe: () => void = () => {}
    const callback = vi.fn(() => unsubscribe())
    unsubscribe = adapter.watchResources(request as never, callback)
    await flush()
    const channel = resourceChannel()

    emit(channel, [{ eventType: 'ADDED' }, { eventType: 'MODIFIED' }])
    await flush()

    expect(listeners[channel]).toBeUndefined()
    expect(callback).toHaveBeenCalledTimes(1) // the rest of the batch is dropped
    expect(backend.stopWatchResources).toHaveBeenCalledTimes(1)
  })

  test('events delivered between cleanup and the deferred EventsOff are ignored', async () => {
    const adapter = new WailsAdapter()
    const callback = vi.fn()
    const unsubscribe = adapter.watchResources(request as never, callback)
    await flush()
    const channel = resourceChannel()

    unsubscribe()
    emit(channel, [{ eventType: 'ADDED' }]) // same tick, listener not removed yet
    await flush()

    expect(callback).not.toHaveBeenCalled()
    expect(listeners[channel]).toBeUndefined()
  })

  test('cleanup is idempotent', async () => {
    const adapter = new WailsAdapter()
    const unsubscribe = adapter.watchResources(request as never, vi.fn())
    await flush()
    unsubscribe()
    unsubscribe()
    expect(backend.stopWatchResources).toHaveBeenCalledTimes(1)
  })

  test('an activity timeout cleans the subscription up before telling the consumer', async () => {
    vi.useFakeTimers()
    const adapter = new WailsAdapter()
    const order: string[] = []
    backend.stopWatchResources.mockImplementation(() => { order.push('stop'); return Promise.resolve() })
    const onStreamEnd = vi.fn(() => { order.push('onStreamEnd') })
    adapter.watchResources(request as never, vi.fn(), onStreamEnd)
    await vi.advanceTimersByTimeAsync(0) // WatchResources resolves, timer armed
    const channel = resourceChannel()

    await vi.advanceTimersByTimeAsync(70_000) // ACTIVITY_TIMEOUT_MS

    expect(onStreamEnd).toHaveBeenCalledWith('closed')
    expect(onStreamEnd).toHaveBeenCalledTimes(1)
    // Go watcher stopped (not left to the reaper), before the consumer resubscribes
    expect(order).toEqual(['stop', 'onStreamEnd'])
    expect(listeners[channel]).toBeUndefined()
  })

  test('unsubscribing before Go answers does not arm the activity timer', async () => {
    let answer: () => void = () => {}
    backend.watchResources.mockImplementationOnce(() => new Promise<void>(resolve => { answer = resolve }))
    vi.useFakeTimers()
    const adapter = new WailsAdapter()
    const onStreamEnd = vi.fn()
    const unsubscribe = adapter.watchResources(request as never, vi.fn(), onStreamEnd)

    unsubscribe()
    answer()
    await vi.runAllTimersAsync()

    expect(onStreamEnd).not.toHaveBeenCalled()
  })
})
