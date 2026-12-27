/**
 * DeploymentRsTracker.test.ts — Lifecycle + integration tests.
 *
 * Exercises the tracker component end-to-end:
 * mount/unmount, managed-key registration, the dual-source warmup-gated
 * watch, surgical setKeyValues writes, null-prop quiet mount, idempotency,
 * no-revival on pending reconnect, deep-link cached-URL preservation,
 * prop-change rolling navigation, and the race where the debouncer settles before
 * gate flip).
 *
 * Strategy: mock @/services/scoutClient so that watchResources captures
 * the event + end callbacks and returns a stop spy. Pinia auto-reset
 * between tests (src/test/setup.ts:8-11) provides a clean fieldFilterStore.
 *
 * The wrapper component mounts DeploymentRsTracker with reactive props so
 * prop-change tests can mutate them. Router is NOT needed — fieldFilterStore
 * is not wired via initRouter here, so syncToUrl is a no-op (the tracker
 * only needs store mutations visible to observers).
 */

import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, ref, nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import DeploymentRsTracker from '../DeploymentRsTracker.vue'
import type { DeploymentLike } from '@/composables/useOwnedByDeployment'
import { useFieldFilterStore } from '@/stores/fieldFilterStore'

vi.mock('@/services/scoutClient')
import { useScoutClient } from '@/services/scoutClient'

// =============================================================================
// Harness
// =============================================================================

type EventCb = (event: Record<string, unknown>) => void
type EndCb = (reason: string) => void

interface Harness {
  watchResources: ReturnType<typeof vi.fn>
  stopSpies: ReturnType<typeof vi.fn>[]
  getEventCb: (i?: number) => EventCb
  getEndCb: (i?: number) => EndCb
  getRequest: (i?: number) => Record<string, unknown>
  callCount: () => number
}

function makeHarness(): Harness {
  const eventCbs: EventCb[] = []
  const endCbs: EndCb[] = []
  const requests: Record<string, unknown>[] = []
  const stopSpies: ReturnType<typeof vi.fn>[] = []
  const watchResources = vi.fn((req: Record<string, unknown>, onEvent: EventCb, onEnd: EndCb) => {
    eventCbs.push(onEvent)
    endCbs.push(onEnd)
    requests.push(req)
    const spy = vi.fn()
    stopSpies.push(spy)
    return spy
  })
  return {
    watchResources,
    stopSpies,
    getEventCb: (i = eventCbs.length - 1) => eventCbs[i],
    getEndCb: (i = endCbs.length - 1) => endCbs[i],
    getRequest: (i = requests.length - 1) => requests[i],
    callCount: () => eventCbs.length,
  }
}

/**
 * Default spec/status replicas = 1 so the RS participates in activeRsNames.
 * Tests that need a dormant (non-active) RS pass { specReplicas: 0, statusReplicas: 0 }.
 */
function makeRs(
  uid: string,
  name: string,
  opts: { specReplicas?: number; statusReplicas?: number } = {},
): Record<string, unknown> {
  const { specReplicas = 1, statusReplicas = 1 } = opts
  return {
    metadata: { uid, name },
    spec: { replicas: specReplicas },
    status: { replicas: statusReplicas },
  }
}

/**
 * Mount the tracker with props that can be mutated from the outer test.
 * Returns the wrapper, the mutable refs, and the field store handle.
 */
function mountTracker(
  initialClusterId: string | null = 'c1',
  initialDeployment: DeploymentLike | null = { namespace: 'ns', name: 'web' },
) {
  const clusterId = ref<string | null>(initialClusterId)
  const deployment = ref<DeploymentLike | null>(initialDeployment)

  const Wrapper = defineComponent({
    setup() {
      return () =>
        h(DeploymentRsTracker, {
          clusterId: clusterId.value,
          deployment: deployment.value,
        })
    },
  })

  const wrapper = mount(Wrapper)
  const store = useFieldFilterStore()
  return { wrapper, clusterId, deployment, store }
}

const NAME_KEY = 'metadata.ownerReferences[].name'
const KIND_KEY = 'metadata.ownerReferences[].kind'

