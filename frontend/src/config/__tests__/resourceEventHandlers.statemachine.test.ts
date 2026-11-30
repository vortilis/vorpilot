/**
 * resourceEventHandlers.statemachine.test.ts — Unit tests for connection health
 * state transitions in handleGenericCellsEvent.
 *
 * Tests cover STATE_UPDATE, SUBSCRIPTION_CLOSED, RECONNECTED event handling,
 * RECONNECTED recovery, ERROR retryable transitions, ERROR non-retryable
 * transitions, terminal state guards, and idempotency.
 *
 * @see config/resourceEventHandlers.ts
 */

import { describe, test, expect, vi, beforeEach } from 'vitest'
import { handleGenericCellsEvent } from '../resourceEventHandlers'
import { useClusterCacheStore } from '@/stores/clusterCache'
import type { ResourceEvent } from '@/services/adapters/types'
import type { ResourceSlot } from '@/stores/clusterCache-types'

// =============================================================================
// Mock Setup
// =============================================================================

let mockSlot: ResourceSlot | undefined
let mockCacheVersion = 0

vi.mock('@/stores/clusterCache', () => ({
  useClusterCacheStore: () => ({
    getSlotIfExists: vi.fn(() => mockSlot),
    bumpCacheVersion: vi.fn(() => { mockCacheVersion++ }),
    setSlotTableDefinition: vi.fn(),
    startBulkSync: vi.fn(),
    markSlotSyncCompleted: vi.fn(),
    addBulkSyncItem: vi.fn(),
    removeBulkSyncItem: vi.fn(),
    updateSlotData: vi.fn(),
    forceRefreshSlot: vi.fn(),
  }),
}))

vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({
    reportEvent: vi.fn(),
  }),
}))

/** Create a minimal slot for testing */
function makeSlot(overrides?: Partial<ResourceSlot>): ResourceSlot {
  return {
    data: [],
    lastUpdate: null,
    syncCompleted: true,
    isBulkSyncing: false,
    bulkSyncProgress: null,
    bulkSyncBuffer: null,
    tableDefinition: null,
    unsubscribe: null,
    subscriptionStatus: 'active',
    subscriptionClosedAt: null,
    cleanupTimer: null,
    versionDebounceTimer: null,
    versionMaxWaitTimer: null,
    lastHeartbeatAt: new Date(),
    connectionHealth: 'live',
    lastError: null,
    reconnectingSince: null,
    scope: null,
    lastAccessedAt: new Date(),
    ...overrides,
  }
}

/** Create a minimal event for testing */
function makeEvent(overrides?: Partial<ResourceEvent>): ResourceEvent {
  return {
    clusterId: 'cluster-1',
    eventType: 'HEARTBEAT',
    resourceType: 'pods',
    ...overrides,
  }
}

const CLUSTER_ID = 'cluster-1'
const SLOT_KEY = 'core/v1/pods/ns:*'

beforeEach(() => {
  mockSlot = makeSlot()
  mockCacheVersion = 0
})

// =============================================================================
// STATE_UPDATE Tests
// =============================================================================

