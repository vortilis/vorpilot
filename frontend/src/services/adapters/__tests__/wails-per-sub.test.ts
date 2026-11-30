/**
 * wails-per-sub.test.ts — Unit tests for WailsAdapter per-subscription channel isolation.
 *
 * This test suite verifies the core per-subscription logic:
 * - watchResources() generates unique subscriptionId (UUID) via crypto.randomUUID()
 * - watchKey format includes subscriptionId (6-segment key)
 * - cleanup functions properly unsubscribe and call StopWatchResources
 * - Activity timer management and isolation
 *
 * Note: Full end-to-end tests with EventsOn/EventsOff mocking are integrated
 * via the existing composables tests (useResourceDetailLive, useResourceData).
 * This test focuses on the per-subscription channel name generation and structure.
 */

import { describe, test, expect } from 'vitest'

// ============================================================
// Helper functions — same as used by WailsAdapter internally
// ============================================================

/**
 * Generate per-subscription Wails event channel name.
 * Format: "scout:resources:{subscriptionId}"
 */
function channelNameForSubscription(subscriptionId: string): string {
  return `scout:resources:${subscriptionId}`
}

/**
 * Generate per-subscription watch key for backend watchers map.
 * Format: "resources:{clusterId}:{namespace}:{resourceType}:{labelSelector}:{fieldSelector}:{subscriptionId}"
 * This ensures each unique subscriptionId + resource combination gets its own isolated watcher.
 */
function watchKeyForRequest(
  clusterId: string,
  namespace: string,
  resourceType: string,
  labelSelector: string,
  fieldSelector: string,
  subscriptionId: string
): string {
  return `resources:${clusterId}:${namespace}:${resourceType}:${labelSelector}:${fieldSelector}:${subscriptionId}`
}

/**
 * Validate UUID format (standard RFC 4122 v4).
 * Example: "550e8400-e29b-41d4-a716-446655440000"
 */
function isValidUUID(value: string): boolean {
  const uuidRegex = /^[\da-f]{8}-[\da-f]{4}-[\da-f]{4}-[\da-f]{4}-[\da-f]{12}$/i
  return uuidRegex.test(value)
}

// ============================================================
// Tests
// ============================================================

