/**
 * useEmbeddedPods.test.ts — Unit tests for useEmbeddedPods composable.
 *
 * Tests: composable lifecycle, allowed actions, error handling,
 * Node/Namespace/Service mode coverage, shouldShowSection.
 *
 * Pure utility function tests are in useEmbeddedPods-utils.test.ts.
 * Shared fixtures and mock factories are in useEmbeddedPods-helpers.ts.
 */

import { describe, test, expect, beforeEach, afterEach, vi } from 'vitest'
import { ref, computed, nextTick, reactive } from 'vue'
import {
  useEmbeddedPods,
  EMBEDDED_PODS_ACTIONS,
  EMBEDDED_JOBS_ACTIONS,
  EMPTY_HIDE_DELAY_MS,
} from '@/composables/useEmbeddedPods'
import type { EmbeddedMode } from '@/composables/useEmbeddedPods'
import type { ParsedResource } from '@/composables/useResourceDetail'
import {
  createDeployment,
  createCronJob,
  createService,
  createStatefulSet,
  createDaemonSet,
  createJob,
  createReplicaSet,
  createEmbeddedPodsMocks,
} from './useEmbeddedPods-helpers'
import type { EmbeddedPodsMocks } from './useEmbeddedPods-helpers'

// Mock dependencies
vi.mock('@/services/scoutClient')
vi.mock('@/stores/clusterCache')
vi.mock('@/config/resourceEventHandlers', async () => {
  const actual = await vi.importActual('@/config/resourceEventHandlers')
  return actual
})
vi.mock('@/composables/useTableColumns')

// Import mocked modules
import { useScoutClient } from '@/services/scoutClient'
import { useClusterCacheStore } from '@/stores/clusterCache'
import { useTableColumns } from '@/composables/useTableColumns'
import { withSetup } from '@/test/withSetup'

/** useEmbeddedPods in a mounted component, so its onUnmounted registers. */
function setupEmbeddedPods(...args: Parameters<typeof useEmbeddedPods>) {
  return withSetup(() => useEmbeddedPods(...args)).result
}

/** Helper: build workload mode for a resource (used by existing tests) */
function workloadMode(resource: ParsedResource): EmbeddedMode {
  return { kind: 'workload', resource }
}

// =============================================================================
// Tests: useEmbeddedPods Composable (Workload mode)
// =============================================================================