describe('STATE_UPDATE', () => {
  test('SUBSCRIPTION_DISCONNECTED → sets reconnecting + reconnectingSince + lastError', () => {
    const event = makeEvent({
      eventType: 'STATE_UPDATE',
      subscriptionStatus: 'SUBSCRIPTION_DISCONNECTED',
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    expect(mockSlot!.connectionHealth).toBe('reconnecting')
    expect(mockSlot!.reconnectingSince).toBeInstanceOf(Date)
    expect(mockSlot!.lastError).toEqual({
      code: 'INFORMER_DISCONNECTED',
      message: 'Informer lost connection to Kubernetes API server',
      isRetryable: true,
    })
    expect(mockCacheVersion).toBe(1)
  })

  test('SUBSCRIPTION_LIVE → no state change', () => {
    const event = makeEvent({
      eventType: 'STATE_UPDATE',
      subscriptionStatus: 'SUBSCRIPTION_LIVE',
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    expect(mockSlot!.connectionHealth).toBe('live')
    expect(mockSlot!.reconnectingSince).toBeNull()
    expect(mockSlot!.lastError).toBeNull()
    expect(mockCacheVersion).toBe(0)
  })

  test('already reconnecting → idempotent (reconnectingSince NOT reset)', () => {
    const originalDate = new Date('2025-01-01T00:00:00Z')
    mockSlot = makeSlot({
      connectionHealth: 'reconnecting',
      reconnectingSince: originalDate,
    })

    const event = makeEvent({
      eventType: 'STATE_UPDATE',
      subscriptionStatus: 'SUBSCRIPTION_DISCONNECTED',
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    expect(mockSlot!.connectionHealth).toBe('reconnecting')
    // reconnectingSince should NOT be reset
    expect(mockSlot!.reconnectingSince).toBe(originalDate)
    // cacheVersion NOT bumped (already reconnecting)
    expect(mockCacheVersion).toBe(0)
  })

  test('no slot → early return without error', () => {
    mockSlot = undefined

    const event = makeEvent({
      eventType: 'STATE_UPDATE',
      subscriptionStatus: 'SUBSCRIPTION_DISCONNECTED',
    })

    // Should not throw
    expect(() => handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)).not.toThrow()
  })

  test('terminal error state → SUBSCRIPTION_DISCONNECTED does NOT downgrade', () => {
    // Scenario: PERMISSION_DENIED set connectionHealth='error', then informer
    // sends SUBSCRIPTION_DISCONNECTED. Guard must prevent overwriting error with reconnecting.
    mockSlot = makeSlot({
      connectionHealth: 'error',
      lastError: { code: 'PERMISSION_DENIED', message: 'No access', isRetryable: false },
      reconnectingSince: null,
    })

    const event = makeEvent({
      eventType: 'STATE_UPDATE',
      subscriptionStatus: 'SUBSCRIPTION_DISCONNECTED',
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    // Terminal state MUST be preserved
    expect(mockSlot!.connectionHealth).toBe('error')
    expect(mockSlot!.lastError!.code).toBe('PERMISSION_DENIED')
    expect(mockSlot!.reconnectingSince).toBeNull()
    expect(mockCacheVersion).toBe(0)
  })

  // The source of an all-namespaces subscription
  test('scope NAMESPACES → stored on the slot, cache version bumped', () => {
    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, makeEvent({
      eventType: 'STATE_UPDATE',
      subscriptionStatus: 'SUBSCRIPTION_LIVE',
      subscriptionScope: 'NAMESPACES',
      scopeNamespaces: ['team-a', 'team-b'],
      scopeTruncated: true,
    }))

    expect(mockSlot!.scope).toEqual({ kind: 'NAMESPACES', namespaces: ['team-a', 'team-b'], truncated: true })
    expect(mockSlot!.connectionHealth).toBe('live')
    expect(mockCacheVersion).toBe(1)
  })

  test('same scope again → no cache version bump', () => {
    mockSlot = makeSlot({ scope: { kind: 'NAMESPACES', namespaces: ['team-a'], truncated: false } })
    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, makeEvent({
      eventType: 'STATE_UPDATE', subscriptionScope: 'NAMESPACES', scopeNamespaces: ['team-a'],
    }))
    expect(mockCacheVersion).toBe(0)
  })

  test('scope change → replaced', () => {
    mockSlot = makeSlot({ scope: { kind: 'NAMESPACES', namespaces: ['team-a', 'team-b'], truncated: false } })
    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, makeEvent({
      eventType: 'STATE_UPDATE', subscriptionScope: 'NAMESPACES', scopeNamespaces: ['team-a'],
    }))
    expect(mockSlot!.scope).toEqual({ kind: 'NAMESPACES', namespaces: ['team-a'], truncated: false })
    expect(mockCacheVersion).toBe(1)
  })

  test('no scope in the event (namespaced request) → slot scope untouched', () => {
    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, makeEvent({
      eventType: 'STATE_UPDATE', subscriptionStatus: 'SUBSCRIPTION_LIVE',
    }))
    expect(mockSlot!.scope).toBeNull()
  })
})

// =============================================================================
// SUBSCRIPTION_CLOSED Tests
// =============================================================================

describe('SUBSCRIPTION_CLOSED', () => {
  test('sets reconnecting + default lastError', () => {
    const event = makeEvent({
      eventType: 'SUBSCRIPTION_CLOSED',
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    expect(mockSlot!.connectionHealth).toBe('reconnecting')
    expect(mockSlot!.reconnectingSince).toBeInstanceOf(Date)
    expect(mockSlot!.lastError).toEqual({
      code: 'SUBSCRIPTION_CLOSED',
      message: 'Server closed the subscription',
      isRetryable: true,
    })
    expect(mockCacheVersion).toBe(1)
  })

  test('with errorInfo → preserves original errorInfo', () => {
    const event = makeEvent({
      eventType: 'SUBSCRIPTION_CLOSED',
      errorInfo: {
        code: 'WATCH_EXPIRED',
        message: 'Watch expired',
        isRetryable: true,
      },
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    expect(mockSlot!.lastError).toEqual({
      code: 'WATCH_EXPIRED',
      message: 'Watch expired',
      isRetryable: true,
    })
  })

  test('terminal error state → SUBSCRIPTION_CLOSED does NOT downgrade', () => {
    // Scenario: after PERMISSION_DENIED, gRPC stream closes and sends SUBSCRIPTION_CLOSED.
    // Guard must prevent overwriting error state.
    mockSlot = makeSlot({
      connectionHealth: 'error',
      lastError: { code: 'PERMISSION_DENIED', message: 'No access', isRetryable: false },
      reconnectingSince: null,
    })

    const event = makeEvent({
      eventType: 'SUBSCRIPTION_CLOSED',
      errorInfo: { code: 'STREAM_CLOSED', message: 'Stream closed', isRetryable: true },
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    // Terminal state MUST be preserved
    expect(mockSlot!.connectionHealth).toBe('error')
    expect(mockSlot!.lastError!.code).toBe('PERMISSION_DENIED')
    expect(mockSlot!.reconnectingSince).toBeNull()
    expect(mockCacheVersion).toBe(0)
  })
})

// =============================================================================
// RECONNECTED Tests
// =============================================================================

describe('RECONNECTED', () => {
  test('when live → no state change (already recovered)', () => {
    const event = makeEvent({ eventType: 'RECONNECTED' })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    // Already live — nothing to recover. RECONNECTED only clears reconnecting.
    expect(mockSlot!.connectionHealth).toBe('live')
    expect(mockSlot!.reconnectingSince).toBeNull()
    expect(mockCacheVersion).toBe(0)
  })

  test('when reconnecting → clears to live (recovery signal)', () => {
    const originalDate = new Date('2025-01-01T00:00:00Z')
    mockSlot = makeSlot({
      connectionHealth: 'reconnecting',
      reconnectingSince: originalDate,
      lastError: {
        code: 'INFORMER_DISCONNECTED',
        message: 'test error',
        isRetryable: true,
      },
    })

    const event = makeEvent({ eventType: 'RECONNECTED' })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    expect(mockSlot!.connectionHealth).toBe('live')
    expect(mockSlot!.reconnectingSince).toBeNull()
    expect(mockSlot!.lastError).toBeNull()
    expect(mockCacheVersion).toBe(1)
  })

  test('when terminal error → clears to live', () => {
    // Scenario: PERMISSION_DENIED set connectionHealth='error'; then a new
    // binding gives the user the permissions and Scout moves the open subscription
    // to the informer that reads with them, sending RECONNECTED and a bulk
    // sync. An earlier guard kept the terminal state against an "erroneous" RECONNECTED;
    // Scout sends it only when the stream is live again (OnRecovery of its own
    // source, or that move), and the client never synthesizes it.
    mockSlot = makeSlot({
      connectionHealth: 'error',
      lastError: { code: 'PERMISSION_DENIED', message: 'No access', isRetryable: false },
      reconnectingSince: null,
    })

    const event = makeEvent({ eventType: 'RECONNECTED' })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    expect(mockSlot!.connectionHealth).toBe('live')
    expect(mockSlot!.lastError).toBeNull()
    expect(mockCacheVersion).toBe(1)
  })
})

// =============================================================================
// BULK_SYNC_END Recovery Tests
// =============================================================================

describe('BULK_SYNC_END (no recovery role)', () => {
  test('when reconnecting → does NOT clear reconnecting (RECONNECTED handles it)', () => {
    mockSlot = makeSlot({
      connectionHealth: 'reconnecting',
      reconnectingSince: new Date(),
      lastError: { code: 'INFORMER_DISCONNECTED', message: 'test error', isRetryable: true },
      isBulkSyncing: true,
      bulkSyncBuffer: new Map(),
    })

    const event = makeEvent({ eventType: 'BULK_SYNC_END' })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    // BULK_SYNC_END does NOT clear reconnecting — RECONNECTED is the recovery signal
    expect(mockSlot!.connectionHealth).toBe('reconnecting')
    expect(mockSlot!.reconnectingSince).toBeInstanceOf(Date)
    expect(mockSlot!.lastError).not.toBeNull()
  })

  test('when live → no change to connection state', () => {
    mockSlot = makeSlot({
      connectionHealth: 'live',
      isBulkSyncing: true,
      bulkSyncBuffer: new Map(),
    })

    const event = makeEvent({ eventType: 'BULK_SYNC_END' })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    expect(mockSlot!.connectionHealth).toBe('live')
    expect(mockSlot!.reconnectingSince).toBeNull()
  })
})

// =============================================================================
// ERROR Retryable Tests
// =============================================================================

describe('ERROR retryable', () => {
  test('sets reconnectingSince on first transition', () => {
    const event = makeEvent({
      eventType: 'ERROR',
      errorInfo: {
        code: 'WATCH_EXPIRED',
        message: 'Watch expired',
        isRetryable: true,
      },
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    expect(mockSlot!.connectionHealth).toBe('reconnecting')
    expect(mockSlot!.reconnectingSince).toBeInstanceOf(Date)
    expect(mockSlot!.lastError?.code).toBe('WATCH_EXPIRED')
    expect(mockCacheVersion).toBe(1)
  })

  test('already reconnecting → updates lastError but NOT reconnectingSince', () => {
    const originalDate = new Date('2025-01-01T00:00:00Z')
    mockSlot = makeSlot({
      connectionHealth: 'reconnecting',
      reconnectingSince: originalDate,
    })

    const event = makeEvent({
      eventType: 'ERROR',
      errorInfo: {
        code: 'API_SERVER_ERROR',
        message: 'Server error',
        isRetryable: true,
      },
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    expect(mockSlot!.lastError?.code).toBe('API_SERVER_ERROR')
    expect(mockSlot!.reconnectingSince).toBe(originalDate)
    expect(mockCacheVersion).toBe(0)
  })

  test('terminal error state → retryable ERROR does NOT downgrade', () => {
    // Scenario: PERMISSION_DENIED set connectionHealth='error', then envoy disconnect
    // sends STREAM_ERROR (retryable). Guard must prevent overwriting terminal error.
    mockSlot = makeSlot({
      connectionHealth: 'error',
      lastError: { code: 'PERMISSION_DENIED', message: 'No access', isRetryable: false },
      reconnectingSince: null,
    })

    const event = makeEvent({
      eventType: 'ERROR',
      errorInfo: {
        code: 'STREAM_ERROR',
        message: 'Envoy disconnect',
        isRetryable: true,
      },
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    // Terminal state MUST be preserved
    expect(mockSlot!.connectionHealth).toBe('error')
    expect(mockSlot!.lastError!.code).toBe('PERMISSION_DENIED')
    expect(mockSlot!.reconnectingSince).toBeNull()
    expect(mockCacheVersion).toBe(0)
  })
})

// =============================================================================
// ERROR Non-Retryable Tests
// =============================================================================

describe('ERROR non-retryable', () => {
  test('sets connectionHealth=error and preserves lastError', () => {
    // Populate slot with existing data to verify it's preserved
    mockSlot = makeSlot({
      data: [{ uid: 'ns/pod-1', name: 'pod-1', cells: ['pod-1'] }],
      syncCompleted: true,
    })

    const event = makeEvent({
      eventType: 'ERROR',
      errorInfo: {
        code: 'PERMISSION_DENIED',
        message: 'User lacks permission to list pods',
        isRetryable: false,
      },
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    expect(mockSlot!.connectionHealth).toBe('error')
    expect(mockSlot!.lastError).toEqual({
      code: 'PERMISSION_DENIED',
      message: 'User lacks permission to list pods',
      isRetryable: false,
    })
    // Data preserved (not cleared)
    expect(mockSlot!.data).toHaveLength(1)
    // cacheVersion bumped for reactivity
    expect(mockCacheVersion).toBe(1)
  })

  test('does NOT call forceRefreshSlot', () => {
    const event = makeEvent({
      eventType: 'ERROR',
      errorInfo: {
        code: 'RESOURCE_NOT_FOUND',
        message: 'Resource not found',
        isRetryable: false,
      },
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    // forceRefreshSlot is a vi.fn() in the module-level mock.
    const cache = useClusterCacheStore()
    expect(cache.forceRefreshSlot).not.toHaveBeenCalled()
  })

  test('clears reconnectingSince from prior reconnecting state', () => {
    // Scenario: retryable error set reconnectingSince, then non-retryable error arrives.
    // Without clearing reconnectingSince, checkStalenessAndReconnect escape hatch would
    // fire after 60s and force-resubscribe, defeating the non-retryable guard.
    const staleDate = new Date('2025-01-01T00:00:00Z')
    mockSlot = makeSlot({
      connectionHealth: 'reconnecting',
      reconnectingSince: staleDate,
      lastError: {
        code: 'INFORMER_DISCONNECTED',
        message: 'Informer lost connection',
        isRetryable: true,
      },
    })

    const event = makeEvent({
      eventType: 'ERROR',
      errorInfo: {
        code: 'PERMISSION_DENIED',
        message: 'No access',
        isRetryable: false,
      },
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    expect(mockSlot!.connectionHealth).toBe('error')
    expect(mockSlot!.lastError?.code).toBe('PERMISSION_DENIED')
    // reconnectingSince MUST be cleared to prevent staleness escape hatch
    expect(mockSlot!.reconnectingSince).toBeNull()
    expect(mockCacheVersion).toBe(1)
  })

  test('no slot -> early return without error', () => {
    mockSlot = undefined

    const event = makeEvent({
      eventType: 'ERROR',
      errorInfo: {
        code: 'PERMISSION_DENIED',
        message: 'No access',
        isRetryable: false,
      },
    })

    expect(() => handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)).not.toThrow()
  })

  test('no errorInfo -> early return, slot state unchanged', () => {
    // Explicitly set initial state to verify no mutation occurs
    mockSlot = makeSlot({ connectionHealth: 'live' })

    const event = makeEvent({
      eventType: 'ERROR',
      // No errorInfo -- guard `if (slot && e.errorInfo)` at line 416 skips entire block
    })

    handleGenericCellsEvent(CLUSTER_ID, SLOT_KEY, event)

    // Slot state must remain unchanged (guard skips the block)
    expect(mockSlot!.connectionHealth).toBe('live')
    expect(mockSlot!.lastError).toBeNull()
    expect(mockCacheVersion).toBe(0)
  })
})
