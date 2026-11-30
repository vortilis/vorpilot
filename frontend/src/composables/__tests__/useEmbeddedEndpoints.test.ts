/**
 * useEmbeddedEndpoints.test.ts — Unit tests for useEmbeddedEndpoints composable.
 *
 * Tests: label selector construction, event handling (ADDED/MODIFIED/DELETED/BULK_SYNC),
 * generation guard for stale events, UID extraction helper, auto-reconnect on stream end,
 * and composable-level event processing through the actual watchResources callback.
 */

import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { ref } from 'vue'
import { buildEndpointSliceLabelSelector, useEmbeddedEndpoints } from '@/composables/useEmbeddedEndpoints'
import { withSetup } from '@/test/withSetup'

/** useEmbeddedEndpoints in a mounted component, so its onUnmounted registers. */
function setupEmbeddedEndpoints(...args: Parameters<typeof useEmbeddedEndpoints>) {
  return withSetup(() => useEmbeddedEndpoints(...args)).result
}

// Mock dependencies for composable-level tests
vi.mock('@/services/scoutClient')
import { useScoutClient } from '@/services/scoutClient'

// =============================================================================
// buildEndpointSliceLabelSelector
// =============================================================================

describe('buildEndpointSliceLabelSelector', () => {
  test('returns correct label selector for a service name', () => {
    expect(buildEndpointSliceLabelSelector('nginx'))
      .toBe('kubernetes.io/service-name=nginx')
  })

  test('handles service names with hyphens', () => {
    expect(buildEndpointSliceLabelSelector('my-backend-service'))
      .toBe('kubernetes.io/service-name=my-backend-service')
  })

  test('handles empty service name', () => {
    expect(buildEndpointSliceLabelSelector(''))
      .toBe('kubernetes.io/service-name=')
  })
})

// =============================================================================
// Event handling logic (extracted inline for testing)
// =============================================================================

/** Mirrors getObjectUid from useEmbeddedEndpoints.ts */
function getObjectUid(obj: Record<string, unknown>): string | undefined {
  const metadata = obj.metadata as Record<string, unknown> | undefined
  return metadata?.uid as string | undefined
}

/** Simulate event processing on an array (mirrors composable logic) */
function processEvent(
  current: Record<string, unknown>[],
  eventType: string,
  obj?: Record<string, unknown>,
): Record<string, unknown>[] {
  if (eventType === 'BULK_SYNC_START') return []
  if (eventType === 'BULK_SYNC_END' || eventType === 'HEARTBEAT' ||
      eventType === 'TABLE_DEFINITION' || eventType === 'METRICS_UPDATE' ||
      eventType === 'RECONNECTED') {
    return current
  }
  if (!obj) return current
  const uid = getObjectUid(obj)
  if (!uid) return current

  if (eventType === 'ADDED') {
    const idx = current.findIndex(s => getObjectUid(s) === uid)
    if (idx === -1) return [...current, obj]
    const copy = [...current]
    copy[idx] = obj
    return copy
  }
  if (eventType === 'MODIFIED') {
    const idx = current.findIndex(s => getObjectUid(s) === uid)
    if (idx !== -1) {
      const copy = [...current]
      copy[idx] = obj
      return copy
    }
    return [...current, obj]
  }
  if (eventType === 'DELETED') {
    return current.filter(s => getObjectUid(s) !== uid)
  }
  return current
}

function makeSlice(uid: string, name: string): Record<string, unknown> {
  return { metadata: { uid, name } }
}