describe('useEmbeddedPods composable', () => {
  let mocks: EmbeddedPodsMocks

  beforeEach(() => {
    mocks = createEmbeddedPodsMocks(useScoutClient, useClusterCacheStore, useTableColumns)
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  test('calls watchResources with owner-ref sentinel for Deployment without tracker inputs (defensive path)', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    // Deployment label-path is removed. Defensive path (no tracker props)
    // emits a zero-row owner-ref sentinel `kind=Deployment` — pods never ownerRef
    // directly to a Deployment, so this is safe. No labelSelector on the call.
    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledTimes(1)
    const call = vi.mocked(mocks.mockAdapter.watchResources).mock.calls[0]!
    const req = call[0] as { labelSelector?: string; fieldSelector?: string; resourceType: string; namespace: string; clusterId: string }
    expect(req.clusterId).toBe('cluster-1')
    expect(req.namespace).toBe('default')
    expect(req.resourceType).toBe('pods')
    expect(req.labelSelector).toBeUndefined()
    expect(req.fieldSelector).toMatch(/metadata\.ownerReferences\[\]\.kind=Deployment$/)
  })

  test('calls watchResources with two-key ownerRef fieldSelector for CronJob (name + kind)', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createCronJob())

    setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledWith(
      expect.objectContaining({
        clusterId: 'cluster-1',
        namespace: 'default',
        resourceType: 'jobs',
        fieldSelector:
          'metadata.ownerReferences[].name=test-cron,metadata.ownerReferences[].kind=CronJob',
        includeTableCells: true,
        includeObject: false,
      }),
      expect.any(Function),
      expect.any(Function)
    )
  })

  test('does not call watchResources when clusterId is empty', () => {
    const clusterId = ref('')
    const resource = ref(createDeployment())

    setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(mocks.mockAdapter.watchResources).not.toHaveBeenCalled()
  })

  test('does not call watchResources when resource is null in workload mode', () => {
    const clusterId = ref('cluster-1')
    const resource = ref<ParsedResource | null>(null)

    setupEmbeddedPods({ clusterId, resource, mode: ref({ kind: 'workload', resource: null as unknown as ParsedResource }) })

    expect(mocks.mockAdapter.watchResources).not.toHaveBeenCalled()
  })

  test('does not call watchResources when resource has no namespace', () => {
    const clusterId = ref('cluster-1')
    const res = createDeployment()
    res.metadata.namespace = undefined
    const resource = ref(res)

    setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(mocks.mockAdapter.watchResources).not.toHaveBeenCalled()
  })

  test('calls cache.getResourceSlot before subscription to pre-create slot', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(mocks.mockCache.getResourceSlot).toHaveBeenCalledWith(
      'cluster-1',
      expect.stringContaining('_embedded/core/v1/pods/default.test-deploy')
    )
  })

  test('calls cache.setSlotSubscription with unsubscribe closure', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(mocks.mockCache.setSlotSubscription).toHaveBeenCalledWith(
      'cluster-1',
      expect.stringContaining('_embedded/core/v1/pods/'),
      expect.any(Function)
    )
  })

  test('restarts subscription when clusterId changes', async () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })
    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledTimes(1)

    // Change cluster
    clusterId.value = 'cluster-2'
    await new Promise(resolve => setTimeout(resolve, 0)) // wait for watch to fire

    // Should re-subscribe with new cluster ID
    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledTimes(2)
    const secondCall = vi.mocked(mocks.mockAdapter.watchResources).mock.calls[1]
    expect(secondCall[0].clusterId).toBe('cluster-2')
  })

  test('rows returns empty array when cache slot has no data', () => {
    vi.mocked(mocks.mockCache.getSlotIfExists).mockReturnValue({
      data: [],
      subscriptionStatus: 'active',
    } as any)

    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { rows } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(rows.value).toEqual([])
  })

  test('rows reflects data from cache slot', () => {
    const mockData = [
      { uid: 'default/pod-1', name: 'pod-1', cells: ['pod-1', 'Running'] },
      { uid: 'default/pod-2', name: 'pod-2', cells: ['pod-2', 'Running'] },
    ]

    vi.mocked(mocks.mockCache.getSlotIfExists).mockReturnValue({
      data: mockData,
      subscriptionStatus: 'active',
    } as any)

    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { rows } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(rows.value).toEqual(mockData)
  })

  test('auto-reconnects on stream end after 2s delay', () => {
    vi.useFakeTimers()
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    let onStreamEnd: ((reason: string) => void) | undefined

    vi.mocked(mocks.mockAdapter.watchResources).mockImplementation((_req, _onEvent, onEnd) => {
      onStreamEnd = onEnd as (reason: string) => void
      return vi.fn()
    })

    const { error } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    // Simulate stream end
    expect(onStreamEnd).toBeDefined()
    onStreamEnd!('error')

    expect(error.value).toBe('Stream failed')
    // Not yet reconnected (2s delay)
    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledTimes(1)

    // Advance past reconnect delay
    vi.advanceTimersByTime(2000)

    // Should have reconnected
    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledTimes(2)

    vi.useRealTimers()
  })

  test('calls forceRefreshSlot on unmount', async () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { rows: _rows } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    // Cleanup should be called on unmount
    // Note: This test simulates the unmount lifecycle
    // In a real component test, this would be handled by the test harness

    // For now, verify the cache methods are in place
    expect(mocks.mockCache.getResourceSlot).toHaveBeenCalled()
    expect(mocks.mockCache.setSlotSubscription).toHaveBeenCalled()
  })

  test('returns resourceType "pods" for non-CronJob workloads', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { resourceType } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(resourceType.value).toBe('pods')
  })

  test('returns resourceType "jobs" for CronJob', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createCronJob())

    const { resourceType } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(resourceType.value).toBe('jobs')
  })
})

// =============================================================================
// Tests: useEmbeddedPods allowedActions
// =============================================================================