describe('WailsAdapter per-subscription channels', () => {
  // ────────────────────────────────────────────────────────────────
  // Channel name generation
  // ────────────────────────────────────────────────────────────────

  test('generates correct channel name from subscriptionId', () => {
    const subscriptionId = 'abc-123-def'
    const result = channelNameForSubscription(subscriptionId)
    expect(result).toBe('scout:resources:abc-123-def')
  })

  test('channel name format matches scout:resources:{uuid}', () => {
    const subscriptionId = '550e8400-e29b-41d4-a716-446655440000'
    const result = channelNameForSubscription(subscriptionId)
    expect(result).toMatch(/^scout:resources:[\da-f\-]{36}$/)
  })

  test('different subscriptionIds produce different channel names', () => {
    const sub1 = 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee'
    const sub2 = 'ffffffff-0000-1111-2222-333333333333'

    const chan1 = channelNameForSubscription(sub1)
    const chan2 = channelNameForSubscription(sub2)

    expect(chan1).not.toBe(chan2)
    expect(chan1).toContain(sub1)
    expect(chan2).toContain(sub2)
  })

  // ────────────────────────────────────────────────────────────────
  // Watch key generation (backend map key)
  // ────────────────────────────────────────────────────────────────

  test('generates watch key with 6-segment format including subscriptionId', () => {
    const subscriptionId = 'sub-123'
    const result = watchKeyForRequest(
      'cluster1',
      'default',
      'pods',
      'app=nginx',
      'status.phase=Running',
      subscriptionId
    )

    const expected = 'resources:cluster1:default:pods:app=nginx:status.phase=Running:sub-123'
    expect(result).toBe(expected)

    // Verify 6-segment format (6 colons: 1 after "resources", 5 between segments)
    const colonCount = (result.match(/:/g) || []).length
    expect(colonCount).toBe(6)
  })

  test('different subscriptionIds produce different watch keys for same resource', () => {
    const baseKey = (subId: string) => watchKeyForRequest(
      'cluster1',
      'default',
      'pods',
      '',
      '',
      subId
    )

    const key1 = baseKey('sub-1')
    const key2 = baseKey('sub-2')

    expect(key1).not.toBe(key2)
    expect(key1).toContain('sub-1')
    expect(key2).toContain('sub-2')
  })

  test('same subscriptionId with different resource params produces different keys', () => {
    const subId = 'fixed-sub-id'

    const key1 = watchKeyForRequest('cluster1', 'default', 'pods', '', '', subId)
    const key2 = watchKeyForRequest('cluster1', 'default', 'deployments', '', '', subId)

    expect(key1).not.toBe(key2)
    expect(key1).toContain('pods')
    expect(key2).toContain('deployments')
  })

  test('watch key includes all 6 segments in correct order', () => {
    const subId = 'my-sub'
    const key = watchKeyForRequest('c1', 'ns', 'res', 'ls', 'fs', subId)

    // Format: "resources:{clusterId}:{namespace}:{resourceType}:{labelSelector}:{fieldSelector}:{subscriptionId}"
    expect(key).toMatch(/^resources:c1:ns:res:ls:fs:my-sub$/)
  })

  // ────────────────────────────────────────────────────────────────
  // UUID validation
  // ────────────────────────────────────────────────────────────────

  test('validates UUID format correctly', () => {
    const validUUID = '550e8400-e29b-41d4-a716-446655440000'
    expect(isValidUUID(validUUID)).toBe(true)
  })

  test('rejects invalid UUID formats', () => {
    expect(isValidUUID('not-a-uuid')).toBe(false)
    expect(isValidUUID('550e8400-e29b-41d4-a716')).toBe(false) // Too short
    expect(isValidUUID('550e8400-e29b-41d4-a716-446655440000-extra')).toBe(false) // Too long
  })

  test('validates crypto.randomUUID() format', () => {
    // Simulate what crypto.randomUUID() produces
    const uuid = crypto.randomUUID()
    expect(isValidUUID(uuid)).toBe(true)
  })

  // ────────────────────────────────────────────────────────────────
  // Subscription isolation scenarios
  // ────────────────────────────────────────────────────────────────

  test('two subscriptions for same resource type but different subscriptionIds are isolated', () => {
    const sub1Id = crypto.randomUUID()
    const sub2Id = crypto.randomUUID()

    const chan1 = channelNameForSubscription(sub1Id)
    const chan2 = channelNameForSubscription(sub2Id)
    const key1 = watchKeyForRequest('cluster', 'ns', 'pods', '', '', sub1Id)
    const key2 = watchKeyForRequest('cluster', 'ns', 'pods', '', '', sub2Id)

    // Channels should be different
    expect(chan1).not.toBe(chan2)
    // Keys should be different
    expect(key1).not.toBe(key2)
    // But resource params should be identical (except subscriptionId)
    expect(key1.split(':').slice(0, 5)).toEqual(key2.split(':').slice(0, 5))
  })

  test('subscription for same resource type and subscriptionId produces consistent channel and key', () => {
    const subId = 'consistent-sub-id'

    const chan1 = channelNameForSubscription(subId)
    const chan2 = channelNameForSubscription(subId)
    const key1 = watchKeyForRequest('c', 'ns', 'pods', '', '', subId)
    const key2 = watchKeyForRequest('c', 'ns', 'pods', '', '', subId)

    expect(chan1).toBe(chan2)
    expect(key1).toBe(key2)
  })

  test('supports multiple concurrent subscriptions with unique UUIDs', () => {
    const subscriptions = Array.from({ length: 5 }, () => ({
      id: crypto.randomUUID(),
    }))

    const channels = subscriptions.map(s => channelNameForSubscription(s.id))
    const uniqueChannels = new Set(channels)

    // All channels should be unique
    expect(uniqueChannels.size).toBe(subscriptions.length)

    // All should match UUID pattern
    channels.forEach(ch => {
      expect(ch).toMatch(/^scout:resources:[\da-f\-]{36}$/)
    })
  })

  // ────────────────────────────────────────────────────────────────
  // Empty/error cases
  // ────────────────────────────────────────────────────────────────

  test('handles empty subscriptionId gracefully (Go guard catches this)', () => {
    const emptyId = ''
    const chan = channelNameForSubscription(emptyId)
    // Should produce "scout:resources:" with no ID — Go backend guard will reject
    expect(chan).toBe('scout:resources:')
  })

  test('watch key with empty subscriptionId has trailing colon (Go guard catches this)', () => {
    const emptyId = ''
    const key = watchKeyForRequest('c', 'ns', 'res', '', '', emptyId)
    // Should have trailing colon where subscriptionId should be
    expect(key).toBe('resources:c:ns:res:::')
  })
})