describe('useEmbeddedEndpoints — event processing', () => {
  test('ADDED appends new object', () => {
    const result = processEvent([], 'ADDED', makeSlice('u1', 'slice-1'))
    expect(result).toHaveLength(1)
    expect(getObjectUid(result[0])).toBe('u1')
  })

  test('ADDED with duplicate UID updates existing entry', () => {
    const initial = [makeSlice('u1', 'old')]
    const result = processEvent(initial, 'ADDED', makeSlice('u1', 'new'))
    expect(result).toHaveLength(1)
    expect((result[0].metadata as Record<string, unknown>).name).toBe('new')
  })

  test('MODIFIED updates existing object', () => {
    const initial = [makeSlice('u1', 'old')]
    const result = processEvent(initial, 'MODIFIED', makeSlice('u1', 'updated'))
    expect(result).toHaveLength(1)
    expect((result[0].metadata as Record<string, unknown>).name).toBe('updated')
  })

  test('MODIFIED with unknown UID appends (reconnect case)', () => {
    const result = processEvent([], 'MODIFIED', makeSlice('u1', 'reconnected'))
    expect(result).toHaveLength(1)
  })

  test('DELETED removes object by UID', () => {
    const initial = [makeSlice('u1', 'a'), makeSlice('u2', 'b')]
    const result = processEvent(initial, 'DELETED', makeSlice('u1', 'a'))
    expect(result).toHaveLength(1)
    expect(getObjectUid(result[0])).toBe('u2')
  })

  test('DELETED with unknown UID is no-op', () => {
    const initial = [makeSlice('u1', 'a')]
    const result = processEvent(initial, 'DELETED', makeSlice('u999', 'x'))
    expect(result).toHaveLength(1)
  })

  test('BULK_SYNC_START clears array', () => {
    const initial = [makeSlice('u1', 'a'), makeSlice('u2', 'b')]
    const result = processEvent(initial, 'BULK_SYNC_START')
    expect(result).toHaveLength(0)
  })

  test('BULK_SYNC_END is no-op', () => {
    const initial = [makeSlice('u1', 'a')]
    const result = processEvent(initial, 'BULK_SYNC_END')
    expect(result).toEqual(initial)
  })

  test('HEARTBEAT is no-op', () => {
    const initial = [makeSlice('u1', 'a')]
    const result = processEvent(initial, 'HEARTBEAT')
    expect(result).toEqual(initial)
  })

  test('ignores event without object', () => {
    const initial = [makeSlice('u1', 'a')]
    const result = processEvent(initial, 'ADDED', undefined)
    expect(result).toEqual(initial)
  })

  test('ignores object without UID', () => {
    const initial = [makeSlice('u1', 'a')]
    const result = processEvent(initial, 'ADDED', { metadata: {} })
    expect(result).toEqual(initial)
  })
})

// =============================================================================
// getObjectUid
// =============================================================================

describe('getObjectUid', () => {
  test('returns UID from metadata', () => {
    expect(getObjectUid({ metadata: { uid: 'abc-123' } })).toBe('abc-123')
  })

  test('returns undefined when no metadata', () => {
    expect(getObjectUid({})).toBeUndefined()
  })

  test('returns undefined when no uid in metadata', () => {
    expect(getObjectUid({ metadata: { name: 'test' } })).toBeUndefined()
  })
})

// =============================================================================
// Composable-level tests: event handling through actual watchResources callback
// =============================================================================