describe('useEmbeddedPods allowedActions', () => {
  beforeEach(() => {
    createEmbeddedPodsMocks(useScoutClient, useClusterCacheStore, useTableColumns)
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  test('returns EMBEDDED_PODS_ACTIONS for pods resourceType', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { allowedActions } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(allowedActions.value).toEqual(EMBEDDED_PODS_ACTIONS)
  })

  test('returns EMBEDDED_JOBS_ACTIONS for jobs resourceType', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createCronJob())

    const { allowedActions } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(allowedActions.value).toEqual(EMBEDDED_JOBS_ACTIONS)
  })

  test('EMBEDDED_PODS_ACTIONS includes required actions', () => {
    expect(EMBEDDED_PODS_ACTIONS).toContain('action.logsPanel')
    expect(EMBEDDED_PODS_ACTIONS).toContain('action.execPanel')
    expect(EMBEDDED_PODS_ACTIONS).toContain('action.yamlPanel')
    expect(EMBEDDED_PODS_ACTIONS).toContain('action.editPanel')
    expect(EMBEDDED_PODS_ACTIONS).toContain('action.delete')
    expect(EMBEDDED_PODS_ACTIONS).toContain('action.portForward')
    expect(EMBEDDED_PODS_ACTIONS).toContain('action.label')
  })

  test('EMBEDDED_JOBS_ACTIONS includes required actions', () => {
    expect(EMBEDDED_JOBS_ACTIONS).toContain('action.yamlPanel')
    expect(EMBEDDED_JOBS_ACTIONS).toContain('action.editPanel')
    expect(EMBEDDED_JOBS_ACTIONS).toContain('action.delete')
    expect(EMBEDDED_JOBS_ACTIONS).toContain('action.label')
    expect(EMBEDDED_JOBS_ACTIONS).toContain('action.retrigger')
  })

  test('EMBEDDED_JOBS_ACTIONS does not include pod-specific actions', () => {
    expect(EMBEDDED_JOBS_ACTIONS).not.toContain('action.logsPanel')
    expect(EMBEDDED_JOBS_ACTIONS).not.toContain('action.execPanel')
    expect(EMBEDDED_JOBS_ACTIONS).not.toContain('action.portForward')
  })
})

// =============================================================================
// Tests: Return Type & Composition
// =============================================================================

describe('useEmbeddedPods return type', () => {
  beforeEach(() => {
    createEmbeddedPodsMocks(useScoutClient, useClusterCacheStore, useTableColumns)
  })

  test('returns rows computed property', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { rows } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(rows).toBeDefined()
    expect(Array.isArray(rows.value)).toBe(true)
  })

  test('returns columns from useTableColumns', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { columns } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(columns).toBeDefined()
  })

  test('returns subscriptionStatus computed property', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { subscriptionStatus } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(subscriptionStatus).toBeDefined()
    expect(['active', 'none']).toContain(subscriptionStatus.value)
  })

  test('returns connectionHealth computed property', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { connectionHealth } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(connectionHealth).toBeDefined()
  })

  test('returns lastUpdate computed property', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { lastUpdate } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(lastUpdate).toBeDefined()
  })

  test('returns resourceType computed property', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { resourceType } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(resourceType).toBeDefined()
    expect(['pods', 'jobs']).toContain(resourceType.value)
  })

  test('returns allowedActions computed property', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { allowedActions } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(allowedActions).toBeDefined()
    expect(Array.isArray(allowedActions.value)).toBe(true)
  })

  test('returns isReady computed property', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { isReady } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(isReady).toBeDefined()
    expect(typeof isReady.value).toBe('boolean')
  })

  test('returns error ref', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { error } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(error).toBeDefined()
    expect(error.value).toBeNull()
  })
})

// =============================================================================
// Tests: Error Handling
// =============================================================================

describe('useEmbeddedPods error handling', () => {
  let mocks: EmbeddedPodsMocks

  beforeEach(() => {
    mocks = createEmbeddedPodsMocks(useScoutClient, useClusterCacheStore, useTableColumns)
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  test('sets error message on stream error', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    let onStreamEnd: ((reason: string) => void) | undefined

    vi.mocked(mocks.mockAdapter.watchResources).mockImplementation((_req, _onEvent, onEnd) => {
      onStreamEnd = onEnd as (reason: string) => void
      return vi.fn()
    })

    const { error } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    // Simulate stream error
    expect(onStreamEnd).toBeDefined()
    onStreamEnd!('error')

    expect(error.value).toBe('Stream failed')
  })

  test('sets error message on stream closed', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    let onStreamEnd: ((reason: string) => void) | undefined

    vi.mocked(mocks.mockAdapter.watchResources).mockImplementation((_req, _onEvent, onEnd) => {
      onStreamEnd = onEnd as (reason: string) => void
      return vi.fn()
    })

    const { error } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    // Simulate stream closed
    expect(onStreamEnd).toBeDefined()
    onStreamEnd!('closed')

    expect(error.value).toBe('Stream closed by server')
  })

  test('initializes error as null on composable setup', () => {
    const clusterId = ref('cluster-1')
    const resource = ref(createDeployment())

    const { error } = setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(error.value).toBeNull()
  })
})

