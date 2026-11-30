/**
 * useNodeMetrics.test.ts — Unit tests for the per-node enricher-metrics composable.
 *
 * Subscription lifecycle: correct request, metrics update/guard, resourceName filter,
 * cross-node reset (no staleness), reconnect, ERROR handling, unmount cleanup (no leak).
 * (Cell formatting moved to nodeCapacityRows.ts — see nodeCapacityRows.test.ts.)
 *
 * Mocking mirrors useResourceDetailLive.test.ts: intercept vue watch/onUnmounted,
 * mock the adapter's watchResources, stub the subscription gate + lifecycle.
 */

import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'

// Allow-all subscription gate (keep the test focused on this composable).
vi.mock('@/composables/useClusterSubscriptionGate', async () => {
  const { ref } = await import('vue')
  return { useClusterSubscriptionGate: () => ({ status: ref(undefined), canSubscribe: ref(true) }) }
})

// Subscription lifecycle — onClockSkew returns a teardown fn.
const skewTeardown = vi.fn()
vi.mock('@/composables/useSubscriptionLifecycle', () => ({
  useSubscriptionLifecycle: () => ({ onClockSkew: vi.fn(() => skewTeardown) }),
}))

// ---- capture vue lifecycle hooks ----
type WatchCallback = () => void
const watchCallbacks: WatchCallback[] = []
const unmountedCallbacks: (() => void)[] = []

vi.mock('vue', async () => {
  const actual = await vi.importActual<typeof import('vue')>('vue')
  return {
    ...actual,
    watch: (_sources: unknown, cb: WatchCallback) => {
      watchCallbacks.push(cb)
      cb() // simulate { immediate: true }
    },
    onUnmounted: (cb: () => void) => { unmountedCallbacks.push(cb) },
    toValue: actual.toValue,
  }
})

// ---- mock adapter.watchResources ----
type EventCallback = (event: Record<string, unknown>) => void
type StreamEndCallback = (reason: 'error' | 'closed') => void

let mockWatchResources: ReturnType<typeof vi.fn>
let capturedEventCb: EventCallback | null = null
let capturedEndCb: StreamEndCallback | null = null
let mockStopFn: ReturnType<typeof vi.fn>

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ get watchResources() { return mockWatchResources } }),
}))

import { useNodeMetrics } from '../useNodeMetrics'

function metricsEvent(metrics: Record<string, unknown> | undefined, overrides: Record<string, unknown> = {}) {
  return { eventType: 'ADDED', resourceName: 'node-a', structuredData: metrics ? { metrics } : {}, ...overrides }
}

// ============================================================
// Subscription lifecycle
// ============================================================

