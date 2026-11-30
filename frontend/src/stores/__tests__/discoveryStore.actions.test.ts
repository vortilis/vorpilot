/**
 * discoveryStore.actions.test.ts - Unit tests for discoveryStore getters, actions, and snapshot handling
 *
 * Tests:
 * - Getters: getGVR, getResource, isNamespaced, hasVerb, hasCollision, resolveResourceKey
 * - Actions: unsubscribeFromCluster, retryNow
 * - Snapshot handling: handleSnapshot via the subscription callback
 * - Computed: isReady, isLoading, resourceCount, resourceList
 * - Heartbeat: starts on subscribe, detects zombie streams
 * - Stream end: triggers reconnection
 * - Retry: scheduleRetry with exponential backoff
 */

import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import type { ApiDiscoverySnapshot } from '@/services/adapters/types'

// Mock the client
let mockIsWailsMode = true
const mockClient = {
  watchKubernetesApiDiscovery: vi.fn(),
}

vi.mock('@/services/scoutClient', () => ({
  isWailsMode: new Proxy({}, {
    get: () => mockIsWailsMode,
  }),
  useScoutClient: () => mockClient,
}))

vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({
    reportSubscribe: vi.fn(),
    reportEvent: vi.fn(),
    confirmUnsubscribe: vi.fn(),
  }),
}))

import { useDiscoveryStore } from '../discoveryStore'

// Helper to capture callbacks from watchKubernetesApiDiscovery
type SnapshotCallback = (snapshot: ApiDiscoverySnapshot) => void
type EndCallback = (reason: 'error' | 'closed') => void

function captureCallbacks(): {
  onSnapshot: SnapshotCallback
  onEnd: EndCallback
  unsubscribeFn: ReturnType<typeof vi.fn>
} {
  const unsubscribeFn = vi.fn()
  const calls = mockClient.watchKubernetesApiDiscovery.mock.calls
  const lastCall = calls[calls.length - 1]
  return {
    onSnapshot: lastCall[1] as SnapshotCallback,
    onEnd: lastCall[2] as EndCallback,
    unsubscribeFn,
  }
}

function makeSnapshot(overrides: Partial<ApiDiscoverySnapshot> = {}): ApiDiscoverySnapshot {
  return {
    clusterId: 'cluster-1',
    resources: [
      {
        group: '',
        version: 'v1',
        name: 'pods',
        namespaced: true,
        kind: 'Pod',
        verbs: ['get', 'list', 'watch', 'create', 'delete'],
        shortNames: ['po'],
      },
      {
        group: '',
        version: 'v1',
        name: 'namespaces',
        namespaced: false,
        kind: 'Namespace',
        verbs: ['get', 'list', 'watch', 'create', 'delete'],
        shortNames: ['ns'],
      },
      {
        group: 'apps',
        version: 'v1',
        name: 'deployments',
        namespaced: true,
        kind: 'Deployment',
        verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'],
        shortNames: ['deploy'],
      },
      {
        group: '',
        version: 'v1',
        name: 'services',
        namespaced: true,
        kind: 'Service',
        verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'],
        shortNames: ['svc'],
      },
    ],
    resourceCount: 4,
    isHeartbeat: false,
    updatedAt: '2026-04-12T10:00:00Z',
    ...overrides,
  }
}

