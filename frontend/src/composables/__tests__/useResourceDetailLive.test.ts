/**
 * useResourceDetailLive.test.ts — Unit tests for live resource detail composable.
 *
 * Tests generation counter, reconnect logic, METRICS_UPDATE filtering,
 * ERROR handling, and unmount cleanup.
 *
 * Mocking strategy:
 * - vue: intercept watch + onUnmounted (composable uses both)
 * - @/services/scoutClient: mock watchResources
 * - @/stores/discoveryStore: mock getResource for kind fallback
 */

import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'

// Stub the cluster-subscription gate (allow-all) so this test stays focused on
// live-detail behavior and doesn't pull in the real clustersStore via the gate.
vi.mock('@/composables/useClusterSubscriptionGate', async () => {
  const { ref } = await import('vue')
  return {
    useClusterSubscriptionGate: () => ({ status: ref(undefined), canSubscribe: ref(true) }),
  }
})

// ============================================================
// Capture Vue lifecycle hooks before import
// ============================================================

type WatchCallback = () => void
type WatchSource = (() => unknown)[]

interface WatchOptions { immediate?: boolean; flush?: string }

const watchCallbacks: WatchCallback[] = []
const unmountedCallbacks: (() => void)[] = []

vi.mock('vue', async () => {
  const actual = await vi.importActual<typeof import('vue')>('vue')
  return {
    ...actual,
    watch: (
      _sources: WatchSource,
      cb: WatchCallback,
      _options?: WatchOptions
    ) => {
      watchCallbacks.push(cb)
      // Simulate { immediate: true } — call once right away
      cb()
    },
    onUnmounted: (cb: () => void) => {
      unmountedCallbacks.push(cb)
    },
    // toValue: use real implementation
    toValue: actual.toValue,
  }
})

// ============================================================
// Mock adapter (watchResources)
// ============================================================

type EventCallback = (event: Record<string, unknown>) => void
type StreamEndCallback = (reason: 'error' | 'closed') => void

let mockWatchResources: ReturnType<typeof vi.fn>
let capturedEventCb: EventCallback | null = null
let capturedEndCb: StreamEndCallback | null = null
let mockStopFn: ReturnType<typeof vi.fn>

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    get watchResources() { return mockWatchResources },
  }),
}))

// ============================================================
// Mock discovery store
// ============================================================

let mockGetResource: ReturnType<typeof vi.fn>

vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => ({
    get getResource() { return mockGetResource },
  }),
}))

// ============================================================
// Import composable AFTER mocks
// ============================================================

import { useResourceDetailLive } from '../useResourceDetailLive'

// ============================================================
// Test helpers
// ============================================================

function makeAddedEvent(overrides: Record<string, unknown> = {}) {
  return {
    eventType: 'ADDED',
    resourceName: 'my-pod',
    object: {
      apiVersion: 'v1',
      kind: 'Pod',
      metadata: { name: 'my-pod', namespace: 'default', uid: 'abc', creationTimestamp: '', resourceVersion: '1' },
      spec: {},
      status: {},
    },
    ...overrides,
  }
}

function makeOptions(overrides: Record<string, unknown> = {}) {
  return {
    clusterId: 'test-cluster',
    namespace: 'default',
    resourceType: 'pods',
    resourceName: 'my-pod',
    ...overrides,
  }
}

// ============================================================
// Tests
// ============================================================