describe('useNodeMetrics', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    watchCallbacks.length = 0
    unmountedCallbacks.length = 0
    capturedEventCb = null
    capturedEndCb = null
    mockStopFn = vi.fn()
    mockWatchResources = vi.fn((_req: unknown, ev: EventCallback, end: StreamEndCallback) => {
      capturedEventCb = ev
      capturedEndCb = end
      return mockStopFn
    })
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.clearAllMocks()
  })

  test('subscribes with node fieldSelector, table-cells, no object', () => {
    useNodeMetrics(() => 'c1', () => 'node-a')
    expect(mockWatchResources).toHaveBeenCalledOnce()
    const [req] = mockWatchResources.mock.calls[0]
    expect(req.resourceType).toBe('nodes')
    expect(req.namespace).toBe('')
    expect(req.fieldSelector).toBe('metadata.name=node-a')
    expect(req.includeObject).toBe(false)
    expect(req.includeTableCells).toBe(true)
  })

  test('does not subscribe with empty nodeName', () => {
    useNodeMetrics(() => 'c1', () => '')
    expect(mockWatchResources).not.toHaveBeenCalled()
  })

  test('sets metrics on ADDED/MODIFIED with structuredData.metrics', () => {
    const { metrics } = useNodeMetrics(() => 'c1', () => 'node-a')
    expect(metrics.value).toBeNull()
    capturedEventCb!(metricsEvent({ cpu_requests: '2500m', cpu_allocatable: '80' }))
    expect(metrics.value).toEqual({ cpu_requests: '2500m', cpu_allocatable: '80' })
  })

  test('metrics-less event does not clobber within the same node (generation)', () => {
    const { metrics } = useNodeMetrics(() => 'c1', () => 'node-a')
    capturedEventCb!(metricsEvent({ cpu_requests: '2500m' }))
    capturedEventCb!(metricsEvent(undefined, { eventType: 'MODIFIED' })) // no metrics
    expect(metrics.value).toEqual({ cpu_requests: '2500m' })
  })

  test('ignores events for a different node (BULK_SYNC cross-node)', () => {
    const { metrics } = useNodeMetrics(() => 'c1', () => 'node-a')
    capturedEventCb!(metricsEvent({ cpu_requests: '9' }, { resourceName: 'node-b' }))
    expect(metrics.value).toBeNull()
  })

  test('DELETED clears metrics', () => {
    const { metrics } = useNodeMetrics(() => 'c1', () => 'node-a')
    capturedEventCb!(metricsEvent({ cpu_requests: '2500m' }))
    capturedEventCb!({ eventType: 'DELETED', resourceName: 'node-a' })
    expect(metrics.value).toBeNull()
  })

  test('node change resets metrics (no cross-node staleness)', () => {
    const { metrics } = useNodeMetrics(() => 'c1', () => 'node-a')
    capturedEventCb!(metricsEvent({ cpu_requests: '2500m' }))
    expect(metrics.value).not.toBeNull()
    // Simulate navigation A→B: re-fire the watch callback → start() resets metrics
    watchCallbacks[0]()
    expect(metrics.value).toBeNull()
  })

  test('retryable ERROR is ignored; non-retryable stops reconnect', () => {
    const { metrics } = useNodeMetrics(() => 'c1', () => 'node-a')
    capturedEventCb!(metricsEvent({ cpu_requests: '2500m' }))

    // retryable → keep metrics, no state change
    capturedEventCb!({ eventType: 'ERROR', errorInfo: { message: 'expired', isRetryable: true } })
    expect(metrics.value).toEqual({ cpu_requests: '2500m' })

    // non-retryable → fatal: subsequent stream end must NOT reconnect
    capturedEventCb!({ eventType: 'ERROR', errorInfo: { message: 'RBAC', isRetryable: false } })
    mockWatchResources.mockClear()
    capturedEndCb!('error')
    vi.advanceTimersByTime(5000)
    expect(mockWatchResources).not.toHaveBeenCalled()
  })

  // A user who may not list nodes sees why the metrics are missing
  test('a PERMISSION_DENIED refusal sets accessDenied; a restart clears it', () => {
    const { accessDenied } = useNodeMetrics(() => 'c1', () => 'node-a')
    capturedEventCb!({ eventType: 'ERROR', errorInfo: { code: 'AUTHENTICATION_FAILED', message: 'x', isRetryable: false } })
    expect(accessDenied.value).toBe(false)
    capturedEventCb!({ eventType: 'ERROR', errorInfo: { code: 'PERMISSION_DENIED', message: 'nodes is forbidden', isRetryable: false } })
    expect(accessDenied.value).toBe(true)
    watchCallbacks[0]() // navigation / gate → start()
    expect(accessDenied.value).toBe(false)
  })

  test('reconnects 2s after stream end (non-fatal)', () => {
    useNodeMetrics(() => 'c1', () => 'node-a')
    mockWatchResources.mockClear()
    capturedEndCb!('closed')
    expect(mockWatchResources).not.toHaveBeenCalled()
    vi.advanceTimersByTime(2000)
    expect(mockWatchResources).toHaveBeenCalledOnce()
  })

  test('unmount stops the active stream and tears down the skew listener (no leak)', () => {
    useNodeMetrics(() => 'c1', () => 'node-a')
    unmountedCallbacks.forEach(cb => cb())
    expect(mockStopFn).toHaveBeenCalled()
    expect(skewTeardown).toHaveBeenCalled()
  })

  test('unmount cancels a pending reconnect (no orphan resubscribe)', () => {
    useNodeMetrics(() => 'c1', () => 'node-a')
    capturedEndCb!('closed') // schedules a 2s reconnect
    unmountedCallbacks.forEach(cb => cb())
    mockWatchResources.mockClear()
    vi.advanceTimersByTime(5000)
    expect(mockWatchResources).not.toHaveBeenCalled()
  })
})