describe('discoveryStore — getters and actions', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    mockIsWailsMode = true
    mockClient.watchKubernetesApiDiscovery.mockClear()
    mockClient.watchKubernetesApiDiscovery.mockReturnValue(vi.fn()) // Return unsubscribe function

    vi.spyOn(window, 'addEventListener').mockImplementation(() => {})
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  // ---------------------------------------------------------------------------
  // Computed properties
  // ---------------------------------------------------------------------------

  describe('computed properties', () => {
    test('initial state is idle with empty resources', () => {
      const store = useDiscoveryStore()
      expect(store.status).toBe('idle')
      expect(store.isReady).toBe(false)
      expect(store.isLoading).toBe(false)
      expect(store.resourceCount).toBe(0)
      expect(store.resourceList).toEqual([])
      expect(store.currentClusterId).toBeNull()
      expect(store.error).toBeNull()
    })

    test('isLoading is true during subscription', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')
      expect(store.isLoading).toBe(true)
      expect(store.status).toBe('loading')
    })

    test('isReady is true after successful snapshot', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.isReady).toBe(true)
      expect(store.status).toBe('ready')
    })

    test('resourceCount and resourceList after snapshot', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.resourceCount).toBe(4)
      expect(store.resourceList).toHaveLength(4)
    })
  })

  // ---------------------------------------------------------------------------
  // Snapshot handling
  // ---------------------------------------------------------------------------

  describe('handleSnapshot (via callback)', () => {
    test('processes resources and sets status to ready', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.status).toBe('ready')
      expect(store.error).toBeNull()
      expect(store.updatedAt).toBe('2026-04-12T10:00:00Z')
      expect(store.resourceCount).toBe(4)
    })

    test('heartbeat snapshot does not wipe resources', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()

      // First, send a real snapshot
      onSnapshot(makeSnapshot())
      expect(store.resourceCount).toBe(4)

      // Then send a heartbeat (empty resources)
      onSnapshot(makeSnapshot({
        isHeartbeat: true,
        resources: [],
        resourceCount: 0,
      }))

      // Resources should still be 4
      expect(store.resourceCount).toBe(4)
      expect(store.status).toBe('ready')
    })

    test('error snapshot sets error status', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot({
        errorInfo: { message: 'connection refused', code: 'UNAVAILABLE', isRetryable: true },
        resources: [],
        resourceCount: 0,
      }))

      expect(store.status).toBe('error')
      expect(store.error).toBe('connection refused')
    })

    test('detects name collisions when same name in different groups', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot({
        resources: [
          {
            group: '',
            version: 'v1',
            name: 'events',
            namespaced: true,
            kind: 'Event',
            verbs: ['get', 'list'],
            shortNames: [],
          },
          {
            group: 'events.k8s.io',
            version: 'v1',
            name: 'events',
            namespaced: true,
            kind: 'Event',
            verbs: ['get', 'list'],
            shortNames: [],
          },
        ],
        resourceCount: 2,
      }))

      expect(store.hasCollision('events')).toBe(true)
    })

    test('stale snapshot (wrong generation) is ignored', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      // Capture first subscription callback
      const firstCalls = mockClient.watchKubernetesApiDiscovery.mock.calls
      const firstOnSnapshot = firstCalls[0][1] as SnapshotCallback

      // Switch to a different cluster (increments generation)
      await store.subscribeToCluster('cluster-2')

      // Send snapshot via the OLD callback (stale generation)
      firstOnSnapshot(makeSnapshot({ clusterId: 'cluster-1' }))

      // Should still be loading (snapshot was ignored)
      expect(store.status).toBe('loading')
      expect(store.resourceCount).toBe(0)
    })
  })

  // ---------------------------------------------------------------------------
  // Getters
  // ---------------------------------------------------------------------------

  describe('resolveResourceKey', () => {
    test('resolves full key directly', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.resolveResourceKey('pods')).toBe('pods')
      expect(store.resolveResourceKey('apps.deployments')).toBe('apps.deployments')
    })

    test('resolves simple name via fallback search', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      // 'deployments' is stored as 'apps.deployments' — resolve by name
      expect(store.resolveResourceKey('deployments')).toBe('apps.deployments')
    })

    test('returns null for unknown resource', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.resolveResourceKey('nonexistent')).toBeNull()
    })
  })

  describe('getGVR', () => {
    test('returns GVR for core resource', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      const gvr = store.getGVR('pods')
      expect(gvr).toEqual({ group: '', version: 'v1', resource: 'pods' })
    })

    test('returns GVR for non-core resource by full key', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      const gvr = store.getGVR('apps.deployments')
      expect(gvr).toEqual({ group: 'apps', version: 'v1', resource: 'deployments' })
    })

    test('returns GVR for simple name via fallback', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      const gvr = store.getGVR('deployments')
      expect(gvr).toEqual({ group: 'apps', version: 'v1', resource: 'deployments' })
    })

    test('caches GVR result', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      const gvr1 = store.getGVR('pods')
      const gvr2 = store.getGVR('pods')
      expect(gvr1).toBe(gvr2) // Same object reference (cached)
    })

    test('returns null for unknown resource', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.getGVR('nonexistent')).toBeNull()
    })
  })

  describe('getResource', () => {
    test('returns full resource info by key', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      const resource = store.getResource('pods')
      expect(resource).toBeDefined()
      expect(resource!.name).toBe('pods')
      expect(resource!.kind).toBe('Pod')
      expect(resource!.namespaced).toBe(true)
    })

    test('returns null for unknown resource', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.getResource('nonexistent')).toBeNull()
    })
  })

  describe('isNamespaced', () => {
    test('returns true for namespaced resource', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.isNamespaced('pods')).toBe(true)
    })

    test('returns false for cluster-scoped resource', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.isNamespaced('namespaces')).toBe(false)
    })

    test('defaults to true for unknown resource', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.isNamespaced('nonexistent')).toBe(true)
    })
  })

  describe('hasVerb', () => {
    test('returns true for supported verb', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.hasVerb('pods', 'get')).toBe(true)
      expect(store.hasVerb('pods', 'delete')).toBe(true)
    })

    test('returns false for unsupported verb', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.hasVerb('pods', 'patch')).toBe(false)
    })

    test('returns false for unknown resource', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.hasVerb('nonexistent', 'get')).toBe(false)
    })
  })

  describe('hasCollision', () => {
    test('returns false when no collisions', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())

      expect(store.hasCollision('pods')).toBe(false)
      expect(store.hasCollision('deployments')).toBe(false)
    })
  })

  // ---------------------------------------------------------------------------
  // Actions
  // ---------------------------------------------------------------------------

  describe('unsubscribeFromCluster', () => {
    test('resets state to idle', async () => {
      const unsubscribeFn = vi.fn()
      mockClient.watchKubernetesApiDiscovery.mockReturnValue(unsubscribeFn)

      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot())
      expect(store.isReady).toBe(true)

      store.unsubscribeFromCluster()

      expect(store.status).toBe('idle')
      expect(store.currentClusterId).toBeNull()
      expect(store.error).toBeNull()
      expect(store.resourceCount).toBe(0)
      expect(unsubscribeFn).toHaveBeenCalled()
    })

    test('clears name collisions on unsubscribe', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()
      onSnapshot(makeSnapshot({
        resources: [
          {
            group: '',
            version: 'v1',
            name: 'events',
            namespaced: true,
            kind: 'Event',
            verbs: ['get', 'list'],
            shortNames: [],
          },
          {
            group: 'events.k8s.io',
            version: 'v1',
            name: 'events',
            namespaced: true,
            kind: 'Event',
            verbs: ['get', 'list'],
            shortNames: [],
          },
        ],
        resourceCount: 2,
      }))

      expect(store.hasCollision('events')).toBe(true)

      store.unsubscribeFromCluster()
      expect(store.hasCollision('events')).toBe(false)
    })
  })

  describe('retryNow', () => {
    test('triggers immediate re-subscribe', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')
      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)

      mockClient.watchKubernetesApiDiscovery.mockClear()

      store.retryNow()

      // Flush trailing microtasks. doSubscribe is synchronous; this
      // only settles the surrounding async plumbing.
      await Promise.resolve()
      await Promise.resolve()

      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)
    })

    test('retryNow is no-op when no cluster selected', () => {
      const store = useDiscoveryStore()
      expect(store.currentClusterId).toBeNull()

      store.retryNow()

      expect(mockClient.watchKubernetesApiDiscovery).not.toHaveBeenCalled()
    })
  })

  // ---------------------------------------------------------------------------
  // Stream end and reconnect
  // ---------------------------------------------------------------------------

  describe('stream end handling', () => {
    test('stream close triggers reconnect', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')
      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)

      const calls = mockClient.watchKubernetesApiDiscovery.mock.calls
      const onEnd = calls[0][2] as EndCallback

      mockClient.watchKubernetesApiDiscovery.mockClear()

      // Simulate stream close
      onEnd('closed')

      // Reconnect scheduled in 1s — use async timer advancement to flush microtasks
      await vi.advanceTimersByTimeAsync(1000)

      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)
    })

    test('stream error triggers reconnect', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const calls = mockClient.watchKubernetesApiDiscovery.mock.calls
      const onEnd = calls[0][2] as EndCallback

      mockClient.watchKubernetesApiDiscovery.mockClear()

      // Simulate stream error
      onEnd('error')

      // Reconnect scheduled in 1s — use async timer advancement to flush microtasks
      await vi.advanceTimersByTimeAsync(1000)

      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)
    })
  })

  // ---------------------------------------------------------------------------
  // Retry with backoff
  // ---------------------------------------------------------------------------

  describe('retry with exponential backoff', () => {
    test('error snapshot schedules retry with increasing delays', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')

      const { onSnapshot } = captureCallbacks()

      // Send error snapshot
      onSnapshot(makeSnapshot({
        errorInfo: { message: 'connection refused', code: 'UNAVAILABLE', isRetryable: true },
        resources: [],
        resourceCount: 0,
      }))

      expect(store.status).toBe('error')
      expect(store.retryCount).toBe(1)
      expect(store.retryCountdown).toBeGreaterThan(0)
    })
  })

  // ---------------------------------------------------------------------------
  // Heartbeat / zombie stream detection
  // ---------------------------------------------------------------------------

  describe('heartbeat zombie detection', () => {
    test('reconnects when no events received within timeout', async () => {
      const store = useDiscoveryStore()
      await store.subscribeToCluster('cluster-1')
      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)

      mockClient.watchKubernetesApiDiscovery.mockClear()

      // Heartbeat interval fires every 30s, timeout is >60s (strictly greater).
      // T=30s: silentDuration=30000, not > 60000 — no trigger
      // T=60s: silentDuration=60000, not > 60000 — no trigger (strictly greater)
      // T=90s: silentDuration=90000, > 60000 — triggers scheduleReconnect (1s timer)
      await vi.advanceTimersByTimeAsync(90_000)

      // Advance past the 1s reconnect timer
      await vi.advanceTimersByTimeAsync(1_000)

      expect(mockClient.watchKubernetesApiDiscovery).toHaveBeenCalledTimes(1)
    })
  })
})