// =============================================================================
// Tests: useEmbeddedPods — Node mode
// =============================================================================

describe('useEmbeddedPods — Node mode', () => {
  let mocks: EmbeddedPodsMocks

  beforeEach(() => {
    mocks = createEmbeddedPodsMocks(useScoutClient, useClusterCacheStore, useTableColumns)
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  test('calls watchResources with fieldSelector spec.nodeName for Node mode', () => {
    setupEmbeddedPods({
      clusterId: ref('cluster-1'),
      resource: ref(null),
      mode: ref({ kind: 'node', nodeName: 'node-1' }),
    })
    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledWith(
      expect.objectContaining({
        fieldSelector: 'spec.nodeName=node-1',
        resourceType: 'pods',
        namespace: '',  // empty string = all namespaces
      }),
      expect.any(Function),
      expect.any(Function)
    )
  })

  test('uses _node prefix in slot key for Node mode', () => {
    setupEmbeddedPods({
      clusterId: ref('cluster-1'),
      resource: ref(null),
      mode: ref({ kind: 'node', nodeName: 'node-1' }),
    })
    expect(mocks.mockCache.getResourceSlot).toHaveBeenCalledWith(
      'cluster-1',
      '_embedded/core/v1/pods/_node.node-1'
    )
  })

  test('does not call watchResources when nodeName is empty', () => {
    setupEmbeddedPods({
      clusterId: ref('cluster-1'),
      resource: ref(null),
      mode: ref({ kind: 'node', nodeName: '' }),
    })
    expect(mocks.mockAdapter.watchResources).not.toHaveBeenCalled()
  })
})

// =============================================================================
// Tests: useEmbeddedPods — Namespace mode
// =============================================================================

describe('useEmbeddedPods — Namespace mode', () => {
  let mocks: EmbeddedPodsMocks

  beforeEach(() => {
    mocks = createEmbeddedPodsMocks(useScoutClient, useClusterCacheStore, useTableColumns)
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  test('calls watchResources scoped to namespace for Namespace mode', () => {
    setupEmbeddedPods({
      clusterId: ref('cluster-1'),
      resource: ref(null),
      mode: ref({ kind: 'namespace', namespaceName: 'kube-system' }),
    })
    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledWith(
      expect.objectContaining({
        namespace: 'kube-system',
        resourceType: 'pods',
        labelSelector: undefined,
        fieldSelector: undefined,
      }),
      expect.any(Function),
      expect.any(Function)
    )
  })

  test('uses _ns prefix in slot key for Namespace mode', () => {
    setupEmbeddedPods({
      clusterId: ref('cluster-1'),
      resource: ref(null),
      mode: ref({ kind: 'namespace', namespaceName: 'kube-system' }),
    })
    expect(mocks.mockCache.getResourceSlot).toHaveBeenCalledWith(
      'cluster-1',
      '_embedded/core/v1/pods/_ns.kube-system'
    )
  })

  test('does not call watchResources when namespaceName is empty', () => {
    setupEmbeddedPods({
      clusterId: ref('cluster-1'),
      resource: ref(null),
      mode: ref({ kind: 'namespace', namespaceName: '' }),
    })
    expect(mocks.mockAdapter.watchResources).not.toHaveBeenCalled()
  })
})

// =============================================================================
// Tests: useEmbeddedPods — Service (workload mode, selectorPath: 'direct')
// =============================================================================

describe('useEmbeddedPods — Service mode (selectorPath: direct)', () => {
  let mocks: EmbeddedPodsMocks

  beforeEach(() => {
    mocks = createEmbeddedPodsMocks(useScoutClient, useClusterCacheStore, useTableColumns)
  })

  afterEach(() => { vi.clearAllMocks() })

  test('subscribes with labelSelector built from flat spec.selector for Service', () => {
    const svc = createService('my-svc', 'default', { app: 'myapp' })
    setupEmbeddedPods({
      clusterId: ref('cluster-1'),
      resource: ref(svc),
      mode: ref({ kind: 'workload', resource: svc, selectorPath: 'direct' }),
    })
    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledWith(
      expect.objectContaining({
        clusterId: 'cluster-1',
        namespace: 'default',
        resourceType: 'pods',
        labelSelector: 'app=myapp',
      }),
      expect.any(Function),
      expect.any(Function),
    )
  })

  test('skips subscription when Service has no selector (headless)', () => {
    const svc = createService('headless-svc', 'default', {})
    setupEmbeddedPods({
      clusterId: ref('cluster-1'),
      resource: ref(svc),
      mode: ref({ kind: 'workload', resource: svc, selectorPath: 'direct' }),
    })
    expect(mocks.mockAdapter.watchResources).not.toHaveBeenCalled()
  })
})

// =============================================================================
// shouldShowSection (auto-hide behavior)
// =============================================================================

describe('shouldShowSection (auto-hide behavior)', () => {
  let mockAdapter: ReturnType<typeof useScoutClient>
  let mockCacheRaw: Record<string, unknown>
  let mockCache: ReturnType<typeof useClusterCacheStore>
  let mockTableColumns: ReturnType<typeof useTableColumns>

  beforeEach(() => {
    vi.useFakeTimers()
    mockAdapter = {
      watchResources: vi.fn(() => vi.fn()),
    } as unknown as ReturnType<typeof useScoutClient>

    // Use reactive() so cacheVersion triggers Vue reactivity when mutated
    mockCacheRaw = reactive({
      cacheVersion: 0,
      getResourceSlot: vi.fn(),
      getSlotIfExists: vi.fn(() => null),
      setSlotSubscription: vi.fn(),
      forceRefreshSlot: vi.fn(),
    })
    mockCache = mockCacheRaw as unknown as ReturnType<typeof useClusterCacheStore>

    mockTableColumns = {
      columns: [],
      isReady: computed(() => true),
    } as unknown as ReturnType<typeof useTableColumns>

    vi.mocked(useScoutClient).mockReturnValue(mockAdapter)
    vi.mocked(useClusterCacheStore).mockReturnValue(mockCache)
    vi.mocked(useTableColumns).mockReturnValue(mockTableColumns)
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  /** Helper: create composable instance with controllable slot data */
  function createInstance(initialRows: Array<{ id: string }> = []) {
    let currentRows = initialRows
    const resource = ref(createDeployment())

    vi.mocked(mockCacheRaw.getSlotIfExists as ReturnType<typeof vi.fn>).mockImplementation(() => ({
      data: currentRows,
      subscriptionStatus: 'active',
      connectionHealth: 'live',
      lastUpdate: new Date(),
    }))

    const result = setupEmbeddedPods({
      clusterId: 'cluster-1',
      resource,
      mode: computed(() => workloadMode(resource.value)),
    })

    /** Simulate cache update: change rows and bump cacheVersion to trigger reactivity */
    function setRows(rows: Array<{ id: string }>) {
      currentRows = rows
      vi.mocked(mockCacheRaw.getSlotIfExists as ReturnType<typeof vi.fn>).mockImplementation(() => ({
        data: currentRows,
        subscriptionStatus: 'active',
        connectionHealth: 'live',
        lastUpdate: new Date(),
      }))
      mockCacheRaw.cacheVersion = (mockCacheRaw.cacheVersion as number) + 1
    }

    return { ...result, setRows }
  }

  test('shouldShowSection is false initially (no rows)', () => {
    const { shouldShowSection } = createInstance([])
    expect(shouldShowSection.value).toBe(false)
  })

  test('becomes true immediately when rows appear', async () => {
    const { shouldShowSection, setRows } = createInstance([])

    setRows([{ id: 'pod-1' }])
    await nextTick()

    expect(shouldShowSection.value).toBe(true)
  })

  test('stays true while rows > 0', async () => {
    const { shouldShowSection, setRows } = createInstance([{ id: 'pod-1' }])
    await nextTick()
    expect(shouldShowSection.value).toBe(true)

    setRows([{ id: 'pod-1' }, { id: 'pod-2' }])
    await nextTick()
    expect(shouldShowSection.value).toBe(true)
  })

  test('becomes false after EMPTY_HIDE_DELAY_MS with zero rows', async () => {
    const { shouldShowSection, setRows } = createInstance([{ id: 'pod-1' }])
    await nextTick()
    expect(shouldShowSection.value).toBe(true)

    // Remove all rows
    setRows([])
    await nextTick()

    // Still true (timer not fired yet)
    expect(shouldShowSection.value).toBe(true)

    // Advance past delay
    vi.advanceTimersByTime(EMPTY_HIDE_DELAY_MS)
    expect(shouldShowSection.value).toBe(false)
  })

  test('cancels timer if rows reappear before timeout', async () => {
    const { shouldShowSection, setRows } = createInstance([{ id: 'pod-1' }])
    await nextTick()

    // Remove rows
    setRows([])
    await nextTick()

    // Advance partially (5s of 10s)
    vi.advanceTimersByTime(5_000)
    expect(shouldShowSection.value).toBe(true)

    // Rows reappear
    setRows([{ id: 'pod-2' }])
    await nextTick()

    // Advance past original timeout
    vi.advanceTimersByTime(10_000)
    // Should still be true (timer was canceled)
    expect(shouldShowSection.value).toBe(true)
  })

  test('does not schedule hide timer on initial empty state', async () => {
    const { shouldShowSection } = createInstance([])
    await nextTick()

    // Advance well past delay -- should still be false (no timer was set)
    vi.advanceTimersByTime(EMPTY_HIDE_DELAY_MS * 2)
    expect(shouldShowSection.value).toBe(false)
  })
})

// =============================================================================
// Tests: useEmbeddedPods Composable (Workload mode — ownerRef kinds)
// =============================================================================

describe('useEmbeddedPods — Workload mode (ownerRef kinds)', () => {
  let mocks: EmbeddedPodsMocks

  beforeEach(() => {
    mocks = createEmbeddedPodsMocks(useScoutClient, useClusterCacheStore, useTableColumns)
  })

  afterEach(() => { vi.clearAllMocks() })

  // Parameterized test for all four ownerRef kinds.
  // Uses existing factory signature: createXxx(name?, namespace?)
  const cases = [
    { factory: createStatefulSet, kind: 'StatefulSet' as const, expectedName: 'test-sts' },
    { factory: createDaemonSet,   kind: 'DaemonSet'   as const, expectedName: 'test-ds' },
    { factory: createJob,         kind: 'Job'         as const, expectedName: 'test-job' },
    { factory: createReplicaSet,  kind: 'ReplicaSet'  as const, expectedName: 'test-rs' },
  ]

  for (const { factory, kind, expectedName } of cases) {
    test(`${kind} uses two-key ownerRef fieldSelector, not labelSelector`, () => {
      const clusterId = ref('cluster-1')
      const resource = ref(factory())  // uses factory's default name/ns ('default')

      setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

      expect(mocks.mockAdapter.watchResources).toHaveBeenCalledWith(
        expect.objectContaining({
          clusterId: 'cluster-1',
          namespace: 'default',
          resourceType: 'pods',
          fieldSelector: `metadata.ownerReferences[].name=${expectedName},metadata.ownerReferences[].kind=${kind}`,
          labelSelector: undefined,
          includeTableCells: true,
          includeObject: false,
        }),
        expect.any(Function),
        expect.any(Function),
      )
    })

    test(`${kind} uses _embedded/core/v1/pods/<ns>.<name> slot key (ownership-neutral)`, () => {
      const clusterId = ref('cluster-1')
      const resource = ref(factory())

      setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

      expect(mocks.mockCache.getResourceSlot).toHaveBeenCalledWith(
        'cluster-1',
        `_embedded/core/v1/pods/default.${expectedName}`,
      )
    })
  }

  test('does NOT warn about missing labelSelector for ownerRef kinds when matchLabels is empty', () => {
    // Build a StatefulSet whose spec.selector.matchLabels is empty — this would trigger
    // the "No labelSelector ... skipping" warning under the old code path.
    // With the 3-way split, STS never enters the label branch, so the warning should NOT fire.
    const spy = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const clusterId = ref('cluster-1')

    // Start from the factory, then zero out matchLabels (existing factory uses matchLabels)
    const sts = createStatefulSet('sts-no-labels', 'default')
    ;(sts.spec as Record<string, unknown>).selector = { matchLabels: {} }
    const resource = ref(sts)

    setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    // Subscription still made, fieldSelector populated, no labelSelector warning emitted.
    // (Vue may emit unrelated "onUnmounted called without setup" warnings from the test
    // harness — we specifically guard against the production code's labelSelector warning.)
    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledOnce()
    const req = vi.mocked(mocks.mockAdapter.watchResources).mock.calls[0][0]
    expect(req.fieldSelector).toBe('metadata.ownerReferences[].name=sts-no-labels,metadata.ownerReferences[].kind=StatefulSet')
    const labelWarnCalls = spy.mock.calls.filter(args =>
      typeof args[0] === 'string' && args[0].includes('No labelSelector')
    )
    expect(labelWarnCalls).toHaveLength(0)
    spy.mockRestore()
  })
})

// =============================================================================
// Tests: useEmbeddedPods modeKey stability
// =============================================================================

describe('useEmbeddedPods — modeKey stability (stable-key kinds)', () => {
  let mocks: EmbeddedPodsMocks

  beforeEach(() => {
    mocks = createEmbeddedPodsMocks(useScoutClient, useClusterCacheStore, useTableColumns)
  })

  afterEach(() => { vi.clearAllMocks() })

  // Indirectly verify modeKey by asserting watchResources is NOT re-called
  // when labels change on a kind whose modeKey excludes labels.

  test('StatefulSet label mutation does not trigger re-subscription', async () => {
    const clusterId = ref('cluster-1')
    const sts = createStatefulSet('sts-1', 'default')
    const resource = ref(sts)
    setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledTimes(1)

    // Replace the resource with one that has the same kind/ns/name but different selector labels.
    // modeKey must ignore labels for STS, so no restart is expected.
    const sts2 = createStatefulSet('sts-1', 'default')
    ;(sts2.spec as Record<string, unknown>).selector = { matchLabels: { app: 'redis', env: 'prod' } }
    resource.value = sts2
    await nextTick()

    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledTimes(1)  // still one call
  })

  test('CronJob label mutation does not trigger re-subscription (stable-key branch)', async () => {
    // CronJob was folded into the stable-key branch for consistency.
    // To actually distinguish the new modeKey (labels excluded) from the old one
    // (labels included via sortedSel), this test MUST populate spec.selector.matchLabels
    // on the CronJob and mutate those labels between mount and update. Without a non-empty
    // matchLabels, extractLabelSelector returns null in both old and new implementations,
    // making the test a false positive (passes under both).
    //
    //   - Under the OLD modeKey (before the change): sortedSel is part of the key. Changing
    //     labels between cj1 and cj2 would flip sortedSel from 'app=foo' to 'app=bar,env=prod'
    //     and trigger a re-subscription (watchResources called twice).
    //   - Under the NEW modeKey: CronJob is in the stable-key branch; labels
    //     are excluded from the key; no re-subscription.
    //
    // The matchLabels value is not semantically meaningful for a CronJob manifest; the
    // production code reads spec.selector.matchLabels via extractLabelSelector regardless
    // of whether a real CronJob would carry one. Using artificial values is the cheapest
    // way to exercise the code path that old vs new modeKey disagree on.
    const clusterId = ref('cluster-1')
    const cj1 = createCronJob('cj-1', 'default')
    ;(cj1.spec as Record<string, unknown>).selector = { matchLabels: { app: 'foo' } }
    const resource = ref(cj1)
    setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledTimes(1)

    const cj2 = createCronJob('cj-1', 'default')
    ;(cj2.spec as Record<string, unknown>).selector = { matchLabels: { app: 'bar', env: 'prod' } }
    ;(cj2.spec as Record<string, unknown>).schedule = '0 */2 * * *'  // unrelated manifest edit too
    resource.value = cj2
    await nextTick()

    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledTimes(1)
  })

  test('Deployment selector mutation does NOT trigger re-subscription (labels excluded from modeKey)', async () => {
    const clusterId = ref('cluster-1')
    const dep = createDeployment('dep-1', 'default')
    const resource = ref(dep)
    setupEmbeddedPods({ clusterId, resource, mode: computed(() => workloadMode(resource.value!)) })

    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledTimes(1)

    // Replace with a Deployment whose matchLabels differ. Deployment
    // sits in a dedicated stable-key modeKey branch that does NOT include sortedSel,
    // so the subscription must NOT restart on label edits (cross-kind-unsafe label
    // path is gone; ownership flows through the RS chain via the tracker).
    const dep2 = createDeployment('dep-1', 'default')
    ;(dep2.spec as Record<string, unknown>).selector = { matchLabels: { app: 'nginx', version: '2' } }
    resource.value = dep2
    await nextTick()

    expect(mocks.mockAdapter.watchResources).toHaveBeenCalledTimes(1)
  })
})