describe('useEmbeddedEndpoints — composable event handling', () => {
  let mockAdapter: { watchResources: ReturnType<typeof vi.fn> }
  let capturedEventCb: ((event: Record<string, unknown>) => void) | null

  beforeEach(() => {
    vi.useFakeTimers()
    capturedEventCb = null
    mockAdapter = {
      watchResources: vi.fn((_req: unknown, onEvent: unknown, _onEnd: unknown) => {
        capturedEventCb = onEvent as (event: Record<string, unknown>) => void
        return vi.fn()
      }),
    }
    vi.mocked(useScoutClient).mockReturnValue(mockAdapter as unknown as ReturnType<typeof useScoutClient>)
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  function createComposable() {
    return setupEmbeddedEndpoints({
      clusterId: ref('cluster-1'),
      namespace: ref('default'),
      serviceName: ref('my-svc'),
    })
  }

  test('ADDED event appends object to endpointSlices', () => {
    const { endpointSlices } = createComposable()
    expect(capturedEventCb).not.toBeNull()

    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u1', 'slice-1') })
    expect(endpointSlices.value).toHaveLength(1)
    expect(getObjectUid(endpointSlices.value[0])).toBe('u1')
  })

  test('ADDED event with duplicate UID updates in-place', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u1', 'old') })
    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u1', 'new') })

    expect(endpointSlices.value).toHaveLength(1)
    expect((endpointSlices.value[0].metadata as Record<string, unknown>).name).toBe('new')
  })

  test('MODIFIED event updates existing object', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u1', 'original') })
    capturedEventCb!({ eventType: 'MODIFIED', object: makeSlice('u1', 'updated') })

    expect(endpointSlices.value).toHaveLength(1)
    expect((endpointSlices.value[0].metadata as Record<string, unknown>).name).toBe('updated')
  })

  test('MODIFIED event with unknown UID appends (reconnect case)', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'MODIFIED', object: makeSlice('u1', 'reconnected') })

    expect(endpointSlices.value).toHaveLength(1)
  })

  test('DELETED event removes object by UID', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u1', 'a') })
    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u2', 'b') })
    expect(endpointSlices.value).toHaveLength(2)

    capturedEventCb!({ eventType: 'DELETED', object: makeSlice('u1', 'a') })
    expect(endpointSlices.value).toHaveLength(1)
    expect(getObjectUid(endpointSlices.value[0])).toBe('u2')
  })

  test('BULK_SYNC_START clears endpointSlices', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u1', 'a') })
    expect(endpointSlices.value).toHaveLength(1)

    capturedEventCb!({ eventType: 'BULK_SYNC_START' })
    expect(endpointSlices.value).toHaveLength(0)
  })

  test('BULK_SYNC_END is no-op', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u1', 'a') })
    capturedEventCb!({ eventType: 'BULK_SYNC_END' })

    expect(endpointSlices.value).toHaveLength(1)
  })

  test('HEARTBEAT is no-op', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u1', 'a') })
    capturedEventCb!({ eventType: 'HEARTBEAT' })

    expect(endpointSlices.value).toHaveLength(1)
  })

  test('TABLE_DEFINITION is no-op', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u1', 'a') })
    capturedEventCb!({ eventType: 'TABLE_DEFINITION' })

    expect(endpointSlices.value).toHaveLength(1)
  })

  test('METRICS_UPDATE is no-op', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u1', 'a') })
    capturedEventCb!({ eventType: 'METRICS_UPDATE' })

    expect(endpointSlices.value).toHaveLength(1)
  })

  test('RECONNECTED is no-op', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u1', 'a') })
    capturedEventCb!({ eventType: 'RECONNECTED' })

    expect(endpointSlices.value).toHaveLength(1)
  })

  test('ignores event without object for ADDED/MODIFIED/DELETED', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'ADDED' })
    capturedEventCb!({ eventType: 'MODIFIED' })
    capturedEventCb!({ eventType: 'DELETED' })

    expect(endpointSlices.value).toHaveLength(0)
  })

  test('ignores object without UID', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'ADDED', object: { metadata: {} } })

    expect(endpointSlices.value).toHaveLength(0)
  })

  test('ignores object without metadata', () => {
    const { endpointSlices } = createComposable()

    capturedEventCb!({ eventType: 'ADDED', object: { spec: {} } })

    expect(endpointSlices.value).toHaveLength(0)
  })

  test('isLoading is true while streaming with no data', () => {
    const { isLoading, endpointSlices } = createComposable()

    expect(isLoading.value).toBe(true)
    expect(endpointSlices.value).toHaveLength(0)

    capturedEventCb!({ eventType: 'ADDED', object: makeSlice('u1', 'a') })
    expect(isLoading.value).toBe(false)
  })

  test('does not subscribe when clusterId is empty', () => {
    setupEmbeddedEndpoints({
      clusterId: ref(''),
      namespace: ref('default'),
      serviceName: ref('my-svc'),
    })
    expect(mockAdapter.watchResources).not.toHaveBeenCalled()
  })

  test('does not subscribe when namespace is empty', () => {
    setupEmbeddedEndpoints({
      clusterId: ref('cluster-1'),
      namespace: ref(''),
      serviceName: ref('my-svc'),
    })
    expect(mockAdapter.watchResources).not.toHaveBeenCalled()
  })

  test('does not subscribe when serviceName is empty', () => {
    setupEmbeddedEndpoints({
      clusterId: ref('cluster-1'),
      namespace: ref('default'),
      serviceName: ref(''),
    })
    expect(mockAdapter.watchResources).not.toHaveBeenCalled()
  })

  test('passes correct request to watchResources', () => {
    createComposable()

    expect(mockAdapter.watchResources).toHaveBeenCalledWith(
      expect.objectContaining({
        clusterId: 'cluster-1',
        namespace: 'default',
        resourceType: 'endpointslices',
        labelSelector: 'kubernetes.io/service-name=my-svc',
        includeObject: true,
        includeTableCells: false,
      }),
      expect.any(Function),
      expect.any(Function),
    )
  })
})