// =============================================================================
// Tests
// =============================================================================

describe('DeploymentRsTracker', () => {
  let h: Harness

  beforeEach(() => {
    vi.useFakeTimers()
    h = makeHarness()
    vi.mocked(useScoutClient).mockReturnValue({
      watchResources: h.watchResources,
    } as unknown as ReturnType<typeof useScoutClient>)
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  // ---------------------------------------------------------------------------
  // Activation
  // ---------------------------------------------------------------------------

  describe('activation', () => {
    test('mount starts a replicasets subscription with owner-ref fieldSelector', () => {
      mountTracker('c1', { namespace: 'ns', name: 'web' })
      expect(h.callCount()).toBe(1)
      const req = h.getRequest()
      expect(req.resourceType).toBe('replicasets')
      expect(req.clusterId).toBe('c1')
      expect(req.namespace).toBe('ns')
      expect(req.fieldSelector).toBe(
        'metadata.ownerReferences[].name=web,metadata.ownerReferences[].kind=Deployment',
      )
    })

    test('managed keys registered on mount', async () => {
      const { store } = mountTracker()
      await nextTick()
      expect(store.managedKeys.has(NAME_KEY)).toBe(true)
      expect(store.managedKeys.has(KIND_KEY)).toBe(true)
      expect(store.managedKeys.size).toBe(2)
    })
  })

  // ---------------------------------------------------------------------------
  // Null-prop quiet mount
  // ---------------------------------------------------------------------------

  describe('null-prop quiet mount', () => {
    test('null clusterId → no subscription; managed keys still registered', async () => {
      const { store, wrapper } = mountTracker(null, { namespace: 'ns', name: 'web' })
      await nextTick()
      expect(h.callCount()).toBe(0)
      expect(store.managedKeys.size).toBe(2)
      // Cleanup path runs without touching the (nonexistent) subscription.
      wrapper.unmount()
      expect(store.managedKeys.size).toBe(0)
    })

    test('null deployment → no subscription; managed keys still registered', async () => {
      const { store, wrapper } = mountTracker('c1', null)
      await nextTick()
      expect(h.callCount()).toBe(0)
      expect(store.managedKeys.size).toBe(2)
      wrapper.unmount()
      expect(store.managedKeys.size).toBe(0)
    })
  })

  // ---------------------------------------------------------------------------
  // Deactivation
  // ---------------------------------------------------------------------------

  describe('deactivation', () => {
    test('unmount stops subscription and clears managed keys', async () => {
      const { wrapper, store } = mountTracker()
      expect(h.stopSpies[0]).not.toHaveBeenCalled()
      expect(store.managedKeys.size).toBe(2)

      wrapper.unmount()
      // onUnmounted in the composable calls stop() which calls stopStream().
      expect(h.stopSpies[0]).toHaveBeenCalled()
      expect(store.managedKeys.size).toBe(0)
    })

    test('unmount clears tracker-owned filters from the store', async () => {
      const { wrapper, store } = mountTracker()
      // Go through full warmup to populate filters.
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs-a') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)
      expect(store.filters.filter(f => f.key === NAME_KEY).length).toBe(1)
      expect(store.filters.filter(f => f.key === KIND_KEY).length).toBe(1)

      wrapper.unmount()

      expect(store.filters.filter(f => f.key === NAME_KEY).length).toBe(0)
      expect(store.filters.filter(f => f.key === KIND_KEY).length).toBe(0)
    })
  })

  // ---------------------------------------------------------------------------
  // Idempotency + no-revival
  // ---------------------------------------------------------------------------

  describe('idempotency + no-revival', () => {
    test('rapid mount/unmount/mount → fresh subscription, no residual filters', async () => {
      const { wrapper, store } = mountTracker()
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs-a') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)
      expect(store.filters.filter(f => f.key === NAME_KEY)).toHaveLength(1)

      wrapper.unmount()
      expect(store.filters.filter(f => f.key === NAME_KEY)).toHaveLength(0)

      const second = mountTracker()
      // Second subscription is separate.
      expect(h.callCount()).toBe(2)
      // State fully reset.
      expect(second.store.managedKeys.size).toBe(2)
      expect(second.store.filters.filter(f => f.key === NAME_KEY)).toHaveLength(0)
      second.wrapper.unmount()
    })

    test('pending 2s reconnect does not revive after unmount (Strategy B)', async () => {
      const { wrapper } = mountTracker()

      // Trigger onEnded callback — composable schedules setTimeout(start, 2000).
      h.getEndCb()('connection-closed')

      // Unmount before the timeout fires. Composable's onUnmounted increments
      // subscriptionGen so the deferred start() no-ops.
      wrapper.unmount()
      const callsBefore = h.callCount()

      await vi.advanceTimersByTimeAsync(2000)

      expect(h.callCount()).toBe(callsBefore) // no new watchResources call
    })

    test('pending debounce after unmount does not write to store', async () => {
      const { wrapper, store } = mountTracker()

      // Fire ADDED that starts a 100ms debounce timer.
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs-a') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })

      // Unmount at t=50ms — before the 100ms debounce flushes.
      await vi.advanceTimersByTimeAsync(50)
      wrapper.unmount()

      // onBeforeUnmount cleared tracker filters; filters are empty now.
      expect(store.filters.filter(f => f.key === NAME_KEY)).toHaveLength(0)

      // Advance past the pending debounce. Watch effect is disposed with the
      // component; even if refDebounced's setTimeout fires, no handler runs.
      await vi.advanceTimersByTimeAsync(100)

      // Still no filters.
      expect(store.filters.filter(f => f.key === NAME_KEY)).toHaveLength(0)
    })
  })

  // ---------------------------------------------------------------------------
  // Warmup gate (dual-source watch, the gate-flip race)
  // ---------------------------------------------------------------------------

  describe('warmup gate', () => {
    test('no writes before BULK_SYNC_END — cached filters preserved', async () => {
      // Pre-populate a cached deep-link selector BEFORE mount.
      const pre = useFieldFilterStore()
      pre.setFromSelector('metadata.ownerReferences[].name in (cached-a,cached-b)')
      const cachedIds = pre.filters.map(f => f.id).sort()

      const { store } = mountTracker()
      // Cached filters live; managedKeys now registered, but filters not touched.
      expect(store.filters.filter(f => f.key === NAME_KEY)).toHaveLength(2)

      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u-x', 'rs-x') })
      await vi.advanceTimersByTimeAsync(200) // debounce flushes, but gate still closed

      const stillCached = store.filters.filter(f => f.key === NAME_KEY).map(f => f.id).sort()
      expect(stillCached).toEqual(cachedIds) // exact same filter IDs = unchanged
    })

    test('gate releases on BULK_SYNC_END — cached filters replaced', async () => {
      const pre = useFieldFilterStore()
      pre.setFromSelector('metadata.ownerReferences[].name in (cached-a,cached-b)')

      const { store } = mountTracker()
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u-x', 'rs-x') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)

      const nameVals = store.filters
        .filter(f => f.key === NAME_KEY)
        .map(f => f.value)
        .sort()
      expect(nameVals).toEqual(['rs-x']) // cached-a/cached-b gone
      const kindVals = store.filters
        .filter(f => f.key === KIND_KEY)
        .map(f => f.value)
      expect(kindVals).toEqual(['ReplicaSet'])
    })

    test.each([
      ['two active ReplicaSets', 'metadata.ownerReferences[].name in (rs-a,rs-b),metadata.ownerReferences[].kind=ReplicaSet', ['rs-a', 'rs-b']],
      ['one active ReplicaSet', 'metadata.ownerReferences[].name in (rs-a),metadata.ownerReferences[].kind=ReplicaSet', ['rs-a']],
      ['none active (sentinel)', 'metadata.ownerReferences[].name=web,metadata.ownerReferences[].kind=Deployment', []],
    ])('the selector the drilldown stamped survives the first sync unchanged: %s', async (_label, stamped, active) => {
      // The drilldown computes the selector before navigating; the tracker,
      // finding the same set in one sync burst, must not write anything —
      // not even the sentinel for the instant its debounced copy is empty.
      const pre = useFieldFilterStore()
      pre.setFromSelector(stamped)
      const before = pre.filters

      const { store } = mountTracker()
      const selectors: string[] = []
      const stop = store.$subscribe(() => selectors.push(store.fieldSelector))
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      for (const name of active) h.getEventCb()({ eventType: 'ADDED', object: makeRs(`u-${name}`, name) })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await nextTick()
      await vi.advanceTimersByTimeAsync(150)
      stop()

      expect(store.filters).toBe(before)
      expect(selectors).toEqual([])
    })

    test('gate-flip race: debouncer settles BEFORE gate flip → handler still writes', async () => {
      // The critical race. If watch(debouncedRsNames) were single-source, the
      // handler would run once (gated off) and never re-run after the gate
      // flips. Dual-source [debouncedRsNames, sawFirstEvent] re-runs on the
      // gate ref itself.
      const { store } = mountTracker()

      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u-y', 'rs-y') })
      await vi.advanceTimersByTimeAsync(150) // debouncer flushes, gate still closed
      expect(store.filters.filter(f => f.key === NAME_KEY)).toHaveLength(0)

      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await nextTick()

      const nameVals = store.filters.filter(f => f.key === NAME_KEY).map(f => f.value)
      expect(nameVals).toEqual(['rs-y'])
    })

    test('zero-RS BULK_SYNC_END writes sentinel filter (matches 0 pods)', async () => {
      // When the Deployment has zero active RSes (e.g. scaled to 0 before
      // drilldown opens), the tracker writes a sentinel owner-ref filter
      // `name=<deployment-name>, kind=Deployment` so the pods subscription
      // keeps a match-nothing filter instead of dropping the filter entirely
      // (which would show every pod in the namespace).
      const pre = useFieldFilterStore()
      pre.setFromSelector('metadata.ownerReferences[].name in (stale-x,stale-y)')

      const { store } = mountTracker() // default deployment { name: 'web', namespace: 'ns' }
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' }) // no ADDEDs
      await nextTick()

      const nameVals = store.filters.filter(f => f.key === NAME_KEY).map(f => f.value)
      const kindVals = store.filters.filter(f => f.key === KIND_KEY).map(f => f.value)
      expect(nameVals).toEqual(['web']) // sentinel uses deployment's own name
      expect(kindVals).toEqual(['Deployment']) // kind=Deployment → pods never match
    })

    test('zero-RS deep-link stale URL replaced by sentinel after first sync', async () => {
      // User returns to a scaled-to-0 deployment via bookmark.
      const pre = useFieldFilterStore()
      pre.setFromSelector('metadata.ownerReferences[].name in (stale-x,stale-y)')

      const { store } = mountTracker()
      // Stale cached filters present at mount.
      expect(store.filters.filter(f => f.key === NAME_KEY)).toHaveLength(2)

      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await nextTick()

      // Stale list gone; sentinel in place.
      const nameVals = store.filters.filter(f => f.key === NAME_KEY).map(f => f.value)
      expect(nameVals).toEqual(['web'])
    })

    test('sticky: scale-to-0 mid-drilldown keeps RS in filter (drain race)', async () => {
      // Regression for the production bug: during rollout, status.replicas
      // drops to 0 momentarily while terminating pods still exist in etcd.
      // The composable's sticky wasActive bit keeps such an RS in
      // activeRsNames so the pods subscription filter still matches its
      // terminating pods. Sentinel kicks in ONLY after DELETED removes
      // the RS entirely (see next test).
      const { store } = mountTracker()

      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({
        eventType: 'ADDED',
        object: {
          metadata: { uid: 'u1', name: 'rs-active' },
          spec: { replicas: 3 },
          status: { replicas: 3 },
        },
      })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)
      expect(store.filters.filter(f => f.key === NAME_KEY).map(f => f.value)).toEqual(['rs-active'])

      // User scales Deployment to 0 → MODIFIED drops replicas to zero.
      h.getEventCb()({
        eventType: 'MODIFIED',
        object: {
          metadata: { uid: 'u1', name: 'rs-active' },
          spec: { replicas: 0 },
          status: { replicas: 0 },
        },
      })
      await vi.advanceTimersByTimeAsync(150)

      // Sticky: RS stays in filter so terminating pods remain visible.
      const nameVals = store.filters.filter(f => f.key === NAME_KEY).map(f => f.value)
      const kindVals = store.filters.filter(f => f.key === KIND_KEY).map(f => f.value)
      expect(nameVals).toEqual(['rs-active'])
      expect(kindVals).toEqual(['ReplicaSet'])
    })

    test('sentinel: scale-to-0 + DELETED → sentinel written (all RSes gone)', async () => {
      const { store } = mountTracker()

      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({
        eventType: 'ADDED',
        object: {
          metadata: { uid: 'u1', name: 'rs-active' },
          spec: { replicas: 3 },
          status: { replicas: 3 },
        },
      })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)

      // Deployment scaled + GC eventually deletes the RS.
      h.getEventCb()({
        eventType: 'DELETED',
        object: {
          metadata: { uid: 'u1', name: 'rs-active' },
          spec: { replicas: 0 },
          status: { replicas: 0 },
        },
      })
      await vi.advanceTimersByTimeAsync(150)

      const nameVals = store.filters.filter(f => f.key === NAME_KEY).map(f => f.value)
      const kindVals = store.filters.filter(f => f.key === KIND_KEY).map(f => f.value)
      expect(nameVals).toEqual(['web']) // sentinel
      expect(kindVals).toEqual(['Deployment']) // sentinel kind
    })

    test('slow-ADDED storm during warmup: no writes until BULK_SYNC_END', async () => {
      const pre = useFieldFilterStore()
      pre.setFromSelector('metadata.ownerReferences[].name in (cached-a)')

      const { store } = mountTracker()
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })

      // Storm of ADDED events over ~1s (simulated).
      for (let i = 0; i < 5; i++) {
        h.getEventCb()({ eventType: 'ADDED', object: makeRs(`u${i}`, `rs-${i}`) })
        await vi.advanceTimersByTimeAsync(50)
      }
      await vi.advanceTimersByTimeAsync(200) // debouncer long settled

      // Cached preserved — no unfiltered window.
      expect(store.filters.filter(f => f.key === NAME_KEY).map(f => f.value)).toEqual(['cached-a'])

      // END flips gate.
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await nextTick()

      const finalVals = store.filters
        .filter(f => f.key === NAME_KEY)
        .map(f => f.value)
        .sort()
      expect(finalVals).toEqual(['rs-0', 'rs-1', 'rs-2', 'rs-3', 'rs-4'])
    })
  })

  // ---------------------------------------------------------------------------
  // Surgical update (preserves user filters on other keys)
  // ---------------------------------------------------------------------------

  describe('surgical update', () => {
    test('user-added filter on a different key survives a rolling update', async () => {
      const { store } = mountTracker()
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u-a', 'rs-a') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)

      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      expect(store.filters.some(f => f.key === 'status.phase' && f.value === 'Running')).toBe(true)

      // Next rolling update adds a second RS.
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u-b', 'rs-b') })
      await vi.advanceTimersByTimeAsync(150)

      // User filter preserved, tracker filters updated.
      expect(store.filters.some(f => f.key === 'status.phase' && f.value === 'Running')).toBe(true)
      const nameVals = store.filters
        .filter(f => f.key === NAME_KEY)
        .map(f => f.value)
        .sort()
      expect(nameVals).toEqual(['rs-a', 'rs-b'])
    })

    test('user toggleFilter mid-drilldown is preserved across next RS update', async () => {
      const { store } = mountTracker()
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u-a', 'rs-a') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)

      // Simulate user Shift+click on a label chip → toggleFilter.
      store.toggleFilter({ key: 'status.phase', value: 'Pending', type: 'equals' })
      expect(store.hasFilter('status.phase', 'Pending', 'equals')).toBe(true)

      // Tracker emits another update.
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u-b', 'rs-b') })
      await vi.advanceTimersByTimeAsync(150)

      expect(store.hasFilter('status.phase', 'Pending', 'equals')).toBe(true)
    })

    test('user filter pre-existing BEFORE drilldown is preserved across full sync', async () => {
      const pre = useFieldFilterStore()
      pre.setFromSelector('status.phase=Running')

      const { store } = mountTracker()
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u-a', 'rs-a') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)

      expect(store.hasFilter('status.phase', 'Running', 'equals')).toBe(true)
      expect(store.filters.filter(f => f.key === NAME_KEY)).toHaveLength(1)
    })
  })

  // ---------------------------------------------------------------------------
  // Prop-change rolling navigation (Strategy B, same mount instance)
  // ---------------------------------------------------------------------------

  describe('prop-change rolling navigation', () => {
    test('deployment.name change restarts subscription and warmup window', async () => {
      const { deployment, store } = mountTracker('c1', { namespace: 'ns', name: 'web-v1' })
      // Prime first deployment.
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs-v1') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)
      expect(store.filters.find(f => f.key === NAME_KEY && f.value === 'rs-v1')).toBeTruthy()
      expect(h.callCount()).toBe(1)

      // Navigate to web-v2.
      deployment.value = { namespace: 'ns', name: 'web-v2' }
      await nextTick()

      // Composable's deep watch triggered stop() + start(), opening a new
      // subscription.
      expect(h.callCount()).toBe(2)
      expect(h.stopSpies[0]).toHaveBeenCalled()
      expect((h.getRequest() as { fieldSelector: string }).fieldSelector).toBe(
        'metadata.ownerReferences[].name=web-v2,metadata.ownerReferences[].kind=Deployment',
      )

      // Warmup gate re-closed — writes gated. Until BULK_SYNC_END, the store
      // still reflects the previous deployment's state (rs-v1). That is the
      // expected behaviour: URL remains stamped with v1 names until the new
      // sync completes; the user sees a ~400ms overlap, which is accepted.
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u2', 'rs-v2') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)

      const finalNames = store.filters
        .filter(f => f.key === NAME_KEY)
        .map(f => f.value)
      expect(finalNames).toEqual(['rs-v2']) // v1 replaced, not merged
    })
  })

  describe('equality guard', () => {
    test('repeated identical-name pod events do not re-invoke setKeyValues', async () => {
      const { store } = mountTracker()
      const spy = vi.spyOn(store, 'setKeyValues')

      // First warmup: BULK_SYNC with one RS, then BULK_SYNC_END unlocks gate.
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs-a') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)
      const callsAfterWarmup = spy.mock.calls.length
      expect(callsAfterWarmup).toBeGreaterThan(0) // at least one write happened

      // Second event with the same RS (e.g. status update, not a structural change).
      // The composable will likely reassign activeRsNames as a new Set with the
      // same content. Guard must short-circuit.
      h.getEventCb()({ eventType: 'MODIFIED', object: makeRs('u1', 'rs-a') })
      await vi.advanceTimersByTimeAsync(150)
      expect(spy.mock.calls.length).toBe(callsAfterWarmup)
    })

    test('adding a new RS triggers setKeyValues (guard does NOT block legitimate change)', async () => {
      const { store } = mountTracker()
      const spy = vi.spyOn(store, 'setKeyValues')

      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs-a') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)
      const callsAfterWarmup = spy.mock.calls.length

      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u2', 'rs-b') })
      await vi.advanceTimersByTimeAsync(150)
      expect(spy.mock.calls.length).toBeGreaterThan(callsAfterWarmup)

      // After the change, the active filter slice should contain both names.
      const nameFilters = store.filters
        .filter(f => f.key === NAME_KEY)
        .map(f => f.value)
        .sort()
      expect(nameFilters).toEqual(['rs-a', 'rs-b'])
    })

    test('removing an RS triggers setKeyValues', async () => {
      const { store } = mountTracker()
      const spy = vi.spyOn(store, 'setKeyValues')

      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs-a') })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u2', 'rs-b') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)
      const callsAfterWarmup = spy.mock.calls.length

      h.getEventCb()({ eventType: 'DELETED', object: makeRs('u2', 'rs-b') })
      await vi.advanceTimersByTimeAsync(150)
      expect(spy.mock.calls.length).toBeGreaterThan(callsAfterWarmup)

      const nameFilters = store.filters
        .filter(f => f.key === NAME_KEY)
        .map(f => f.value)
      expect(nameFilters).toEqual(['rs-a'])
    })

    test('gate-flip race: first fire after sawFirstEvent flips is not blocked', async () => {
      // Order: events arrive BEFORE BULK_SYNC_END (gate still closed),
      // debouncer settles (100ms passes), then BULK_SYNC_END flips the gate.
      // At gate-flip the watch fires with already-settled debounced names.
      // previousNames is null at this point → guard must NOT block.
      const { store } = mountTracker()
      const spy = vi.spyOn(store, 'setKeyValues')

      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs-a') })
      await vi.advanceTimersByTimeAsync(150) // debouncer settles, but gate still false
      expect(spy.mock.calls.length).toBe(0) // gate-blocked

      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)
      expect(spy.mock.calls.length).toBeGreaterThan(0) // gate opened, guard did not block
      expect(store.filters.filter(f => f.key === NAME_KEY)).toHaveLength(1)
    })

    test('repeated zero-RS state does not re-invoke setKeyValues (sentinel path)', async () => {
      const { store } = mountTracker('c1', { namespace: 'ns', name: 'web' })
      const spy = vi.spyOn(store, 'setKeyValues')

      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' }) // zero RSes
      await vi.advanceTimersByTimeAsync(150)
      const callsAfterSentinel = spy.mock.calls.length
      expect(callsAfterSentinel).toBeGreaterThan(0)

      // A subsequent unrelated event that keeps the active set empty must not
      // re-invoke setKeyValues. (e.g. a dormant RS arriving — replicas=0 on both
      // spec and status so the union predicate excludes it from activeRsNames.)
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u1', 'rs-dormant', { specReplicas: 0, statusReplicas: 0 }),
      })
      await vi.advanceTimersByTimeAsync(150)
      expect(spy.mock.calls.length).toBe(callsAfterSentinel)
    })

    test('remount resets equality state — fresh subscription does not get blocked by stale previousNames', async () => {
      const { wrapper } = mountTracker()
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs-a') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)
      wrapper.unmount()

      // Fresh mount — different harness call index.
      const { store: store2 } = mountTracker('c1', { namespace: 'ns', name: 'web' })
      const spy2 = vi.spyOn(store2, 'setKeyValues')
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs-a') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)
      // The new mount must produce its own setKeyValues calls — module-scoped
      // previousNames in the OLD <script setup> instance is irrelevant.
      expect(spy2.mock.calls.length).toBeGreaterThan(0)
    })

    test('prop-change zero-RS → zero-RS rewrites sentinel with new deployment name', async () => {
      // Regression pin for the stale guard state after a prop change.
      // Two zero-active-RS deployments back-to-back: without the gate-state reset
      // on `!saw`, the stale `previousSaw=true` + `previousNames=∅` from web-v1
      // would match at gate-reopen for web-v2 and short-circuit the sentinel
      // rewrite, leaving the URL stamped with web-v1.
      const { deployment, store } = mountTracker('c1', { namespace: 'ns', name: 'web-v1' })

      // Warmup web-v1 with zero active RSes → sentinel uses web-v1.
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)
      expect(store.filters.find(f => f.key === NAME_KEY)?.value).toBe('web-v1')

      // Navigate to web-v2 (also zero active RSes).
      deployment.value = { namespace: 'ns', name: 'web-v2' }
      await nextTick()
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      await vi.advanceTimersByTimeAsync(150)

      // Sentinel must reflect the new deployment, not the stale one.
      expect(store.filters.find(f => f.key === NAME_KEY)?.value).toBe('web-v2')
    })
  })
})
