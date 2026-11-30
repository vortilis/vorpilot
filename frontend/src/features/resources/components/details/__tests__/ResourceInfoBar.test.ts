/**
 * ResourceInfoBar.test.ts - Unit tests for ResourceInfoBar internal logic
 *
 * Tests truncatedUid, kindToResourceType, hasOwnerRefs, and createdAgo guard
 * in isolation (mirror pattern, no component mount needed).
 *
 * Mirrors ResourceInfoBar.vue logic — keep in sync if component changes.
 */
import { describe, test, expect } from 'vitest'

// --- Mirror functions from ResourceInfoBar.vue ---

function truncatedUid(uid: string): string {
  if (uid.length <= 20) return uid
  return `${uid.slice(0, 8)}...${uid.slice(-8)}`
}

// kindToResourceType is now a shared utility at @/utils/kindMapping.ts
// Import directly for testing
import { kindToResourceType } from '@/utils/kindMapping'

function hasOwnerRefs(ownerReferences?: { uid: string }[]): boolean {
  return !!ownerReferences && ownerReferences.length > 0
}

function createdAgo(creationTimestamp: string): string | null {
  if (!creationTimestamp) return null
  return 'relative-time' // real test calls formatRelativeTime; guard is the concern here
}

// --- Tests ---

describe('ResourceInfoBar — truncatedUid', () => {
  test('returns uid unchanged when 20 chars or less', () => {
    expect(truncatedUid('abc123')).toBe('abc123')
    expect(truncatedUid('a'.repeat(20))).toBe('a'.repeat(20))
  })

  test('truncates to first8...last8 when over 20 chars', () => {
    const uid = 'aabbccdd-1122-3344-5566-eeff00112233'
    expect(truncatedUid(uid)).toBe('aabbccdd...00112233')
  })

  test('handles exactly 21 chars (first truncated case)', () => {
    const uid = 'a'.repeat(21)
    expect(truncatedUid(uid)).toBe('aaaaaaaa...aaaaaaaa')
  })
})

describe('ResourceInfoBar — kindToResourceType', () => {
  test('maps Ingress to ingresses via exception map', () => {
    expect(kindToResourceType('Ingress')).toBe('ingresses')
  })

  test('lowercases and appends s for regular kinds', () => {
    expect(kindToResourceType('Deployment')).toBe('deployments')
    expect(kindToResourceType('Pod')).toBe('pods')
    expect(kindToResourceType('Service')).toBe('services')
    expect(kindToResourceType('ReplicaSet')).toBe('replicasets')
  })
})

describe('ResourceInfoBar — hasOwnerRefs', () => {
  test('returns false for undefined ownerReferences', () => {
    expect(hasOwnerRefs(undefined)).toBe(false)
  })

  test('returns false for empty ownerReferences array', () => {
    expect(hasOwnerRefs([])).toBe(false)
  })

  test('returns true when ownerReferences has entries', () => {
    expect(hasOwnerRefs([{ uid: 'abc' }])).toBe(true)
  })
})

describe('ResourceInfoBar — createdAgo guard', () => {
  test('returns null for empty creationTimestamp', () => {
    expect(createdAgo('')).toBeNull()
  })

  test('returns truthy value for non-empty creationTimestamp', () => {
    expect(createdAgo('2024-01-01T00:00:00Z')).not.toBeNull()
  })
})
