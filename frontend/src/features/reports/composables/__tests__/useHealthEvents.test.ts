/**
 * useHealthEvents.test.ts — Dedup tests for the Cluster Dashboard events composable.
 *
 * Validates UID-primary dedup with composite-key fallback (reason+kind+ns+name+source+message).
 * Regression guard: missing `source` + `message` in prior key caused
 * collapse of distinct events from different components or with different error text.
 *
 * Assertions target the `eventGroups` public computed (EventGroup[] — has `count`,
 * `affectedResources`, `lastTimestamp`, `severity`, `category`). `eventBuffer` is
 * internal and intentionally NOT exposed; tests infer buffer state through
 * `group.count` (sum of event.count within group).
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { ref, nextTick, defineComponent } from 'vue'
import { mount } from '@vue/test-utils'
import type { EventEntry } from '@/services/adapters/types'

const watchNamespaceEventsMock = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    watchNamespaceEvents: (...args: unknown[]) => watchNamespaceEventsMock(...args),
  }),
}))

// MAX_EVENT_BUFFER is 500 by default — keep tests well under that.

import { useHealthEvents } from '../useHealthEvents'

function mountComposable() {
  let result: ReturnType<typeof useHealthEvents> | undefined
  mount(defineComponent({
    setup() {
      result = useHealthEvents(ref('c1'), ref(null), ref(false))
      return {}
    },
    template: '<div />',
  }))
  return result!
}

// Variant exposing the cluster/window refs so SWR (retain vs clear) can be driven.
function mountSWR() {
  const clusterId = ref('c1')
  const sinceMinutes = ref<number | null>(null)
  let result: ReturnType<typeof useHealthEvents> | undefined
  mount(defineComponent({
    setup() {
      result = useHealthEvents(clusterId, sinceMinutes, ref(false))
      return {}
    },
    template: '<div />',
  }))
  return { r: result!, clusterId, sinceMinutes }
}

const warn = (uid: string, message: string): EventEntry => ({
  uid, type: 'Warning', reason: 'FailedScheduling',
  involvedObjectKind: 'Pod', involvedObjectName: 'p1', involvedObjectNamespace: 'ns',
  message, count: 1,
})

describe('useHealthEvents dedup', () => {
  let emit: (e: EventEntry) => void = () => {}

  beforeEach(() => {
    watchNamespaceEventsMock.mockReset()
    watchNamespaceEventsMock.mockImplementation((_req, onEvent) => {
      emit = onEvent
      return () => {}
    })
  })

  test('replaces in-place when uid matches (replace semantics — count NOT summed)', () => {
    const r = mountComposable()
    r.start()
    emit({ uid: 'x', type: 'Warning', reason: 'FailedScheduling',
           involvedObjectKind: 'Pod', involvedObjectName: 'p1', involvedObjectNamespace: 'ns',
           message: 'no nodes', count: 1 })
    emit({ uid: 'x', type: 'Warning', reason: 'FailedScheduling',
           involvedObjectKind: 'Pod', involvedObjectName: 'p1', involvedObjectNamespace: 'ns',
           message: 'no nodes', count: 7 })
    // After correct replace-in-place: eventBuffer has one entry with count=7.
    // groupEventsByReason sums event.count across group members — with one member,
    // group.count equals that event's count (7).
    // If dedup were buggy and summed into existing entry's count (1 + 7 = 8),
    // we'd observe group.count=8. So this assertion distinguishes replace-semantics
    // from the incorrect sum-semantics path.
    const groups = r.eventGroups.value
    expect(groups.length).toBe(1)
    expect(groups[0].count).toBe(7)
  })

  test('falls back to composite with message when uid absent (two distinct events preserved)', () => {
    const r = mountComposable()
    r.start()
    // Same everything EXCEPT message — must not dedup.
    // Use 'Failed' (in CRITICAL_REASONS) so isRelevantHealthEvent accepts it.
    emit({ type: 'Warning', reason: 'Failed', source: 'kubelet',
           involvedObjectKind: 'Pod', involvedObjectName: 'p1', involvedObjectNamespace: 'ns',
           message: 'pull image foo', count: 1 })
    emit({ type: 'Warning', reason: 'Failed', source: 'kubelet',
           involvedObjectKind: 'Pod', involvedObjectName: 'p1', involvedObjectNamespace: 'ns',
           message: 'back-off', count: 1 })
    // After proper fallback: two distinct events in buffer, same reason 'Failed' → one group.
    // group.count = event[0].count + event[1].count = 1 + 1 = 2.
    // If dedup collapsed them (the pre-fix bug) → 1 event with count=1 → group.count=1. Mismatch
    // on this assertion => regression.
    const groups = r.eventGroups.value
    expect(groups.length).toBe(1)  // Same reason — grouped together.
    expect(groups[0].count).toBe(2)  // Two distinct underlying events → sum of counts.
  })

  test('different source does not collapse (prior bug: source missing from key)', () => {
    const r = mountComposable()
    r.start()
    emit({ type: 'Warning', reason: 'FailedScheduling', source: 'default-scheduler',
           involvedObjectKind: 'Pod', involvedObjectName: 'p1', involvedObjectNamespace: 'ns',
           message: 'msg', count: 1 })
    emit({ type: 'Warning', reason: 'FailedScheduling', source: 'kube-scheduler',
           involvedObjectKind: 'Pod', involvedObjectName: 'p1', involvedObjectNamespace: 'ns',
           message: 'msg', count: 1 })
    // Two sources → two distinct events; same reason → one group; count sums to 2.
    const groups = r.eventGroups.value
    expect(groups.length).toBe(1)
    expect(groups[0].count).toBe(2)
  })
})

describe('useHealthEvents SWR buffer retention (anti-flicker)', () => {
  let emit: (e: EventEntry) => void = () => {}

  beforeEach(() => {
    watchNamespaceEventsMock.mockReset()
    watchNamespaceEventsMock.mockImplementation((_req, onEvent) => {
      emit = onEvent
      return () => {}
    })
  })

  test('same-cluster stop()+start() KEEPS the buffer (Alerts do not blank on re-subscribe)', () => {
    const { r } = mountSWR()
    r.start()
    emit(warn('a', 'boom'))
    expect(r.eventGroups.value.length).toBe(1)

    r.stop()                                  // stop() no longer clears
    expect(r.eventGroups.value.length).toBe(1)
    r.start()                                 // same cluster → retained
    expect(r.eventGroups.value.length).toBe(1)
  })

  test('cluster change on start() DROPS the previous cluster events', () => {
    const { r, clusterId } = mountSWR()
    r.start()
    emit(warn('a', 'boom'))
    expect(r.eventGroups.value.length).toBe(1)

    clusterId.value = 'c2'
    r.start()                                 // new cluster → cleared
    expect(r.eventGroups.value.length).toBe(0)
  })

  test('sinceMinutes change clears the buffer (window is no longer authoritative)', async () => {
    const { r, sinceMinutes } = mountSWR()
    r.start()
    emit(warn('a', 'boom'))
    expect(r.eventGroups.value.length).toBe(1)

    sinceMinutes.value = 5                     // watch → clear + re-subscribe
    await nextTick()
    expect(r.eventGroups.value.length).toBe(0)
  })
})
