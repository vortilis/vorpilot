/**
 * wails-listeners.test.ts — Wails adapters remove their
 * runtime listeners one microtask after the dispatch that ends them.
 *
 * The runtime mock models Wails v2.11.0 notifyListeners
 * (internal/frontend/runtime/desktop/events.js): it snapshots a channel's
 * listeners, runs them, then writes the snapshot back — so a listener removed
 * synchronously inside that dispatch comes back. Covered: pod logs ended by
 * their own error event, namespace events unsubscribed from onStreamEnd, a node
 * action finished by its summary on the SHARED channel (a resurrected handler
 * used to call the finished operation's callbacks again on the next action),
 * exec output closed from its own output, the file browser's listing (the
 * Desktop user of the shared scout:exec:output channel) and download ended by
 * their own events, and discovery unsubscribed from its snapshot callback.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'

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
    return () => {
      listeners[channel] = (listeners[channel] ?? []).filter(l => l !== listener)
      if (listeners[channel].length === 0) delete listeners[channel]
    }
  }),
  EventsOff: vi.fn((channel: string) => { delete listeners[channel] }),
}))

vi.mock('../../../../wailsjs/go/backend/ScoutBackend', async () => {
  const { vi: v } = await import('vitest')
  const names = [
    'ApplyManifest', 'CanPortForward', 'CancelBulkAction', 'CancelCronJobAction', 'CancelJobAction',
    'CancelNodeAction', 'CheckLocalPortAvailable', 'CloseExecSession', 'ClosePortForwardSession',
    'CreateExecSession', 'CreateLocalPortForward', 'ExecuteBulkAction', 'ExecuteCronJobAction',
    'ExecuteJobAction', 'ExecuteNodeAction', 'ExecuteWorkloadAction', 'GetAllPermissions', 'GetExposedPorts',
    'GetManifest', 'GetPermissionsSummary', 'GetResource', 'GetTopology', 'ListActiveSessions',
    'ListActiveSessionsWithHealth', 'ListAllActiveSessions', 'ListAllActiveSessionsWithHealth', 'ListResources',
    'PatchResource', 'ResolveServiceEndpoints', 'SendExecInput', 'StopWatchApiDiscovery',
    'StopWatchControllerLogs', 'StopWatchNamespaceEvents', 'StopWatchPodLogs', 'StopWatchResourceEvents',
    'WatchApiDiscovery', 'WatchControllerLogs', 'WatchExecOutput', 'WatchNamespaceEvents', 'WatchPodLogs',
    'WatchResourceEvents', 'DownloadFileToDisk', 'UploadFileChunk', 'UploadFileFromPath', 'SelectFilesForUpload',
    'GetDownloadsPath', 'SaveTextFile', 'RevealInFinder',
  ]
  return Object.fromEntries(names.map(name => [name, v.fn().mockResolvedValue({})]))
})

import { watchPodLogs, watchNamespaceEvents, watchExecOutput } from '../wails-sessions'
import { executeNodeAction } from '../wails-actions'
import { createDiscoveryWatcher } from '../wails-discovery'
import { listFiles, downloadFile } from '../wails-files'
import * as backend from '../../../../wailsjs/go/backend/ScoutBackend'

const flush = () => new Promise<void>(resolve => setTimeout(resolve, 0))

function channelStartingWith(prefix: string): string {
  const channel = Object.keys(listeners).find(k => k.startsWith(prefix) && !k.endsWith(':error'))
  if (!channel) throw new Error(`no channel ${prefix}`)
  return channel
}

describe('Wails listeners removed after the dispatch that ends them', () => {
  beforeEach(() => {
    for (const key of Object.keys(listeners)) delete listeners[key]
  })

  test('pod logs ended by their own error event leave no listener', async () => {
    const callback = vi.fn()
    const onStreamEnd = vi.fn()
    watchPodLogs({ clusterId: 'c', namespace: 'n', podName: 'p' } as never, callback, onStreamEnd)
    const channel = channelStartingWith('scout:podlogs:')

    emit(`${channel}:error`, { error: 'boom' })
    emit(`${channel}:error`, { error: 'again' }) // before the deferred removal
    await flush()

    expect(listeners[channel]).toBeUndefined()
    expect(listeners[`${channel}:error`]).toBeUndefined()
    expect(onStreamEnd).toHaveBeenCalledTimes(1)
    expect(callback).toHaveBeenCalledTimes(1) // one ERROR entry
  })

  test('namespace events unsubscribed from onStreamEnd leave no listener', async () => {
    let unsubscribe: () => void = () => {}
    unsubscribe = watchNamespaceEvents({ clusterId: 'c', namespace: 'n' } as never, vi.fn(), () => unsubscribe())
    const channel = channelStartingWith('scout:namespace-events:')

    emit(`${channel}:error`, { error: 'boom' })
    await flush()

    expect(listeners[channel]).toBeUndefined()
    expect(listeners[`${channel}:error`]).toBeUndefined()
  })

  test("a finished node action is not called again by the next action's summary", async () => {
    const first = { onUpdate: vi.fn(), onComplete: vi.fn() }
    executeNodeAction({ clusterId: 'c', action: 'CORDON', names: ['n1'] } as never, first.onUpdate, undefined, first.onComplete)
    emit('node-action-summary', { totalTargets: 1, successful: 1, failed: 0 })
    await flush()
    expect(listeners['node-action-summary']).toBeUndefined()

    const second = { onUpdate: vi.fn(), onComplete: vi.fn() }
    executeNodeAction({ clusterId: 'c', action: 'CORDON', names: ['n2'] } as never, second.onUpdate, undefined, second.onComplete)
    emit('node-action-summary', { totalTargets: 1, successful: 1, failed: 0 })
    await flush()

    expect(first.onComplete).toHaveBeenCalledTimes(1)
    expect(second.onComplete).toHaveBeenCalledTimes(1)
    expect(listeners['node-action-summary']).toBeUndefined()
  })

  test('exec output closed from its own output leaves no listener on the shared channel', async () => {
    let stop: () => void = () => {}
    const callback = vi.fn(() => stop())
    stop = watchExecOutput('s1', callback)

    emit('scout:exec:output', { sessionId: 's1', output: { exitCode: 0 } })
    emit('scout:exec:output', { sessionId: 's1', output: { exitCode: 0 } })
    await flush()

    expect(callback).toHaveBeenCalledTimes(1)
    expect(listeners['scout:exec:output']).toBeUndefined()
    expect(listeners['scout:exec:error']).toBeUndefined()
  })

  test('a file listing ended by its exit event leaves no listener on the shared exec channel', async () => {
    vi.mocked(backend.CreateExecSession).mockResolvedValueOnce({ sessionId: 'ls-1', status: 'READY', message: '' } as never)
    const listing = listFiles({ clusterId: 'c', namespace: 'n', podName: 'p', container: 'c' }, '/tmp')
    await flush() // session created, watch registered
    expect(listeners['scout:exec:output']).toHaveLength(1)

    emit('scout:exec:output', { sessionId: 'ls-1', output: { exit: { exitCode: 0 } } })
    await listing
    await flush()

    expect(listeners['scout:exec:output']).toBeUndefined()
    expect(listeners['scout:exec:error']).toBeUndefined()
  })

  test('a download finished by its complete event leaves no file listener', async () => {
    vi.mocked(backend.DownloadFileToDisk).mockResolvedValueOnce('dl-1' as never)
    const download = downloadFile({ clusterId: 'c', namespace: 'n', podName: 'p', container: 'c' }, '/tmp/a', vi.fn())
    await flush()
    expect(listeners['scout:file:complete']).toHaveLength(1)

    emit('scout:file:complete', { sessionId: 'dl-1', totalBytes: 1, filePath: '/Users/me/Downloads/a' })
    await download
    await flush()

    expect(listeners['scout:file:complete']).toBeUndefined()
    expect(listeners['scout:file:progress']).toBeUndefined()
    expect(listeners['scout:file:error']).toBeUndefined()
  })

  test('discovery unsubscribed from its snapshot callback leaves no listener', async () => {
    const watcher = createDiscoveryWatcher({ resetActivityTimer: vi.fn(), clearActivityTimer: vi.fn() } as never)
    let unsubscribe: () => void = () => {}
    const callback = vi.fn(() => unsubscribe())
    unsubscribe = watcher.watchKubernetesApiDiscovery({ clusterId: 'c' } as never, callback)
    const channel = Object.keys(listeners)[0]

    emit(channel, { resources: [] })
    emit(channel, { resources: [] })
    await flush()

    expect(callback).toHaveBeenCalledTimes(1)
    expect(listeners[channel]).toBeUndefined()
  })
})