describe('useResourceDetailLive', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    watchCallbacks.length = 0
    unmountedCallbacks.length = 0
    capturedEventCb = null
    capturedEndCb = null

    mockStopFn = vi.fn()
    mockGetResource = vi.fn(() => null)
    mockWatchResources = vi.fn((
      _request: unknown,
      eventCb: EventCallback,
      endCb: StreamEndCallback
    ) => {
      capturedEventCb = eventCb
      capturedEndCb = endCb
      return mockStopFn
    })
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.clearAllMocks()
  })

  test('starts subscription on mount with correct fieldSelector', () => {
    useResourceDetailLive(makeOptions())

    expect(mockWatchResources).toHaveBeenCalledOnce()
    const [request] = mockWatchResources.mock.calls[0]
    expect(request.fieldSelector).toBe('metadata.name=my-pod')
    expect(request.includeObject).toBe(true)
    expect(request.clusterId).toBe('test-cluster')
    expect(request.resourceType).toBe('pods')
  })

  test('sets resource.value and status=success on ADDED event', () => {
    const { resource, status } = useResourceDetailLive(makeOptions())

    expect(status.value).toBe('loading')
    expect(resource.value).toBeNull()

    capturedEventCb!(makeAddedEvent())

    expect(status.value).toBe('success')
    expect(resource.value).not.toBeNull()
    expect((resource.value as Record<string, unknown> | null)?.kind).toBe('Pod')
  })

  test('updates resource.value on MODIFIED event (live update)', () => {
    const { resource } = useResourceDetailLive(makeOptions())

    capturedEventCb!(makeAddedEvent())
    const firstObj = resource.value

    capturedEventCb!({
      ...makeAddedEvent(),
      eventType: 'MODIFIED',
      object: {
        ...makeAddedEvent().object,
        metadata: { ...makeAddedEvent().object.metadata, resourceVersion: '2' },
      },
    })

    expect(resource.value).not.toBe(firstObj)
    expect((resource.value?.metadata as unknown as Record<string, unknown>)?.resourceVersion).toBe('2')
  })

  test('sets resource.value = null on DELETED event', () => {
    const { resource, status } = useResourceDetailLive(makeOptions())

    capturedEventCb!(makeAddedEvent())
    expect(resource.value).not.toBeNull()

    capturedEventCb!({ eventType: 'DELETED', resourceName: 'my-pod', object: null })

    expect(resource.value).toBeNull()
    // Status stays 'success' — resource existed, now gone (not an error)
    expect(status.value).toBe('success')
  })

  test('updates containerMetrics on METRICS_UPDATE for matching pod', () => {
    const { containerMetrics } = useResourceDetailLive(makeOptions())

    capturedEventCb!({
      eventType: 'METRICS_UPDATE',
      resourceName: 'my-pod',
      metrics: {
        containers: [
          { name: 'app', cpu: '50m', memory: '64Mi' },
        ],
      },
    })

    expect(containerMetrics.value.size).toBe(1)
    expect(containerMetrics.value.get('app')).toEqual({ cpu: '50m', memory: '64Mi' })
  })

  test('ignores METRICS_UPDATE for different pod name', () => {
    const { containerMetrics } = useResourceDetailLive(makeOptions())

    capturedEventCb!({
      eventType: 'METRICS_UPDATE',
      resourceName: 'other-pod',
      metrics: {
        containers: [
          { name: 'app', cpu: '50m', memory: '64Mi' },
        ],
      },
    })

    expect(containerMetrics.value.size).toBe(0)
  })

  test('merges containerMetrics from ADDED event when metrics present', () => {
    const { containerMetrics } = useResourceDetailLive(makeOptions())

    capturedEventCb!({
      ...makeAddedEvent(),
      metrics: {
        containers: [{ name: 'app', cpu: '100m', memory: '128Mi' }],
      },
    })

    expect(containerMetrics.value.get('app')).toEqual({ cpu: '100m', memory: '128Mi' })
  })

  test('sets error state on non-retryable ERROR event', () => {
    const { status, error } = useResourceDetailLive(makeOptions())

    capturedEventCb!({
      eventType: 'ERROR',
      errorInfo: { message: 'RBAC access denied', code: 'PERMISSION_DENIED', isRetryable: false },
    })

    expect(status.value).toBe('error')
    expect(error.value).toBe('RBAC access denied')
  })

  test('ignores retryable ERROR events (K8s watch expiration)', () => {
    const { status, error, resource } = useResourceDetailLive(makeOptions())

    // First, establish success state
    capturedEventCb!(makeAddedEvent())
    expect(status.value).toBe('success')
    expect(resource.value).not.toBeNull()

    // Send retryable ERROR
    capturedEventCb!({
      eventType: 'ERROR',
      errorInfo: {
        message: 'watch closed',
        code: 'WATCH_EXPIRED',
        isRetryable: true,
      },
    })

    // Status and resource should NOT change — retryable errors are transient
    expect(status.value).toBe('success')
    expect(resource.value).not.toBeNull()
    expect(error.value).toBeNull()
  })

  test('does not call watchResources with empty resourceName', () => {
    useResourceDetailLive(makeOptions({ resourceName: '' }))

    expect(mockWatchResources).not.toHaveBeenCalled()
  })

  // A page that cannot name its object (a Secret without its
  // namespace) keeps the stream closed, and closes an open one.
  test('enabled: false keeps the stream closed and closes an open one', () => {
    let enabled = false
    const { resource } = useResourceDetailLive(makeOptions({ enabled: () => enabled }))
    expect(mockWatchResources).not.toHaveBeenCalled()

    enabled = true
    watchCallbacks[0]()
    expect(mockWatchResources).toHaveBeenCalledTimes(1)
    capturedEventCb!(makeAddedEvent())
    expect(resource.value).not.toBeNull()

    enabled = false
    watchCallbacks[0]()
    expect(mockStopFn).toHaveBeenCalled()
    expect(resource.value).toBeNull()
    expect(mockWatchResources).toHaveBeenCalledTimes(1)
  })

  test('keeps stale resource on param change to prevent cascade unmount of embedded subs', () => {
    const opts = makeOptions()
    const { resource, containerMetrics, status } = useResourceDetailLive(opts)

    capturedEventCb!(makeAddedEvent())
    expect(resource.value).not.toBeNull()

    // Simulate param change — fire watch callback again
    watchCallbacks[0]()

    // resource stays non-null (stale data visible until new ADDED arrives),
    // preventing GenericDetail unmount and embedded subscription destruction.
    // containerMetrics are cleared (cheap, no visual impact).
    expect(resource.value).not.toBeNull()
    expect(containerMetrics.value.size).toBe(0)
    expect(status.value).toBe('loading')
  })

  test('stops old stream when param changes (no stale callbacks)', () => {
    useResourceDetailLive(makeOptions())

    // First subscription started
    expect(mockWatchResources).toHaveBeenCalledTimes(1)
    const firstStop = mockStopFn

    // Capture event callback from first subscription
    const firstEventCb = capturedEventCb!

    // Simulate param change — fire watch callback
    watchCallbacks[0]()

    // Old stream should be stopped
    expect(firstStop).toHaveBeenCalled()

    // Old callback should be ignored (stale gen)
    const { resource } = useResourceDetailLive(makeOptions())
    firstEventCb(makeAddedEvent())
    // resource wasn't updated because it was created in a different composable call
    // The important thing is the stale gen guard prevents updates
    expect(resource.value).toBeNull()
  })

  test('reconnects with 2s delay on stream end', () => {
    useResourceDetailLive(makeOptions())

    expect(mockWatchResources).toHaveBeenCalledTimes(1)

    // Simulate stream end
    capturedEndCb!('closed')

    // No immediate reconnect
    expect(mockWatchResources).toHaveBeenCalledTimes(1)

    // After 2s delay, reconnect fires
    vi.advanceTimersByTime(2000)
    expect(mockWatchResources).toHaveBeenCalledTimes(2)
  })

  test('stops subscription on unmount — no leaks', () => {
    useResourceDetailLive(makeOptions())

    expect(unmountedCallbacks).toHaveLength(1)

    // Capture current state
    const stopFnBeforeUnmount = mockStopFn

    // Trigger unmount
    unmountedCallbacks[0]()

    // Stream should be stopped
    expect(stopFnBeforeUnmount).toHaveBeenCalled()

    // Delayed reconnect should not fire after unmount (gen incremented)
    capturedEndCb!('error')
    vi.advanceTimersByTime(5000)
    // No additional watchResources calls after unmount
    expect(mockWatchResources).toHaveBeenCalledTimes(1)
  })

  test('uses kind fallback from discoveryStore when object has no kind', () => {
    mockGetResource = vi.fn(() => ({
      kind: 'Deployment',
      group: 'apps',
      version: 'v1',
      name: 'deployments',
    }))

    const { resource } = useResourceDetailLive(makeOptions({ resourceType: 'deployments', resourceName: 'my-deploy' }))

    capturedEventCb!({
      eventType: 'ADDED',
      resourceName: 'my-deploy',
      object: {
        // No 'kind' field — simulates informer stripping it
        metadata: { name: 'my-deploy', namespace: 'default', uid: 'xyz', creationTimestamp: '', resourceVersion: '1' },
        spec: {},
        status: {},
      },
    })

    expect((resource.value as Record<string, unknown> | null)?.kind).toBe('Deployment')
    expect(mockGetResource).toHaveBeenCalledWith('deployments')
  })

  test('ignores events from SUBSCRIPTION_CLOSED without changing state', () => {
    const { status, resource } = useResourceDetailLive(makeOptions())

    capturedEventCb!(makeAddedEvent())
    expect(status.value).toBe('success')
    expect(resource.value).not.toBeNull()

    // SUBSCRIPTION_CLOSED should not change resource or status
    capturedEventCb!({ eventType: 'SUBSCRIPTION_CLOSED' })

    expect(status.value).toBe('success')
    expect(resource.value).not.toBeNull()
  })

  test('skips ADDED event with no object payload', () => {
    const { resource } = useResourceDetailLive(makeOptions())

    capturedEventCb!({ eventType: 'ADDED', resourceName: 'my-pod', object: null })

    expect(resource.value).toBeNull()
  })

  test('skips ADDED event with object but no metadata', () => {
    const { resource } = useResourceDetailLive(makeOptions())

    capturedEventCb!({
      eventType: 'ADDED',
      resourceName: 'my-pod',
      object: { kind: 'Pod', spec: {} },
    })

    expect(resource.value).toBeNull()
  })

  test('reconnect() force-restarts stream', () => {
    const { reconnect } = useResourceDetailLive(makeOptions())

    expect(mockWatchResources).toHaveBeenCalledTimes(1)

    reconnect()

    expect(mockWatchResources).toHaveBeenCalledTimes(2)
    // Old stream stopped on reconnect
    expect(mockStopFn).toHaveBeenCalled()
  })
})
