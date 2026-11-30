/**
 * grpcWeb-mappers.subscription.test.ts — Unit tests for subscription status
 * mapping in gRPC-Web mapper.
 *
 * Tests cover mapSubscriptionStatus and mapResourceEvent metadata handling.
 *
 * @see services/adapters/grpcWeb-mappers-core.ts
 */

import { describe, test, expect } from 'vitest'
import { mapResourceEvent, mapResourceEventType } from '../grpcWeb-mappers-core'
import type { ResourceUpdate } from '@/gen/scout/v1/watch_pb.js'

// =============================================================================
// mapResourceEventType — verify STATE_UPDATE, SUBSCRIPTION_CLOSED, RECONNECTED
// =============================================================================

describe('mapResourceEventType', () => {
  test('maps STATE_UPDATE (5)', () => {
    expect(mapResourceEventType(5)).toBe('STATE_UPDATE')
  })

  test('maps SUBSCRIPTION_CLOSED (8)', () => {
    expect(mapResourceEventType(8)).toBe('SUBSCRIPTION_CLOSED')
  })

  test('maps RECONNECTED (12)', () => {
    expect(mapResourceEventType(12)).toBe('RECONNECTED')
  })
})

// =============================================================================
// mapResourceEvent — subscription metadata handling
// =============================================================================

/** Create minimal ResourceUpdate for testing (proto-es types need $typeName) */
function makeProtoEvent(overrides?: Record<string, unknown>): ResourceUpdate {
  return {
    $typeName: 'scout.v1.ResourceUpdate',
    eventType: 5, // STATE_UPDATE
    resourceUid: '',
    resourceName: '',
    resourceNamespace: '',
    cells: [],
    ...overrides,
  } as unknown as ResourceUpdate
}

describe('mapResourceEvent subscription metadata', () => {
  test('with metadata → returns subscriptionStatus', () => {
    const event = makeProtoEvent({
      metadata: { $typeName: 'scout.v1.SubscriptionMetadata', status: 3 },
    })

    const result = mapResourceEvent('cluster-1', 'pods', event)

    expect(result.eventType).toBe('STATE_UPDATE')
    expect(result.subscriptionStatus).toBe('SUBSCRIPTION_DISCONNECTED')
  })

  test('maps all subscription statuses correctly', () => {
    const cases: Array<[number, string]> = [
      [0, 'SUBSCRIPTION_INITIALIZING'],
      [1, 'SUBSCRIPTION_SYNCHRONIZING'],
      [2, 'SUBSCRIPTION_LIVE'],
      [3, 'SUBSCRIPTION_DISCONNECTED'],
    ]

    for (const [statusNum, expected] of cases) {
      const event = makeProtoEvent({
        metadata: { $typeName: 'scout.v1.SubscriptionMetadata', status: statusNum },
      })
      const result = mapResourceEvent('cluster-1', 'pods', event)
      expect(result.subscriptionStatus).toBe(expected)
    }
  })

  test('unknown status → defaults to SUBSCRIPTION_INITIALIZING', () => {
    const event = makeProtoEvent({
      metadata: { $typeName: 'scout.v1.SubscriptionMetadata', status: 99 },
    })

    const result = mapResourceEvent('cluster-1', 'pods', event)
    expect(result.subscriptionStatus).toBe('SUBSCRIPTION_INITIALIZING')
  })

  test('without metadata → subscriptionStatus is undefined', () => {
    const event = makeProtoEvent({
      metadata: undefined,
    })

    const result = mapResourceEvent('cluster-1', 'pods', event)
    expect(result.subscriptionStatus).toBeUndefined()
  })

  test('HEARTBEAT event without metadata → no subscriptionStatus', () => {
    const event = makeProtoEvent({
      eventType: 6, // HEARTBEAT
    })

    const result = mapResourceEvent('cluster-1', 'pods', event)
    expect(result.eventType).toBe('HEARTBEAT')
    expect(result.subscriptionStatus).toBeUndefined()
  })
})

// =============================================================================
// mapResourceEvent — scope of an all-namespaces subscription
// =============================================================================

describe('mapResourceEvent subscription scope', () => {
  test('NAMESPACES → scope, namespaces and truncated', () => {
    const result = mapResourceEvent('cluster-1', 'pods', makeProtoEvent({
      metadata: {
        $typeName: 'scout.v1.SubscriptionMetadata', status: 2,
        scope: 2, scopeNamespaces: ['team-a', 'team-b'], scopeTruncated: true,
      },
    }))
    expect(result.subscriptionScope).toBe('NAMESPACES')
    expect(result.scopeNamespaces).toEqual(['team-a', 'team-b'])
    expect(result.scopeTruncated).toBe(true)
  })

  test('CLUSTER → scope only', () => {
    const result = mapResourceEvent('cluster-1', 'pods', makeProtoEvent({
      metadata: { $typeName: 'scout.v1.SubscriptionMetadata', status: 2, scope: 1, scopeNamespaces: [] },
    }))
    expect(result.subscriptionScope).toBe('CLUSTER')
    expect(result.scopeNamespaces).toBeUndefined()
    expect(result.scopeTruncated).toBeUndefined()
  })

  test('UNSPECIFIED (namespaced request) or no metadata → no scope', () => {
    expect(mapResourceEvent('cluster-1', 'pods', makeProtoEvent({
      metadata: { $typeName: 'scout.v1.SubscriptionMetadata', status: 2, scope: 0 },
    })).subscriptionScope).toBeUndefined()
    expect(mapResourceEvent('cluster-1', 'pods', makeProtoEvent()).subscriptionScope).toBeUndefined()
  })
})
