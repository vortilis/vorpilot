/**
 * wails-sessions.test.ts — Unit tests for streaming functions in wails-sessions.ts.
 *
 * Subscriptions are subId-scoped end-to-end.
 *  - watch* functions mint a per-call UUID via useSubscriptionLifecycle.register()
 *    and subscribe to per-sub Wails event channels ("scout:{family}:{subId}").
 *  - Unsubscribe closures CALL StopWatch*(subId) — a key-collision race is
 *    structurally impossible because subId is UUID-unique per call.
 *  - lifecycle.unregister(subId) removes the id from the active set so the
 *    next heartbeat does not report a dead sub.
 *
 * Coverage targets:
 * - watchPodLogs / watchControllerLogs: per-sub channel, unsubscribe calls Stop
 * - watchNamespaceEvents / watchResourceEvents: same pattern
 * - watchExecOutput: shared "scout:exec:output|error" channel scoped by
 *   sessionId in payload filter (NOT a per-sub Wails channel — exec sessions
 *   pre-exist the per-sub channel model). The BACKEND exec stream is in
 *   the unified subscription registry under subId
 *   "exec:" + sessionId; the JS-side cleanup of the registry entry happens
 *   via closeExecSession → backend StopWatchExecOutput → CancelBySubID. The
 *   watchExecOutput unsubscribe closure only tears down JS event listeners.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'

// ============================================================
// Event handler registry — mimics Wails EventsOn/EventsOff behavior
// ============================================================

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type EventHandler = (...args: any[]) => void
const eventHandlers: Record<string, EventHandler[]> = {}

// Track cancel calls for assertions
const cancelCalls: (() => void)[] = []

vi.mock('../../../../wailsjs/runtime/runtime', () => ({
  EventsOn: vi.fn((eventName: string, handler: EventHandler) => {
    if (!eventHandlers[eventName]) eventHandlers[eventName] = []
    eventHandlers[eventName].push(handler)
    const cancel = () => {
      eventHandlers[eventName] = (eventHandlers[eventName] || []).filter(h => h !== handler)
    }
    cancelCalls.push(cancel)
    return cancel
  }),
}))

// Track which backend methods are called
const mockWatchPodLogs = vi.fn().mockResolvedValue(undefined)
const mockWatchControllerLogs = vi.fn().mockResolvedValue(undefined)
const mockWatchNamespaceEvents = vi.fn().mockResolvedValue(undefined)
const mockWatchResourceEvents = vi.fn().mockResolvedValue(undefined)
const mockWatchExecOutput = vi.fn().mockResolvedValue(undefined)
const mockStopWatchPodLogs = vi.fn().mockResolvedValue(undefined)
const mockStopWatchControllerLogs = vi.fn().mockResolvedValue(undefined)
const mockStopWatchNamespaceEvents = vi.fn().mockResolvedValue(undefined)
const mockStopWatchResourceEvents = vi.fn().mockResolvedValue(undefined)
const mockStopWatchExecOutput = vi.fn().mockResolvedValue(undefined)

vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  WatchPodLogs: (...args: unknown[]) => mockWatchPodLogs(...args),
  WatchControllerLogs: (...args: unknown[]) => mockWatchControllerLogs(...args),
  WatchNamespaceEvents: (...args: unknown[]) => mockWatchNamespaceEvents(...args),
  WatchResourceEvents: (...args: unknown[]) => mockWatchResourceEvents(...args),
  WatchExecOutput: (...args: unknown[]) => mockWatchExecOutput(...args),
  // Stop methods ARE called from unsubscribe closures (subId-scoped).
  StopWatchPodLogs: (...args: unknown[]) => mockStopWatchPodLogs(...args),
  StopWatchControllerLogs: (...args: unknown[]) => mockStopWatchControllerLogs(...args),
  StopWatchNamespaceEvents: (...args: unknown[]) => mockStopWatchNamespaceEvents(...args),
  StopWatchResourceEvents: (...args: unknown[]) => mockStopWatchResourceEvents(...args),
  StopWatchExecOutput: (...args: unknown[]) => mockStopWatchExecOutput(...args),
  CreateExecSession: vi.fn(),
  SendExecInput: vi.fn(),
  CloseExecSession: vi.fn(),
  GetTopology: vi.fn(),
  GetAllPermissions: vi.fn(),
  GetPermissionsSummary: vi.fn(),
  CanPortForward: vi.fn(),
  GetExposedPorts: vi.fn(),
  CheckLocalPortAvailable: vi.fn(),
  CreateLocalPortForward: vi.fn(),
  ListActiveSessions: vi.fn(),
  ListActiveSessionsWithHealth: vi.fn(),
  ListAllActiveSessions: vi.fn(),
  ListAllActiveSessionsWithHealth: vi.fn(),
  ClosePortForwardSession: vi.fn(),
}))

import {
  watchPodLogs,
  watchControllerLogs,
  watchNamespaceEvents,
  watchResourceEvents,
  watchExecOutput,
} from '../wails-sessions'
import { CLUSTER_CREDENTIALS_REJECTED, DESKTOP_CREDENTIALS_REJECTED_MESSAGE } from '../logStreamErrors'

// eslint-disable-next-line @typescript-eslint/no-explicit-any
function emitEvent(eventName: string, payload: any) {
  const handlers = eventHandlers[eventName] ?? []
  handlers.forEach(h => h(payload))
}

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
  // Clear all event handlers
  for (const key of Object.keys(eventHandlers)) {
    delete eventHandlers[key]
  }
  cancelCalls.length = 0

  // Reset mocks
  mockWatchPodLogs.mockClear()
  mockWatchControllerLogs.mockClear()
  mockWatchNamespaceEvents.mockClear()
  mockWatchResourceEvents.mockClear()
  mockWatchExecOutput.mockClear()
  mockStopWatchPodLogs.mockClear()
  mockStopWatchControllerLogs.mockClear()
  mockStopWatchNamespaceEvents.mockClear()
  mockStopWatchResourceEvents.mockClear()
  mockStopWatchExecOutput.mockClear()
})

// ============================================================
// watchPodLogs
// ============================================================

describe('watchPodLogs', () => {
  const podRequest = {
    clusterId: 'c1',
    namespace: 'default',
    podName: 'nginx-abc',
    containerName: 'nginx',
  }

  test('registers per-sub event listeners and starts backend Watch', async () => {
    const callback = vi.fn()
    watchPodLogs(podRequest, callback)
    await flushMicrotasks()

    expect(mockWatchPodLogs).toHaveBeenCalledTimes(1)
    const channel = channelFor('scout:podlogs:')
    expect(eventHandlers[channel]).toHaveLength(1)
    expect(eventHandlers[`${channel}:error`]).toHaveLength(1)

    // Backend call carries subscriptionId + clientSessionId.
    const callArg = mockWatchPodLogs.mock.calls[0][0]
    expect(callArg.subscriptionId).toMatch(/^[0-9a-f-]{36}$/)
    expect(callArg.clientSessionId).toMatch(/^[0-9a-f-]{36}$/)
  })

  test('two concurrent watchPodLogs receive events independently', async () => {
    const cb1 = vi.fn()
    const cb2 = vi.fn()
    watchPodLogs(podRequest, cb1)
    await flushMicrotasks()
    const channel1 = channelFor('scout:podlogs:')
    watchPodLogs({ ...podRequest, podName: 'other-pod' }, cb2)
    await flushMicrotasks()

    // Find the OTHER channel (registered after channel1).
    const channels = Object.keys(eventHandlers).filter(
      k => k.startsWith('scout:podlogs:') && !k.endsWith(':error'),
    )
    const channel2 = channels.find(c => c !== channel1)
    expect(channel2).toBeDefined()
    expect(channel1).not.toBe(channel2)  // distinct subIds → distinct channels

    emitEvent(channel1, { entry: { message: 'A' } })
    expect(cb1).toHaveBeenCalledWith({ message: 'A' })
    expect(cb2).not.toHaveBeenCalled()

    emitEvent(channel2!, { entry: { message: 'B' } })
    expect(cb2).toHaveBeenCalledWith({ message: 'B' })
  })

  test('routes events to callback via per-sub channel (no key filter)', async () => {
    const callback = vi.fn()
    watchPodLogs(podRequest, callback)
    await flushMicrotasks()
    const channel = channelFor('scout:podlogs:')

    emitEvent(channel, { entry: { message: 'hello', timestamp: '2026-01-01T00:00:00Z' } })
    expect(callback).toHaveBeenCalledTimes(1)
    expect(callback).toHaveBeenCalledWith({ message: 'hello', timestamp: '2026-01-01T00:00:00Z' })
  })

  test('unsubscribe cancels listeners AND calls StopWatchPodLogs(subId)', async () => {
    const callback = vi.fn()
    const unsubscribe = watchPodLogs(podRequest, callback)
    await flushMicrotasks()
    const channel = channelFor('scout:podlogs:')
    const subId = channel.replace('scout:podlogs:', '')

    expect(eventHandlers[channel]).toHaveLength(1)
    unsubscribe()
    await flushMicrotasks() // listeners go one microtask later (wails-listeners.ts)

    expect(eventHandlers[channel]).toHaveLength(0)
    expect(mockStopWatchPodLogs).toHaveBeenCalledWith(subId)
  })

  // The cluster measures the range on its own clock; this computer's may differ.
  test('the time range is passed on in seconds, no time of this computer', async () => {
    watchPodLogs({ ...podRequest, sinceSeconds: 300 }, vi.fn())
    await flushMicrotasks()

    expect(mockWatchPodLogs.mock.calls[0][0]).toMatchObject({ sinceSeconds: 300, sinceTime: '' })
  })

  test('explicit sinceTime wins over sinceSeconds on retry', async () => {
    watchPodLogs({ ...podRequest, sinceSeconds: 300, sinceTime: '2026-09-28T18:00:00.000Z', timeoutSeconds: 7 }, vi.fn())
    await flushMicrotasks()
    expect(mockWatchPodLogs.mock.calls[0][0]).toMatchObject({
      sinceTime: '2026-09-28T18:00:00.000Z', sinceSeconds: 0, timeoutSeconds: 7,
    })
  })

  test('reports terminal backend end once and releases listeners', async () => {
    const callback = vi.fn()
    const onEnd = vi.fn()
    watchPodLogs(podRequest, callback, onEnd)
    await flushMicrotasks()
    const channel = channelFor('scout:podlogs:')
    emitEvent(`${channel}:error`, { error: 'EOF', closed: true })
    emitEvent(`${channel}:error`, { error: 'late' })
    emitEvent(channel, { entry: { message: 'late' } })
    expect(onEnd).toHaveBeenCalledOnce()
    expect(onEnd).toHaveBeenCalledWith('closed')
    expect(callback).not.toHaveBeenCalled()
    await flushMicrotasks() // listeners go one microtask later (wails-listeners.ts)
    expect(eventHandlers[channel]).toHaveLength(0)
    expect(eventHandlers[`${channel}:error`]).toHaveLength(0)
  })

  test('explicit unsubscribe does not report a stream end', async () => {
    const onEnd = vi.fn()
    const unsubscribe = watchPodLogs(podRequest, vi.fn(), onEnd)
    await flushMicrotasks()
    const channel = channelFor('scout:podlogs:')
    unsubscribe()
    emitEvent(`${channel}:error`, { error: 'cancelled' })
    expect(onEnd).not.toHaveBeenCalled()
  })

  test('classifies a terminal backend permission error before reporting end', async () => {
    const callback = vi.fn()
    const onEnd = vi.fn()
    watchPodLogs(podRequest, callback, onEnd)
    await flushMicrotasks()
    const channel = channelFor('scout:podlogs:')
    emitEvent(`${channel}:error`, { error: 'forbidden', code: 'PermissionDenied', closed: false })
    expect(callback).toHaveBeenCalledWith(expect.objectContaining({
      eventType: 'ERROR', errorCode: 'PERMISSION_DENIED', transportError: true,
    }))
    expect(onEnd).toHaveBeenCalledWith('error')
  })

  test('a request refused as invalid says so in words', async () => {
    const callback = vi.fn()
    watchPodLogs(podRequest, callback)
    await flushMicrotasks()
    emitEvent(`${channelFor('scout:podlogs:')}:error`, {
      error: 'rpc error: code = InvalidArgument desc = namespace is required', code: 'InvalidArgument', closed: false,
    })
    expect(callback).toHaveBeenCalledWith(expect.objectContaining({
      errorCode: 'INVALID_REQUEST', errorMessage: 'The logs cannot be requested: namespace is required.',
    }))
  })

  // A cluster that rejected its credentials stops the panel, with what to do.
  test('classifies a rejected cluster credential', async () => {
    const callback = vi.fn()
    watchPodLogs(podRequest, callback)
    await flushMicrotasks()
    emitEvent(`${channelFor('scout:podlogs:')}:error`, {
      error: 'rpc error: code = FailedPrecondition desc = failed to start pod log stream: '
        + `${CLUSTER_CREDENTIALS_REJECTED}: Unauthorized`,
      code: 'FailedPrecondition', closed: false,
    })
    expect(callback).toHaveBeenCalledWith(expect.objectContaining({
      errorCode: 'AUTHENTICATION_FAILED', errorMessage: DESKTOP_CREDENTIALS_REJECTED_MESSAGE,
    }))
  })

  // A cluster not ready yet answers the same code and stays a retried error.
  test('leaves a cluster not ready yet unclassified', async () => {
    const callback = vi.fn()
    watchPodLogs(podRequest, callback)
    await flushMicrotasks()
    const error = 'rpc error: code = FailedPrecondition desc = cluster "prod" is not ready'
    emitEvent(`${channelFor('scout:podlogs:')}:error`, { error, code: 'FailedPrecondition' })
    expect(callback).toHaveBeenCalledWith(expect.objectContaining({ errorCode: undefined, errorMessage: error }))
  })

  test('uses empty containerName when not specified', async () => {
    const callback = vi.fn()
    watchPodLogs({ clusterId: 'c1', namespace: 'ns', podName: 'pod' }, callback)
    await flushMicrotasks()

    const callArg = mockWatchPodLogs.mock.calls[0][0]
    expect(callArg.containerName).toBe('')
  })

  // Parity — pod lane forwards includePrevious.
  test('forwards includePrevious to the WatchPodLogs binding', async () => {
    const callback = vi.fn()
    watchPodLogs({ ...podRequest, includePrevious: true }, callback)
    await flushMicrotasks()

    expect(mockWatchPodLogs).toHaveBeenCalledWith(
      expect.objectContaining({ includePrevious: true }),
    )
  })
})

// ============================================================
// watchControllerLogs
// ============================================================

describe('watchControllerLogs', () => {
  const ctrlRequest = {
    clusterId: 'c1',
    namespace: 'default',
    controllerType: 'Deployment',
    controllerName: 'nginx-deploy',
  }

  test('registers per-sub event listeners and starts backend Watch', async () => {
    const callback = vi.fn()
    watchControllerLogs(ctrlRequest, callback)
    await flushMicrotasks()

    expect(mockWatchControllerLogs).toHaveBeenCalledTimes(1)
    const channel = channelFor('scout:controllerlogs:')
    expect(eventHandlers[channel]).toHaveLength(1)
    expect(eventHandlers[`${channel}:error`]).toHaveLength(1)

    const callArg = mockWatchControllerLogs.mock.calls[0][0]
    expect(callArg.subscriptionId).toMatch(/^[0-9a-f-]{36}$/)
    expect(callArg.clientSessionId).toMatch(/^[0-9a-f-]{36}$/)
  })

  test('routes events to callback via per-sub channel', async () => {
    const callback = vi.fn()
    watchControllerLogs(ctrlRequest, callback)
    await flushMicrotasks()
    const channel = channelFor('scout:controllerlogs:')

    emitEvent(channel, { entry: { message: 'controller log line' } })
    expect(callback).toHaveBeenCalledTimes(1)
    expect(callback).toHaveBeenCalledWith({ message: 'controller log line' })
  })

  test('unsubscribe calls StopWatchControllerLogs(subId)', async () => {
    const callback = vi.fn()
    const unsubscribe = watchControllerLogs(ctrlRequest, callback)
    await flushMicrotasks()
    const channel = channelFor('scout:controllerlogs:')
    const subId = channel.replace('scout:controllerlogs:', '')

    unsubscribe()
    await flushMicrotasks() // listeners go one microtask later (wails-listeners.ts)

    expect(eventHandlers[channel]).toHaveLength(0)
    expect(mockStopWatchControllerLogs).toHaveBeenCalledWith(subId)
  })

  test('passes default values for optional request fields', async () => {
    const callback = vi.fn()
    watchControllerLogs(ctrlRequest, callback)
    await flushMicrotasks()

    const callArg = mockWatchControllerLogs.mock.calls[0][0]
    expect(callArg.follow).toBe(true)
    expect(callArg.timestamps).toBe(false)
    expect(callArg.podNameFilter).toBe('')
    expect(callArg.containerFilter).toBe('')
    expect(callArg.includeTerminated).toBe(false)
  })

  test('passes explicit sinceTime and reports terminal end once', async () => {
    const onEnd = vi.fn()
    watchControllerLogs({ ...ctrlRequest, sinceSeconds: 300, sinceTime: '2026-09-28T18:00:00.000Z', timeoutSeconds: 7 }, vi.fn(), onEnd)
    await flushMicrotasks()
    expect(mockWatchControllerLogs.mock.calls[0][0].sinceTime).toBe('2026-09-28T18:00:00.000Z')
    expect(mockWatchControllerLogs.mock.calls[0][0].timeoutSeconds).toBe(7)
    const channel = channelFor('scout:controllerlogs:')
    emitEvent(`${channel}:error`, { error: 'EOF', closed: true })
    emitEvent(`${channel}:error`, { error: 'late' })
    expect(onEnd).toHaveBeenCalledOnce()
    expect(onEnd).toHaveBeenCalledWith('closed')
    await flushMicrotasks() // listeners go one microtask later (wails-listeners.ts)
    expect(eventHandlers[channel]).toHaveLength(0)
  })

  // Parity — controller lane forwards includePrevious.
  test('forwards includePrevious to the WatchControllerLogs binding', async () => {
    const callback = vi.fn()
    watchControllerLogs({ ...ctrlRequest, includePrevious: true }, callback)
    await flushMicrotasks()

    expect(mockWatchControllerLogs).toHaveBeenCalledWith(
      expect.objectContaining({ includePrevious: true }),
    )
  })
})

// ============================================================
// watchNamespaceEvents
// ============================================================

describe('watchNamespaceEvents', () => {
  const nsRequest = {
    clusterId: 'c1',
    namespace: 'default',
  }

  test('registers per-sub event listeners and starts backend Watch', async () => {
    const callback = vi.fn()
    watchNamespaceEvents(nsRequest, callback)
    await flushMicrotasks()

    expect(mockWatchNamespaceEvents).toHaveBeenCalledTimes(1)
    const channel = channelFor('scout:namespace-events:')
    expect(eventHandlers[channel]).toHaveLength(1)
    expect(eventHandlers[`${channel}:error`]).toHaveLength(1)

    // Backend call carries subscriptionId + clientSessionId.
    const callArg = mockWatchNamespaceEvents.mock.calls[0][0]
    expect(callArg.subscriptionId).toMatch(/^[0-9a-f-]{36}$/)
    expect(callArg.clientSessionId).toMatch(/^[0-9a-f-]{36}$/)
  })

  test('routes events to callback via per-sub channel', async () => {
    const callback = vi.fn()
    watchNamespaceEvents(nsRequest, callback)
    await flushMicrotasks()
    const channel = channelFor('scout:namespace-events:')

    emitEvent(channel, {
      entry: { type: 'Warning', reason: 'FailedScheduling', message: 'insufficient cpu', count: 1 },
    })
    expect(callback).toHaveBeenCalledTimes(1)
    expect(callback).toHaveBeenCalledWith(
      expect.objectContaining({ reason: 'FailedScheduling' })
    )
  })

  test('calls onStreamEnd when error event arrives on per-sub error channel', async () => {
    const callback = vi.fn()
    const onStreamEnd = vi.fn()
    watchNamespaceEvents(nsRequest, callback, onStreamEnd)
    await flushMicrotasks()
    const channel = channelFor('scout:namespace-events:')

    emitEvent(`${channel}:error`, { error: 'connection lost' })
    expect(onStreamEnd).toHaveBeenCalledWith('error')
  })

  test('unsubscribe cancels listeners AND calls StopWatchNamespaceEvents(subId)', async () => {
    const callback = vi.fn()
    const unsubscribe = watchNamespaceEvents(nsRequest, callback)
    await flushMicrotasks()
    const channel = channelFor('scout:namespace-events:')
    const subId = channel.replace('scout:namespace-events:', '')

    unsubscribe()
    await flushMicrotasks() // listeners go one microtask later (wails-listeners.ts)

    expect(eventHandlers[channel]).toHaveLength(0)
    expect(eventHandlers[`${channel}:error`]).toHaveLength(0)
    expect(mockStopWatchNamespaceEvents).toHaveBeenCalledWith(subId)
  })

  test('calls onStreamEnd on backend startup failure', async () => {
    mockWatchNamespaceEvents.mockRejectedValueOnce(new Error('startup fail'))

    const callback = vi.fn()
    const onStreamEnd = vi.fn()
    watchNamespaceEvents(nsRequest, callback, onStreamEnd)
    await flushMicrotasks()

    expect(onStreamEnd).toHaveBeenCalledWith('error')
  })
})

// ============================================================
// watchResourceEvents
// ============================================================

describe('watchResourceEvents', () => {
  const resRequest = {
    clusterId: 'c1',
    namespace: 'default',
    resourceType: 'Pod',
    resourceName: 'nginx-abc',
  }

  test('registers per-sub event listeners and starts backend Watch', async () => {
    const callback = vi.fn()
    watchResourceEvents(resRequest, callback)
    await flushMicrotasks()

    expect(mockWatchResourceEvents).toHaveBeenCalledTimes(1)
    const channel = channelFor('scout:resource-events:')
    expect(eventHandlers[channel]).toHaveLength(1)
    expect(eventHandlers[`${channel}:error`]).toHaveLength(1)

    const callArg = mockWatchResourceEvents.mock.calls[0][0]
    expect(callArg.subscriptionId).toMatch(/^[0-9a-f-]{36}$/)
    expect(callArg.clientSessionId).toMatch(/^[0-9a-f-]{36}$/)
  })

  test('maps resourceType to kind and resourceName to name in backend call', async () => {
    const callback = vi.fn()
    watchResourceEvents(resRequest, callback)
    await flushMicrotasks()

    const callArg = mockWatchResourceEvents.mock.calls[0][0]
    expect(callArg.kind).toBe('Pod')
    expect(callArg.name).toBe('nginx-abc')
    expect(callArg.clusterId).toBe('c1')
    expect(callArg.namespace).toBe('default')
  })

  test('routes events to callback via per-sub channel', async () => {
    const callback = vi.fn()
    watchResourceEvents(resRequest, callback)
    await flushMicrotasks()
    const channel = channelFor('scout:resource-events:')

    emitEvent(channel, {
      entry: { type: 'Normal', reason: 'Scheduled', message: 'assigned to node', count: 1 },
    })
    expect(callback).toHaveBeenCalledTimes(1)
  })

  test('calls onStreamEnd when error event arrives on per-sub error channel', async () => {
    const callback = vi.fn()
    const onStreamEnd = vi.fn()
    watchResourceEvents(resRequest, callback, onStreamEnd)
    await flushMicrotasks()
    const channel = channelFor('scout:resource-events:')

    emitEvent(`${channel}:error`, { error: 'stream interrupted' })
    expect(onStreamEnd).toHaveBeenCalledWith('error')
  })

  test('unsubscribe cancels listeners AND calls StopWatchResourceEvents(subId)', async () => {
    const callback = vi.fn()
    const unsubscribe = watchResourceEvents(resRequest, callback)
    await flushMicrotasks()
    const channel = channelFor('scout:resource-events:')
    const subId = channel.replace('scout:resource-events:', '')

    unsubscribe()
    await flushMicrotasks() // listeners go one microtask later (wails-listeners.ts)

    expect(eventHandlers[channel]).toHaveLength(0)
    expect(eventHandlers[`${channel}:error`]).toHaveLength(0)
    expect(mockStopWatchResourceEvents).toHaveBeenCalledWith(subId)
  })

  test('calls onStreamEnd on backend startup failure', async () => {
    mockWatchResourceEvents.mockRejectedValueOnce(new Error('startup fail'))

    const callback = vi.fn()
    const onStreamEnd = vi.fn()
    watchResourceEvents(resRequest, callback, onStreamEnd)
    await flushMicrotasks()

    expect(onStreamEnd).toHaveBeenCalledWith('error')
  })
})

// ============================================================
// watchExecOutput — sessionId-scoped (shared "scout:exec:output|error" channel
// with sessionId payload filter). Backend WatchExecOutput now routes through
// the subscription registry under subId "exec:" + sessionId, but
// the JS-side channel naming and unsubscribe contract did not change — only
// the backend's internal bookkeeping. These tests pin the JS contract.
// ============================================================

describe('watchExecOutput', () => {
  const sessionId = 'exec-session-abc'

  test('registers event listeners and starts backend Watch', async () => {
    const callback = vi.fn()
    watchExecOutput(sessionId, callback)
    await flushMicrotasks()

    expect(mockWatchExecOutput).toHaveBeenCalledWith(sessionId)
    expect(eventHandlers['scout:exec:output']).toHaveLength(1)
    expect(eventHandlers['scout:exec:error']).toHaveLength(1)
  })

  test('routes output to callback by matching sessionId', async () => {
    const callback = vi.fn()
    watchExecOutput(sessionId, callback)
    await flushMicrotasks()

    emitEvent('scout:exec:output', {
      sessionId,
      output: { stdout: [72, 101, 108, 108, 111] },
    })
    expect(callback).toHaveBeenCalledTimes(1)
    // stdout should be converted to Uint8Array
    const receivedOutput = callback.mock.calls[0][0]
    expect(receivedOutput.stdout).toBeInstanceOf(Uint8Array)
    expect(Array.from(receivedOutput.stdout)).toEqual([72, 101, 108, 108, 111])
  })

  test('ignores output for different sessionId', async () => {
    const callback = vi.fn()
    watchExecOutput(sessionId, callback)
    await flushMicrotasks()

    emitEvent('scout:exec:output', {
      sessionId: 'other-session',
      output: { stdout: [65] },
    })
    expect(callback).not.toHaveBeenCalled()
  })

  test('converts error events into ExecOutput with errorCode', async () => {
    const callback = vi.fn()
    watchExecOutput(sessionId, callback)
    await flushMicrotasks()

    emitEvent('scout:exec:error', {
      sessionId,
      error: 'connection reset',
    })
    expect(callback).toHaveBeenCalledTimes(1)
    expect(callback).toHaveBeenCalledWith({
      error: {
        errorCode: 'STREAM_INTERRUPTED',
        message: 'connection reset',
        recoverable: false,
      },
    })
  })

  test('ignores error events for different sessionId', async () => {
    const callback = vi.fn()
    watchExecOutput(sessionId, callback)
    await flushMicrotasks()

    emitEvent('scout:exec:error', {
      sessionId: 'other-session',
      error: 'should not arrive',
    })
    expect(callback).not.toHaveBeenCalled()
  })

  test('unsubscribe cancels event listeners (exec keeps its shared-channel semantics)', async () => {
    // exec uses a shared event channel scoped by sessionId; the backend keeps
    // it in the subscription registry, but adapter-side cleanup only removes
    // the JS listeners.
    const callback = vi.fn()
    const unsubscribe = watchExecOutput(sessionId, callback)
    await flushMicrotasks()

    unsubscribe()
    await flushMicrotasks() // listeners go one microtask later (wails-listeners.ts)

    expect(eventHandlers['scout:exec:output']).toHaveLength(0)
    expect(eventHandlers['scout:exec:error']).toHaveLength(0)
  })

  test('handles null stdout/stderr gracefully', async () => {
    const callback = vi.fn()
    watchExecOutput(sessionId, callback)
    await flushMicrotasks()

    emitEvent('scout:exec:output', {
      sessionId,
      output: { stdout: undefined, stderr: undefined, exitCode: 0 },
    })
    expect(callback).toHaveBeenCalledTimes(1)
    const received = callback.mock.calls[0][0]
    expect(received.stdout).toBeUndefined()
    expect(received.stderr).toBeUndefined()
  })
})

// ============================================================
// Per-subscription cleanup invariants
// ============================================================

describe('per-subscription cleanup', () => {
  test('unsubscribe calls Stop with the exact subId minted at register', async () => {
    const cb = vi.fn()
    const unsub = watchPodLogs(
      { clusterId: 'c1', namespace: 'ns', podName: 'p1' },
      cb,
    )
    await flushMicrotasks()

    const channel = channelFor('scout:podlogs:')
    const subId = channel.replace('scout:podlogs:', '')

    // Backend.WatchPodLogs received the same subId.
    expect(mockWatchPodLogs.mock.calls[0][0].subscriptionId).toBe(subId)

    unsub()
    // Stop targets exactly that subId — no name/namespace/container leak.
    expect(mockStopWatchPodLogs).toHaveBeenCalledWith(subId)
  })

  test('two interleaved watch+unsub pairs each cancel their own subId only', async () => {
    // Regression guard for the race where an old subscription's Stop cancelled
    // a new one: with subId-scoped Stop, two
    // overlapping subscribers must be able to come and go without invalidating
    // each other's streams.
    const cb1 = vi.fn()
    const cb2 = vi.fn()
    const unsub1 = watchPodLogs({ clusterId: 'c1', namespace: 'ns', podName: 'p1' }, cb1)
    await flushMicrotasks()
    const channel1 = channelFor('scout:podlogs:')
    const sub1 = channel1.replace('scout:podlogs:', '')

    const unsub2 = watchPodLogs({ clusterId: 'c1', namespace: 'ns', podName: 'p1' }, cb2)
    await flushMicrotasks()
    const allChannels = Object.keys(eventHandlers).filter(
      k => k.startsWith('scout:podlogs:') && !k.endsWith(':error'),
    )
    const channel2 = allChannels.find(c => c !== channel1)!
    const sub2 = channel2.replace('scout:podlogs:', '')

    expect(sub1).not.toBe(sub2)

    unsub1()
    // First unsub stops sub1; sub2 stays untouched.
    expect(mockStopWatchPodLogs).toHaveBeenCalledWith(sub1)
    expect(mockStopWatchPodLogs).not.toHaveBeenCalledWith(sub2)
    expect(eventHandlers[channel2]).toHaveLength(1)

    // Events on channel2 still flow to cb2.
    emitEvent(channel2, { entry: { message: 'still alive' } })
    expect(cb2).toHaveBeenCalledWith({ message: 'still alive' })

    unsub2()
    expect(mockStopWatchPodLogs).toHaveBeenCalledWith(sub2)
  })
})
