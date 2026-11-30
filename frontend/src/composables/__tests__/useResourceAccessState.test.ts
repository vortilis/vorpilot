/**
 * useResourceAccessState.test.ts — "No access" instead of a
 * subscription error, also for an "All namespaces" table with no readable
 * namespace, and the readable namespaces such a table covers (footer
 * chip).
 */
import { describe, test, expect, beforeEach } from 'vitest'
import { ref } from 'vue'
import { setActivePinia, createPinia } from 'pinia'
import { isAccessDenied, slotAccessDenied, noAccessMessage, scopeChip, scopeIsEmpty, scopeLimitHint, useResourceAccessState } from '../useResourceAccessState'
import { createEmptySlot } from '@/stores/clusterCache-types'
import { useClusterCacheStore } from '@/stores/clusterCache'

describe('isAccessDenied / slotAccessDenied', () => {
  test('only a non-retryable PERMISSION_DENIED is a refusal', () => {
    expect(isAccessDenied({ code: 'PERMISSION_DENIED', message: 'x', isRetryable: false })).toBe(true)
    expect(isAccessDenied({ code: 'PERMISSION_DENIED', message: 'x', isRetryable: true })).toBe(false)
    expect(isAccessDenied({ code: 'AUTHENTICATION_FAILED', message: 'x', isRetryable: false })).toBe(false)
    expect(isAccessDenied(null)).toBe(false)
  })

  test('a slot is refused only with the terminal refusal stored', () => {
    const slot = createEmptySlot()
    expect(slotAccessDenied(slot)).toBe(false)
    slot.lastError = { code: 'PERMISSION_DENIED', message: 'pods is forbidden', isRetryable: false }
    expect(slotAccessDenied(slot)).toBe(true)
    slot.lastError = { code: 'CLUSTER_UNREACHABLE', message: 'x', isRetryable: false }
    expect(slotAccessDenied(slot)).toBe(false)
    expect(slotAccessDenied(undefined)).toBe(false)
  })
})

describe('noAccessMessage', () => {
  test('names the kind and where', () => {
    expect(noAccessMessage('Nodes')).toBe('No access to Nodes in this cluster')
    expect(noAccessMessage('Secrets', 'team-b')).toBe('No access to Secrets in namespace team-b')
  })
})

describe('scopeChip', () => {
  const limited = { kind: 'NAMESPACES' as const, namespaces: ['team-a', 'team-b'], truncated: false }

  test('an "All namespaces" table served from readable namespaces shows how many', () => {
    expect(scopeChip(limited, null)).toEqual({
      label: 'namespaces', value: '2 accessible', title: 'team-a, team-b', truncated: false, count: 2,
    })
  })

  test('"first N" when more are readable than served; N is the limit, carried apart', () => {
    const chip = scopeChip({ ...limited, truncated: true }, null)
    expect(chip?.value).toBe('first 2 accessible')
    expect(chip?.truncated).toBe(true)
    expect(chip?.count).toBe(2)
  })

  test('none for a selected namespace, a cluster-wide source or no scope', () => {
    expect(scopeChip(limited, 'team-a')).toBeNull()
    expect(scopeChip({ kind: 'CLUSTER', namespaces: [], truncated: false }, null)).toBeNull()
    expect(scopeChip(null, null)).toBeNull()
  })

  test('an empty scope says so in the tooltip', () => {
    expect(scopeChip({ kind: 'NAMESPACES', namespaces: [], truncated: false }, null)).toEqual({
      label: 'namespaces', value: '0 accessible', title: 'No namespace you can read', truncated: false, count: 0,
    })
  })
})

describe('scopeLimitHint', () => {
  const cut = scopeChip({ kind: 'NAMESPACES', namespaces: ['a', 'b'], truncated: true }, null)
  const whole = scopeChip({ kind: 'NAMESPACES', namespaces: ['a', 'b'], truncated: false }, null)

  test('a cut list of all namespaces gets a hint for everybody; the role picks the text', () => {
    expect(scopeLimitHint(true, null, cut)).toEqual({ limit: 2, admin: true })
    expect(scopeLimitHint(false, null, cut)).toEqual({ limit: 2, admin: false })
    expect(scopeLimitHint(true, null, whole)).toBeUndefined()
    expect(scopeLimitHint(false, 'a', cut)).toBeUndefined()
    expect(scopeLimitHint(true, null, null)).toBeUndefined()
  })
})

describe('an "All namespaces" table with no readable namespace', () => {
  beforeEach(() => setActivePinia(createPinia()))

  test('scopeIsEmpty: only an evaluated NAMESPACES source without namespaces', () => {
    expect(scopeIsEmpty({ kind: 'NAMESPACES', namespaces: [], truncated: false })).toBe(true)
    expect(scopeIsEmpty({ kind: 'NAMESPACES', namespaces: ['team-a'], truncated: false })).toBe(false)
    expect(scopeIsEmpty({ kind: 'CLUSTER', namespaces: [], truncated: false })).toBe(false)
    expect(scopeIsEmpty(null)).toBe(false)
  })

  test('says "No access … in your namespaces" while the subscription stays live', () => {
    const cache = useClusterCacheStore()
    const slot = cache.getResourceSlot('c1', 'core/v1/secrets/ns:*')
    slot.scope = { kind: 'NAMESPACES', namespaces: [], truncated: false }
    cache.bumpCacheVersion()
    const namespace = ref<string | null>(null)
    const state = useResourceAccessState({
      clusterId: ref('c1'), slotKey: ref('core/v1/secrets/ns:*'), namespace, kindLabel: ref('Secrets'),
    })
    expect(state.noAccess.value).toBe(true)
    expect(state.emptyScope.value).toBe(true)
    expect(state.noAccessTitle.value).toBe('No access to Secrets in your namespaces')
    expect(state.noAccessDetail.value).toBeNull()

    namespace.value = 'team-b'
    expect(state.noAccessTitle.value).toBe('No access to Secrets in namespace team-b')

    slot.scope = { kind: 'NAMESPACES', namespaces: ['team-a'], truncated: false }
    cache.bumpCacheVersion()
    expect(state.noAccess.value).toBe(false)
  })
})
