/**
 * useDetailEvents.test.ts — Unit tests for useDetailEvents composable.
 *
 * Covers:
 * - Pure functions: eventKey (uid + fallback), eventSortTs (priority chain).
 * - MAX_DETAIL_EVENTS constant (pin 500 contract for EventsSection.vue consumer).
 * - Integration: dedup (replace semantics, NOT sum), sort (desc by eventTime),
 *   cap (options.maxEvents), uid-absent fallback (regression guard).
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { ref, defineComponent } from 'vue'
import { mount } from '@vue/test-utils'
import { eventKey, eventSortTs, MAX_DETAIL_EVENTS, useDetailEvents } from '../useDetailEvents'
import type { EventEntry } from '@/services/adapters/types'

// ──────────────────────────────────────────
// Mock scoutClient adapter
// ──────────────────────────────────────────

const watchResourceEventsMock = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    watchResourceEvents: (...args: unknown[]) => watchResourceEventsMock(...args),
  }),
}))

// ──────────────────────────────────────────
// Pure-function tests
// ──────────────────────────────────────────

describe('MAX_DETAIL_EVENTS constant', () => {
  test('default cap is 500 events', () => {
    // Pin the contract: EventsSection.vue depends on this constant for prop default.
    // If someone changes the value, they should look at this test and confirm the UI
    // subtitle "last N of max M" still makes sense with the new number.
    expect(MAX_DETAIL_EVENTS).toBe(500)
  })
})

describe('eventKey', () => {
  test('returns uid when present', () => {
    const e: EventEntry = { uid: 'abc-123', type: 'Warning', reason: 'X', message: 'msg', count: 1 }
    expect(eventKey(e)).toBe('abc-123')
  })

  test('falls back to composite with message when uid undefined', () => {
    const e1: EventEntry = {
      type: 'Warning', reason: 'Failed', source: 'kubelet',
      involvedObjectKind: 'Pod', involvedObjectName: 'p1', involvedObjectNamespace: 'ns',
      message: 'pull image foo', count: 1,
    }
    const e2: EventEntry = { ...e1, message: 'back-off pulling foo' }
    // Different messages MUST yield different keys — this was the bug.
    expect(eventKey(e1)).not.toBe(eventKey(e2))
    expect(eventKey(e1)).toContain('pull image foo')
  })

  test('prefers uid even if composite fields differ', () => {
    const e1: EventEntry = { uid: 'same-uid', type: 'Warning', reason: 'A', message: 'old', count: 1 }
    const e2: EventEntry = { uid: 'same-uid', type: 'Warning', reason: 'B', message: 'new', count: 2 }
    expect(eventKey(e1)).toBe(eventKey(e2))
  })

  test('empty-string uid returns empty string from eventKey (normalization is mapper-level)', () => {
    // Documents that eventKey does NOT re-normalize empty UID — it's the mapper's job
    // (grpcWeb-mappers-sessions.ts uses `entry.uid || undefined` so empty string never reaches here
    // in production). This test pins the contract: if someone accidentally passes '' directly
    // (bypassing the mapper, e.g., in test fixtures), eventKey returns '' — all such events
    // collapse into one bucket. If you need fallback behavior, pass uid: undefined, not ''.
    const e: EventEntry = { uid: '', type: 'Warning', reason: 'X', message: 'msg', count: 1 }
    expect(eventKey(e)).toBe('')
  })
})

describe('eventSortTs', () => {
  test('prefers eventTime over lastTimestamp and firstTimestamp', () => {
    const e: EventEntry = {
      type: 'Warning', reason: 'X', message: 'm', count: 1,
      eventTime: '2026-04-17T10:00:00Z',
      lastTimestamp: '2026-04-17T09:00:00Z',
      firstTimestamp: '2026-04-17T08:00:00Z',
    }
    expect(eventSortTs(e)).toBe(new Date('2026-04-17T10:00:00Z').getTime())
  })

  test('falls back to lastTimestamp when eventTime absent', () => {
    const e: EventEntry = {
      type: 'Warning', reason: 'X', message: 'm', count: 1,
      lastTimestamp: '2026-04-17T09:00:00Z',
      firstTimestamp: '2026-04-17T08:00:00Z',
    }
    expect(eventSortTs(e)).toBe(new Date('2026-04-17T09:00:00Z').getTime())
  })

  test('falls back to firstTimestamp when only firstTimestamp present', () => {
    const e: EventEntry = {
      type: 'Warning', reason: 'X', message: 'm', count: 1,
      firstTimestamp: '2026-04-17T08:00:00Z',
    }
    expect(eventSortTs(e)).toBe(new Date('2026-04-17T08:00:00Z').getTime())
  })

  test('returns 0 when no timestamps present', () => {
    const e: EventEntry = { type: 'Warning', reason: 'X', message: 'm', count: 1 }
    expect(eventSortTs(e)).toBe(0)
  })
})

// ──────────────────────────────────────────
// Integration tests
// ──────────────────────────────────────────

function mountComposable(maxEvents?: number) {
  let result: ReturnType<typeof useDetailEvents> | undefined
  mount(defineComponent({
    setup() {
      result = useDetailEvents({
        clusterId: ref('c1'),
        namespace: ref('ns'),
        resourceKind: ref('Pod'),
        resourceName: ref('p1'),
        maxEvents,
      })
      return {}
    },
    template: '<div />',
  }))
  return { result: result! }
}

describe('useDetailEvents integration', () => {
  let emit: (e: EventEntry) => void = () => {}

  beforeEach(() => {
    watchResourceEventsMock.mockReset()
    watchResourceEventsMock.mockImplementation((_req, onEvent) => {
      emit = onEvent
      return () => {}
    })
  })

  test('two events with different uid but same reason stay separate', () => {
    const { result } = mountComposable()
    result.start()
    emit({ uid: 'a', type: 'Warning', reason: 'Failed', message: 'pull image', count: 1,
           eventTime: '2026-04-17T10:00:00Z' })
    emit({ uid: 'b', type: 'Warning', reason: 'Failed', message: 'back-off',    count: 1,
           eventTime: '2026-04-17T10:01:00Z' })
    expect(result.events.value.length).toBe(2)
    // Messages preserved.
    expect(result.events.value.map(e => e.message).sort()).toEqual(['back-off', 'pull image'])
  })

  test('watch diagnostics do not become blank Kubernetes Event rows', () => {
    const { result } = mountComposable()
    result.start()
    emit({ streamEventType: 'EVENT', uid: 'real', type: 'Normal', reason: 'Started', message: 'ok', count: 1 })
    for (const streamEventType of ['ERROR', 'RECONNECTED', 'UNSPECIFIED'] as const) {
      emit({ streamEventType, type: '', reason: '', message: '', count: 0 })
    }
    expect(result.events.value).toHaveLength(1)
    expect(result.events.value[0].uid).toBe('real')
  })

  test('same uid replaces existing entry (replace semantics, NOT sum/merge)', () => {
    const { result } = mountComposable()
    result.start()
    // First emission: attempt 1, count 1.
    emit({ uid: 'a', type: 'Warning', reason: 'Failed', message: 'attempt 1 — connection refused', count: 1,
           eventTime: '2026-04-17T10:00:00Z' })
    // Second emission with SAME uid but UPDATED message and count. Replace semantics:
    // the new entry wholly replaces the old — count is NOT summed (would produce 6), and
    // the message reflects the LATEST value, not the first.
    emit({ uid: 'a', type: 'Warning', reason: 'Failed', message: 'attempt 5 — still refused', count: 5,
           eventTime: '2026-04-17T10:05:00Z' })
    expect(result.events.value.length).toBe(1)
    expect(result.events.value[0].count).toBe(5)                               // NOT 6 (no summing)
    expect(result.events.value[0].message).toBe('attempt 5 — still refused')   // latest message wins
    expect(result.events.value[0].eventTime).toBe('2026-04-17T10:05:00Z')      // latest timestamp wins
  })

  test('sorted descending by eventTime', () => {
    const { result } = mountComposable()
    result.start()
    emit({ uid: 'old', type: 'Warning', reason: 'A', message: 'm', count: 1,
           eventTime: '2026-04-17T08:00:00Z' })
    emit({ uid: 'new', type: 'Warning', reason: 'B', message: 'm', count: 1,
           eventTime: '2026-04-17T10:00:00Z' })
    expect(result.events.value[0].uid).toBe('new')
    expect(result.events.value[1].uid).toBe('old')
  })

  test('caps at options.maxEvents after dedup+sort', () => {
    const { result } = mountComposable(3)
    result.start()
    for (let i = 0; i < 10; i++) {
      emit({ uid: `u${i}`, type: 'Warning', reason: 'R', message: 'm', count: 1,
             eventTime: `2026-04-17T10:0${i}:00Z` })
    }
    expect(result.events.value.length).toBe(3)
    // Newest 3 retained.
    expect(result.events.value.map(e => e.uid)).toEqual(['u9', 'u8', 'u7'])
  })

  test('uid-absent events with different message do NOT collapse (fallback path)', () => {
    const { result } = mountComposable()
    result.start()
    // Regression guard: this is the core bug — two K8s Events with same reason/source/kind/name
    // but different message MUST stay separate.
    emit({ type: 'Warning', reason: 'Failed', source: 'kubelet',
           involvedObjectKind: 'Pod', involvedObjectName: 'p1', involvedObjectNamespace: 'ns',
           message: 'pull image foo: connection refused', count: 1,
           eventTime: '2026-04-17T10:00:00Z' })
    emit({ type: 'Warning', reason: 'Failed', source: 'kubelet',
           involvedObjectKind: 'Pod', involvedObjectName: 'p1', involvedObjectNamespace: 'ns',
           message: 'back-off pulling foo', count: 1,
           eventTime: '2026-04-17T10:01:00Z' })
    expect(result.events.value.length).toBe(2)
    expect(result.events.value.map(e => e.message).sort()).toEqual([
      'back-off pulling foo',
      'pull image foo: connection refused',
    ])
  })
})