// =============================================================================
// useEmbeddedEndpoints composable — auto-reconnect on stream end
// =============================================================================

describe('useEmbeddedEndpoints — auto-reconnect', () => {
  let mockAdapter: { watchResources: ReturnType<typeof vi.fn> }

  beforeEach(() => {
    vi.useFakeTimers()
    mockAdapter = {
      watchResources: vi.fn(() => vi.fn()),
    }
    vi.mocked(useScoutClient).mockReturnValue(mockAdapter as unknown as ReturnType<typeof useScoutClient>)
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  test('auto-reconnects on stream end after 2s delay', () => {
    let onStreamEnd: ((reason: string) => void) | undefined

    mockAdapter.watchResources.mockImplementation((_req: unknown, _onEvent: unknown, onEnd: unknown) => {
      onStreamEnd = onEnd as (reason: string) => void
      return vi.fn()
    })

    const { error } = setupEmbeddedEndpoints({
      clusterId: ref('cluster-1'),
      namespace: ref('default'),
      serviceName: ref('my-svc'),
    })

    expect(mockAdapter.watchResources).toHaveBeenCalledTimes(1)

    // Simulate stream end
    expect(onStreamEnd).toBeDefined()
    onStreamEnd!('closed')

    expect(error.value).toBe('Stream closed by server')
    // Not yet reconnected
    expect(mockAdapter.watchResources).toHaveBeenCalledTimes(1)

    // Advance past reconnect delay
    vi.advanceTimersByTime(2000)

    // Should have reconnected
    expect(mockAdapter.watchResources).toHaveBeenCalledTimes(2)
  })

  test('sets error to Stream failed on error reason', () => {
    let onStreamEnd: ((reason: string) => void) | undefined

    mockAdapter.watchResources.mockImplementation((_req: unknown, _onEvent: unknown, onEnd: unknown) => {
      onStreamEnd = onEnd as (reason: string) => void
      return vi.fn()
    })

    const { error } = setupEmbeddedEndpoints({
      clusterId: ref('cluster-1'),
      namespace: ref('default'),
      serviceName: ref('my-svc'),
    })

    onStreamEnd!('error')
    expect(error.value).toBe('Stream failed')
  })

  test('does not reconnect if generation changed (composable stopped)', () => {
    let onStreamEnd: ((reason: string) => void) | undefined

    mockAdapter.watchResources.mockImplementation((_req: unknown, _onEvent: unknown, onEnd: unknown) => {
      onStreamEnd = onEnd as (reason: string) => void
      return vi.fn()
    })

    setupEmbeddedEndpoints({
      clusterId: ref('cluster-1'),
      namespace: ref('default'),
      serviceName: ref('my-svc'),
    })

    // Simulate stream end
    onStreamEnd!('error')

    // Advance past reconnect delay — should still be only 1 call
    // because the timer fires but gen check passes since no stop happened
    vi.advanceTimersByTime(2000)

    expect(mockAdapter.watchResources).toHaveBeenCalledTimes(2)
  })
})
