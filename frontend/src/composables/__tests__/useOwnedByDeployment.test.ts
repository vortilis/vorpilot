/**
 * useOwnedByDeployment.test.ts — Unit tests for useOwnedByDeployment composable.
 *
 * Covers: null-input guards, all event types (BULK_SYNC_START, ADDED, MODIFIED,
 * DELETED, ignored types), reconnect on stream end, cleanup on unmount, input
 * ref switching (cluster, deployment), and the Vue Set reactivity contract
 * (reassign-then-mutate triggers watchers; mutation alone does not).
 *
 * Harness strategy (two complementary approaches):
 *   - Event / request-shape tests: the composable inside a throwaway component
 *     (setupOwned → src/test/withSetup; the global afterEach unmounts it) +
 *     captured callbacks from the mocked watchResources.
 *   - Lifecycle tests: @vue/test-utils mount() wrapper so the real
 *     onUnmounted hook fires on wrapper.unmount(). effectScope() is NOT used
 *     because onUnmounted requires an active component instance at registration.
 */

import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { ref, watch, nextTick, defineComponent } from 'vue'
import { mount } from '@vue/test-utils'
import { useOwnedByDeployment, type DeploymentLike } from '@/composables/useOwnedByDeployment'
import { withSetup } from '@/test/withSetup'

/** useOwnedByDeployment in a mounted component, so its onUnmounted registers. */
function setupOwned(...args: Parameters<typeof useOwnedByDeployment>) {
  return withSetup(() => useOwnedByDeployment(...args)).result
}

vi.mock('@/services/scoutClient')
import { useScoutClient } from '@/services/scoutClient'

// =============================================================================
// Test helpers
// =============================================================================

/**
 * Default spec/status replicas = 1 so the ReplicaSet is considered "active"
 * (participates in activeRsNames). Tests that need a dormant historical RS
 * pass { specReplicas: 0, statusReplicas: 0 } explicitly.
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

type EventCb = (event: Record<string, unknown>) => void
type EndCb = (reason: string) => void

interface Harness {
  watchResources: ReturnType<typeof vi.fn>
  stopSpy: ReturnType<typeof vi.fn>
  getEventCb: () => EventCb
  getEndCb: () => EndCb
  getLastRequest: () => Record<string, unknown>
}

function makeHarness(): Harness {
  let capturedEvent: EventCb | null = null
  let capturedEnd: EndCb | null = null
  let lastRequest: Record<string, unknown> = {}
  const stopSpy = vi.fn()
  const watchResources = vi.fn((req: Record<string, unknown>, onEvent: EventCb, onEnd: EndCb) => {
    capturedEvent = onEvent
    capturedEnd = onEnd
    lastRequest = req
    return stopSpy
  })
  return {
    watchResources,
    stopSpy,
    getEventCb: () => capturedEvent!,
    getEndCb: () => capturedEnd!,
    getLastRequest: () => lastRequest,
  }
}

describe('useOwnedByDeployment', () => {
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

  // -----------------------------------------------------------------------
  // Null-input guards
  // -----------------------------------------------------------------------

  describe('null-input guards', () => {
    test('null clusterId → no subscription opened, rsUids is empty Set', () => {
      const { rsUids } = setupOwned(
        ref<string | null>(null),
        ref<DeploymentLike | null>({ namespace: 'a', name: 'x' }),
      )
      expect(h.watchResources).not.toHaveBeenCalled()
      expect(rsUids.value).toBeInstanceOf(Set)
      expect(rsUids.value.size).toBe(0)
    })

    test('empty clusterId → no subscription', () => {
      const { rsUids } = setupOwned(
        ref(''),
        ref<DeploymentLike | null>({ namespace: 'a', name: 'x' }),
      )
      expect(h.watchResources).not.toHaveBeenCalled()
      expect(rsUids.value.size).toBe(0)
    })

    test('null deployment → no subscription', () => {
      setupOwned(ref('c1'), ref<DeploymentLike | null>(null))
      expect(h.watchResources).not.toHaveBeenCalled()
    })

    test('deployment with empty name → no subscription', () => {
      setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'a', name: '' }),
      )
      expect(h.watchResources).not.toHaveBeenCalled()
    })

    test('deployment with empty namespace → no subscription', () => {
      setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: '', name: 'x' }),
      )
      expect(h.watchResources).not.toHaveBeenCalled()
    })

    test('becoming valid later opens subscription', async () => {
      const cid = ref<string | null>(null)
      const dep = ref<DeploymentLike | null>(null)
      setupOwned(cid, dep)
      expect(h.watchResources).not.toHaveBeenCalled()

      cid.value = 'c1'
      dep.value = { namespace: 'ns', name: 'd' }
      await nextTick()

      expect(h.watchResources).toHaveBeenCalledTimes(1)
    })
  })

  // -----------------------------------------------------------------------
  // Request shape
  // -----------------------------------------------------------------------

  describe('request shape', () => {
    test('uses replicasets resource type with owner-ref field selector', () => {
      setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'kube-system', name: 'nginx' }),
      )
      const req = h.getLastRequest()
      expect(req.resourceType).toBe('replicasets')
      expect(req.clusterId).toBe('c1')
      expect(req.namespace).toBe('kube-system')
      expect(req.fieldSelector).toBe(
        'metadata.ownerReferences[].name=nginx,metadata.ownerReferences[].kind=Deployment',
      )
      expect(req.includeObject).toBe(true)
      expect(req.includeTableCells).toBe(false)
    })
  })

  // -----------------------------------------------------------------------
  // Event handling (all branches of the event callback)
  // -----------------------------------------------------------------------

  describe('event handling', () => {
    test('BULK_SYNC_START resets rsUids to empty Set (and changes reference)', async () => {
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      expect(rsUids.value.size).toBe(1)

      const before = rsUids.value
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      await nextTick()

      expect(rsUids.value).not.toBe(before) // reference changed
      expect(rsUids.value.size).toBe(0)
    })

    test('BULK_SYNC flow: START → ADDED × N → END populates Set', () => {
      // Covers: "BULK_SYNC correctly populates initial Set".
      // Also validates that BULK_SYNC_END is a true no-op (membership established
      // by the ADDED events alone).
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )

      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs-old') })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u2', 'rs-new') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })

      expect(rsUids.value.size).toBe(2)
      expect(rsUids.value.has('u1')).toBe(true)
      expect(rsUids.value.has('u2')).toBe(true)
    })

    test('BULK_SYNC mid-stream (resync) drops old UIDs before repopulating', () => {
      // After a reconnect, Scout may send another BULK_SYNC_START to replace
      // the state. Old UIDs must be cleared before the new ADDED events land.
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )

      h.getEventCb()({ eventType: 'ADDED', object: makeRs('old-1', 'rs-old-1') })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('old-2', 'rs-old-2') })
      expect(rsUids.value.size).toBe(2)

      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      expect(rsUids.value.size).toBe(0)

      h.getEventCb()({ eventType: 'ADDED', object: makeRs('new-1', 'rs-new-1') })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })

      expect(rsUids.value.has('old-1')).toBe(false)
      expect(rsUids.value.has('old-2')).toBe(false)
      expect(rsUids.value.has('new-1')).toBe(true)
      expect(rsUids.value.size).toBe(1)
    })

    test('ADDED adds uid to Set', () => {
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      expect(rsUids.value.has('u1')).toBe(true)
      expect(rsUids.value.size).toBe(1)
    })

    test('ADDED duplicate is idempotent on membership (still reassigns)', () => {
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      const first = rsUids.value
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      expect(rsUids.value.size).toBe(1)
      expect(rsUids.value).not.toBe(first) // reassigned even on idempotent path
    })

    test('MODIFIED with unknown uid adds it (reconnect case)', () => {
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'MODIFIED', object: makeRs('u1', 'rs1') })
      expect(rsUids.value.has('u1')).toBe(true)
    })

    test('MODIFIED with known uid keeps membership', () => {
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      h.getEventCb()({ eventType: 'MODIFIED', object: makeRs('u1', 'rs1') })
      expect(rsUids.value.size).toBe(1)
    })

    test('DELETED removes uid', () => {
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u2', 'rs2') })
      expect(rsUids.value.size).toBe(2)

      h.getEventCb()({ eventType: 'DELETED', object: makeRs('u1', 'rs1') })
      expect(rsUids.value.has('u1')).toBe(false)
      expect(rsUids.value.has('u2')).toBe(true)
      expect(rsUids.value.size).toBe(1)
    })

    test('DELETED with unknown uid is no-op and does not reassign', () => {
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      const before = rsUids.value
      h.getEventCb()({ eventType: 'DELETED', object: makeRs('u999', 'x') })
      expect(rsUids.value).toBe(before) // same reference — no pointless reassign
      expect(rsUids.value.size).toBe(1)
    })

    test('event without object is ignored', () => {
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED' })
      expect(rsUids.value.size).toBe(0)
    })

    test('event with object but no uid is ignored', () => {
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: { metadata: { name: 'x' } } })
      expect(rsUids.value.size).toBe(0)
    })

    test.each([
      ['BULK_SYNC_END'],
      ['HEARTBEAT'],
      ['TABLE_DEFINITION'],
      ['METRICS_UPDATE'],
      ['RECONNECTED'],
      ['STATE_UPDATE'],
      ['METRICS_DEGRADED'],
      ['METRICS_RESTORED'],
      ['SUBSCRIPTION_CLOSED'],
      ['ERROR'],
      ['UNKNOWN_FUTURE_EVENT_TYPE'],
    ])('%s event is ignored (no membership change, no reassign)', (eventType) => {
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      const before = rsUids.value

      h.getEventCb()({ eventType, object: makeRs('u2', 'rs2') })

      expect(rsUids.value).toBe(before)
      expect(rsUids.value.size).toBe(1)
    })

    test('reassign-then-mutate fires Vue watchers (reactivity contract)', async () => {
      // Load-bearing test: fails if anyone "optimises" to rsUids.value.add(uid).
      const { rsUids } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      const spy = vi.fn()
      watch(rsUids, spy)

      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      await nextTick()
      expect(spy).toHaveBeenCalledTimes(1)

      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u2', 'rs2') })
      await nextTick()
      expect(spy).toHaveBeenCalledTimes(2)

      h.getEventCb()({ eventType: 'DELETED', object: makeRs('u1', 'rs1') })
      await nextTick()
      expect(spy).toHaveBeenCalledTimes(3)
    })
  })

  // -----------------------------------------------------------------------
  // Lifecycle — uses mount() wrapper so onUnmounted fires on unmount().
  // effectScope() is NOT used here: onUnmounted requires an active component
  // instance at registration and would be a no-op inside a bare effectScope.
  // -----------------------------------------------------------------------

  /**
   * Mount useOwnedByDeployment inside a disposable component so that
   * `onUnmounted` fires on `wrapper.unmount()` and real `watch` + `nextTick`
   * work. Returns the mount wrapper, the reactive inputs (mutated from
   * tests), and the composable's return value.
   */
  function mountComposable(
    initialClusterId: string | null = 'c1',
    initialDeployment: DeploymentLike | null = { namespace: 'ns', name: 'd' },
  ) {
    const cid = ref<string | null>(initialClusterId)
    const dep = ref<DeploymentLike | null>(initialDeployment)
    let api!: ReturnType<typeof useOwnedByDeployment>

    const Wrapper = defineComponent({
      setup() {
        api = useOwnedByDeployment(cid, dep)
        return () => null
      },
    })

    const wrapper = mount(Wrapper)
    return { wrapper, cid, dep, api }
  }

  describe('lifecycle', () => {
    test('unmount calls stopStream and resets rsUids', () => {
      const { wrapper, api } = mountComposable()

      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      expect(api.rsUids.value.size).toBe(1)

      wrapper.unmount() // fires onUnmounted → stop()

      expect(h.stopSpy).toHaveBeenCalled()
      expect(api.rsUids.value.size).toBe(0)
    })

    test('unmount with no active stream (null inputs) is safe', () => {
      // Composable mounted with invalid inputs — watchResources never called,
      // stopStream is null. unmount() must not throw.
      const { wrapper } = mountComposable(null, null)
      expect(h.watchResources).not.toHaveBeenCalled()

      expect(() => wrapper.unmount()).not.toThrow()
      expect(h.stopSpy).not.toHaveBeenCalled()
    })

    test('changing clusterId stops old stream and starts new one', async () => {
      const { cid } = mountComposable()
      expect(h.watchResources).toHaveBeenCalledTimes(1)

      cid.value = 'c2'
      await nextTick()

      expect(h.stopSpy).toHaveBeenCalledTimes(1)
      expect(h.watchResources).toHaveBeenCalledTimes(2)
      const req = h.getLastRequest()
      expect(req.clusterId).toBe('c2')
    })

    test('changing deployment stops old stream and starts new one', async () => {
      const { dep } = mountComposable('c1', { namespace: 'ns', name: 'd1' })

      dep.value = { namespace: 'ns', name: 'd2' }
      await nextTick()

      expect(h.stopSpy).toHaveBeenCalledTimes(1)
      expect(h.watchResources).toHaveBeenCalledTimes(2)
      const req = h.getLastRequest()
      expect(req.fieldSelector).toBe(
        'metadata.ownerReferences[].name=d2,metadata.ownerReferences[].kind=Deployment',
      )
    })

    test('mutating deployment.name in place triggers stop→start', async () => {
      const { dep } = mountComposable('c1', { namespace: 'ns', name: 'd1' })
      expect(h.watchResources).toHaveBeenCalledTimes(1)

      // In-place mutation. Watch source is `computed(() => dep.value?.name)`,
      // which tracks reactive property access on the object inside ref()
      // (Vue 3 auto deep-reactive transform). Restart still fires (the
      // identity-keyed watch retained name/namespace reactivity).
      dep.value!.name = 'd2'
      await nextTick()

      expect(h.watchResources).toHaveBeenCalledTimes(2)
      expect(h.getLastRequest().fieldSelector).toBe(
        'metadata.ownerReferences[].name=d2,metadata.ownerReferences[].kind=Deployment',
      )
    })

    test('mutating deployment.namespace in place triggers stop→start', async () => {
      // Companion to the .name in-place test: identity-keyed
      // watch on namespace must keep firing when the field mutates in place.
      const { dep } = mountComposable('c1', { namespace: 'ns1', name: 'd1' })
      expect(h.watchResources).toHaveBeenCalledTimes(1)

      dep.value!.namespace = 'ns2'
      await nextTick()

      expect(h.watchResources).toHaveBeenCalledTimes(2)
      expect(h.getLastRequest().namespace).toBe('ns2')
    })

    test('mutating deployment.status in place does NOT trigger restart', async () => {
      // Regression pin for the Wails desktop subscription-thrash cycle: prior
      // `deep: true` watch fired on every status mutation Scout delivered as
      // it enriched the deployment object on each pod event. Identity-keyed
      // watch must ignore status churn — RS subscription identity does not
      // depend on deployment status.
      const dep = ref<DeploymentLike & { status?: Record<string, unknown> }>({
        namespace: 'ns',
        name: 'd1',
        status: { replicas: 1 },
      })
      const Wrapper = defineComponent({
        setup() {
          useOwnedByDeployment(ref<string | null>('c1'), dep as unknown as typeof dep & { value: DeploymentLike | null })
          return () => null
        },
      })
      mount(Wrapper)
      expect(h.watchResources).toHaveBeenCalledTimes(1)

      // Simulate Scout pushing MODIFIED events that bump status fields.
      dep.value.status = { replicas: 2 }
      await nextTick()
      dep.value.status = { replicas: 3, observedGeneration: 5 }
      await nextTick()
      ;(dep.value.status as Record<string, unknown>).conditions = [{ type: 'Available', status: 'True' }]
      await nextTick()

      // Only the immediate-mount call. No restart on any status mutation.
      expect(h.watchResources).toHaveBeenCalledTimes(1)
      expect(h.stopSpy).not.toHaveBeenCalled()
    })

    test('mutating deployment.spec in place does NOT trigger restart', async () => {
      // Companion to status mutation test: spec churn (replica count changes
      // from rollout, paused flag flips, strategy updates) must not restart
      // the RS subscription — identity-keyed watch.
      const dep = ref<DeploymentLike & { spec?: Record<string, unknown> }>({
        namespace: 'ns',
        name: 'd1',
        spec: { replicas: 3 },
      })
      const Wrapper = defineComponent({
        setup() {
          useOwnedByDeployment(ref<string | null>('c1'), dep as unknown as typeof dep & { value: DeploymentLike | null })
          return () => null
        },
      })
      mount(Wrapper)
      expect(h.watchResources).toHaveBeenCalledTimes(1)

      dep.value.spec = { replicas: 5 }
      await nextTick()
      ;(dep.value.spec as Record<string, unknown>).paused = true
      await nextTick()

      expect(h.watchResources).toHaveBeenCalledTimes(1)
      expect(h.stopSpy).not.toHaveBeenCalled()
    })

    test('switching to invalid inputs stops the stream without restarting', async () => {
      const { cid, api } = mountComposable()
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })

      cid.value = null
      await nextTick()

      expect(h.stopSpy).toHaveBeenCalledTimes(1)
      expect(h.watchResources).toHaveBeenCalledTimes(1) // no restart
      expect(api.rsUids.value.size).toBe(0)
    })

    test('stale event after stop is ignored (generation guard)', async () => {
      const { dep, api } = mountComposable()
      const staleCb = h.getEventCb()

      // Switch deployment — bumps subscriptionGen, old callback is stale.
      dep.value = { namespace: 'ns', name: 'd2' }
      await nextTick()

      staleCb({ eventType: 'ADDED', object: makeRs('ghost', 'ghost-rs') })

      expect(api.rsUids.value.has('ghost')).toBe(false)
    })
  })

  describe('reconnect', () => {
    test('stream end schedules 2s reconnect', () => {
      mountComposable()
      expect(h.watchResources).toHaveBeenCalledTimes(1)

      h.getEndCb()('error')
      expect(h.watchResources).toHaveBeenCalledTimes(1) // not yet

      vi.advanceTimersByTime(1999)
      expect(h.watchResources).toHaveBeenCalledTimes(1) // still waiting

      vi.advanceTimersByTime(1)
      expect(h.watchResources).toHaveBeenCalledTimes(2) // reconnected at 2000 ms
    })

    test('reconnect is cancelled if unmounted during the 2s window', () => {
      const { wrapper } = mountComposable()

      h.getEndCb()('closed')
      wrapper.unmount() // unmount during reconnect window

      vi.advanceTimersByTime(2000)
      expect(h.watchResources).toHaveBeenCalledTimes(1) // no reconnect
    })

    test('reconnect is cancelled if inputs change during the 2s window', async () => {
      const { dep } = mountComposable()

      h.getEndCb()('error')

      dep.value = { namespace: 'ns', name: 'd2' }
      await nextTick()
      // input change triggers stop→start, so watchResources is now called twice

      vi.advanceTimersByTime(2000)
      // reconnect from the original stream's onEnd must NOT fire a 3rd call
      expect(h.watchResources).toHaveBeenCalledTimes(2)
    })

    test('stale onEnd (gen mismatch) is ignored', async () => {
      const { dep } = mountComposable()
      const staleEnd = h.getEndCb()

      dep.value = { namespace: 'ns', name: 'd2' }
      await nextTick()

      staleEnd('error') // from the old subscription
      vi.advanceTimersByTime(2000)

      expect(h.watchResources).toHaveBeenCalledTimes(2) // no phantom 3rd call
    })
  })

  // -----------------------------------------------------------------------
  // rsNames + sawFirstEvent
  // -----------------------------------------------------------------------
  //
  // Covers the extended return surface:
  //   - rsNames lockstep with rsUids on ADDED / MODIFIED / DELETED / BULK_SYNC_START
  //   - sawFirstEvent initial false; flips true ONLY on BULK_SYNC_END
  //   - reset in start() / stop()
  //   - reconnect re-closes and re-opens the gate
  //   - ignored event types never flip the gate

  describe('rsNames lockstep with rsUids', () => {
    test('ADDED updates both rsUids and rsNames', () => {
      const { rsUids, rsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      expect(rsUids.value.has('u1')).toBe(true)
      expect(rsNames.value.has('rs1')).toBe(true)
    })

    test('MODIFIED updates both Sets (reconnect-style add)', () => {
      const { rsUids, rsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'MODIFIED', object: makeRs('u1', 'rs1') })
      expect(rsUids.value.has('u1')).toBe(true)
      expect(rsNames.value.has('rs1')).toBe(true)
    })

    test('DELETED removes from both Sets', () => {
      const { rsUids, rsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u2', 'rs2') })
      expect(rsUids.value.size).toBe(2)
      expect(rsNames.value.size).toBe(2)

      h.getEventCb()({ eventType: 'DELETED', object: makeRs('u1', 'rs1') })
      expect(rsUids.value.has('u1')).toBe(false)
      expect(rsNames.value.has('rs1')).toBe(false)
      expect(rsUids.value.size).toBe(1)
      expect(rsNames.value.size).toBe(1)
    })

    test('event with uid but no metadata.name updates rsUids but NOT rsNames', () => {
      const { rsUids, rsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      // K8s objects always have name in practice; defensive test for the guard.
      h.getEventCb()({ eventType: 'ADDED', object: { metadata: { uid: 'u1' } } })
      expect(rsUids.value.has('u1')).toBe(true)
      expect(rsNames.value.size).toBe(0)
    })

    test('BULK_SYNC_START clears both Sets', async () => {
      const { rsUids, rsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      expect(rsUids.value.size).toBe(1)
      expect(rsNames.value.size).toBe(1)

      const beforeUids = rsUids.value
      const beforeNames = rsNames.value
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      await nextTick()

      expect(rsUids.value).not.toBe(beforeUids)
      expect(rsNames.value).not.toBe(beforeNames)
      expect(rsUids.value.size).toBe(0)
      expect(rsNames.value.size).toBe(0)
    })

    test('DELETED with name not in rsNames leaves rsNames untouched (guard)', () => {
      const { rsUids, rsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      const beforeNames = rsNames.value

      // Inject a DELETED whose uid IS in rsUids but whose name is NOT in rsNames
      // (constructed scenario — in practice DELETED name matches the ADDED name).
      h.getEventCb()({ eventType: 'DELETED', object: { metadata: { uid: 'u1', name: 'some-other-name' } } })
      expect(rsUids.value.has('u1')).toBe(false)
      // rsNames reference unchanged because the has(name) guard short-circuited.
      expect(rsNames.value).toBe(beforeNames)
    })
  })

  describe('sawFirstEvent gate semantics', () => {
    test('initial false immediately after start()', () => {
      const { sawFirstEvent } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      expect(sawFirstEvent.value).toBe(false)
    })

    test('stays false on BULK_SYNC_START', () => {
      const { sawFirstEvent } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      expect(sawFirstEvent.value).toBe(false)
    })

    test('stays false on ADDED/MODIFIED/DELETED before BULK_SYNC_END', () => {
      const { sawFirstEvent } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      h.getEventCb()({ eventType: 'MODIFIED', object: makeRs('u1', 'rs1') })
      h.getEventCb()({ eventType: 'DELETED', object: makeRs('u1', 'rs1') })
      expect(sawFirstEvent.value).toBe(false)
    })

    test('flips true ONLY on BULK_SYNC_END', () => {
      const { sawFirstEvent } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      expect(sawFirstEvent.value).toBe(false)

      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      expect(sawFirstEvent.value).toBe(true)
    })

    test('flips true on BULK_SYNC_END even with zero ADDED (zero-RS Deployment)', () => {
      const { sawFirstEvent, rsUids, rsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      expect(sawFirstEvent.value).toBe(true)
      expect(rsUids.value.size).toBe(0)
      expect(rsNames.value.size).toBe(0)
    })

    test('stays true on post-sync MODIFIED/DELETED', () => {
      const { sawFirstEvent } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      expect(sawFirstEvent.value).toBe(true)

      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      h.getEventCb()({ eventType: 'MODIFIED', object: makeRs('u1', 'rs1') })
      h.getEventCb()({ eventType: 'DELETED', object: makeRs('u1', 'rs1') })
      expect(sawFirstEvent.value).toBe(true)
    })

    test('start() re-opening (input change) resets sawFirstEvent to false', async () => {
      const cid = ref('c1')
      const dep = ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' })
      const { sawFirstEvent } = setupOwned(cid, dep)

      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      expect(sawFirstEvent.value).toBe(true)

      cid.value = 'c2'
      await nextTick()
      expect(sawFirstEvent.value).toBe(false)
    })

    test('stop() (unmount) resets sawFirstEvent to false', () => {
      const { wrapper, api } = mountComposable()
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      expect(api.sawFirstEvent.value).toBe(true)

      wrapper.unmount()
      expect(api.sawFirstEvent.value).toBe(false)
    })

    test('reconnect: gate resets on stream end, re-opens on next BULK_SYNC_END', () => {
      const { api } = mountComposable()
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      expect(api.sawFirstEvent.value).toBe(true)

      // Stream ends; after 2s auto-reconnect fires, which stops then starts again.
      h.getEndCb()('error')
      vi.advanceTimersByTime(2000)
      expect(h.watchResources).toHaveBeenCalledTimes(2) // reconnected
      expect(api.sawFirstEvent.value).toBe(false) // warmup window

      // Reconnected stream's BULK_SYNC_END flips it back.
      h.getEventCb()({ eventType: 'BULK_SYNC_END' })
      expect(api.sawFirstEvent.value).toBe(true)
    })

    test.each([
      ['HEARTBEAT'],
      ['RECONNECTED'],
      ['METRICS_UPDATE'],
      ['TABLE_DEFINITION'],
      ['STATE_UPDATE'],
      ['METRICS_DEGRADED'],
      ['METRICS_RESTORED'],
      ['SUBSCRIPTION_CLOSED'],
      ['ERROR'],
    ])('%s event does NOT flip sawFirstEvent', (eventType) => {
      const { sawFirstEvent } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType })
      expect(sawFirstEvent.value).toBe(false)
    })
  })

  // -----------------------------------------------------------------------
  // activeRsNames — union predicate (spec.replicas > 0 || status.replicas > 0)
  // -----------------------------------------------------------------------

  describe('activeRsNames', () => {
    test('includes RS with spec>0 AND status>0 (fully live)', () => {
      const { activeRsNames, rsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u1', 'rs-live', { specReplicas: 3, statusReplicas: 3 }),
      })
      expect(rsNames.value).toEqual(new Set(['rs-live']))
      expect(activeRsNames.value).toEqual(new Set(['rs-live']))
    })

    test('includes RS with spec>0 AND status=0 (scale-up warmup)', () => {
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u1', 'rs-warmup', { specReplicas: 2, statusReplicas: 0 }),
      })
      expect(activeRsNames.value).toEqual(new Set(['rs-warmup']))
    })

    test('includes RS with spec=0 AND status>0 (scale-down drain)', () => {
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u1', 'rs-drain', { specReplicas: 0, statusReplicas: 1 }),
      })
      expect(activeRsNames.value).toEqual(new Set(['rs-drain']))
    })

    test('excludes RS with spec=0 AND status=0 (historical dormant)', () => {
      const { activeRsNames, rsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u1', 'rs-dormant', { specReplicas: 0, statusReplicas: 0 }),
      })
      expect(rsNames.value).toEqual(new Set(['rs-dormant']))
      expect(activeRsNames.value).toEqual(new Set())
    })

    test('excludes RS with undefined replica fields (defensive default)', () => {
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      // Bare object — no spec/status at all.
      h.getEventCb()({
        eventType: 'ADDED',
        object: { metadata: { uid: 'u1', name: 'rs-unknown' } },
      })
      expect(activeRsNames.value).toEqual(new Set())
    })

    test('sticky: MODIFIED scaling DOWN to spec=0 status=0 KEEPS activeRsNames (drain race)', () => {
      // Regression pin: during rollout there is a pod-drain window where
      // status.replicas drops to 0 momentarily while terminating pods are
      // still observable. Dropping the RS from the filter at that instant
      // hides its terminating pods in the UI. Sticky wasActive bit keeps
      // the RS in activeRsNames until explicit DELETED.
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u1', 'rs', { specReplicas: 1, statusReplicas: 1 }),
      })
      expect(activeRsNames.value.has('rs')).toBe(true)

      h.getEventCb()({
        eventType: 'MODIFIED',
        object: makeRs('u1', 'rs', { specReplicas: 0, statusReplicas: 0 }),
      })
      // Sticky: still present — waiting for DELETED.
      expect(activeRsNames.value.has('rs')).toBe(true)

      h.getEventCb()({
        eventType: 'DELETED',
        object: makeRs('u1', 'rs', { specReplicas: 0, statusReplicas: 0 }),
      })
      expect(activeRsNames.value.has('rs')).toBe(false)
    })

    test('MODIFIED scaling UP from spec=0 status=0 adds to activeRsNames', () => {
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u1', 'rs', { specReplicas: 0, statusReplicas: 0 }),
      })
      expect(activeRsNames.value.has('rs')).toBe(false)

      h.getEventCb()({
        eventType: 'MODIFIED',
        object: makeRs('u1', 'rs', { specReplicas: 2, statusReplicas: 0 }),
      })
      expect(activeRsNames.value.has('rs')).toBe(true)
    })

    test('DELETED removes RS from activeRsNames regardless of last-known replicas', () => {
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u1', 'rs', { specReplicas: 3, statusReplicas: 3 }),
      })
      expect(activeRsNames.value.has('rs')).toBe(true)

      h.getEventCb()({
        eventType: 'DELETED',
        object: makeRs('u1', 'rs', { specReplicas: 3, statusReplicas: 3 }),
      })
      expect(activeRsNames.value.has('rs')).toBe(false)
    })

    test('rolling update mix: new RS (spec>0,status=0) + old RS (spec=0,status=1) → both active', () => {
      const { activeRsNames, rsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u-new', 'rs-new', { specReplicas: 3, statusReplicas: 0 }),
      })
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u-old', 'rs-old', { specReplicas: 0, statusReplicas: 1 }),
      })
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u-dormant', 'rs-dormant', { specReplicas: 0, statusReplicas: 0 }),
      })
      expect(rsNames.value).toEqual(new Set(['rs-new', 'rs-old', 'rs-dormant']))
      expect(activeRsNames.value).toEqual(new Set(['rs-new', 'rs-old']))
    })

    test('BULK_SYNC_START clears activeRsNames', () => {
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      expect(activeRsNames.value.size).toBe(1)

      h.getEventCb()({ eventType: 'BULK_SYNC_START' })
      expect(activeRsNames.value.size).toBe(0)
    })

    // --- reference-identity memoization contract -------------
    // The memo returns the SAME Set reference when the projected active-name
    // set is unchanged (no-op tick), and a NEW reference on a genuine change.
    // Compare on identity (.toBe / .not.toBe), not content.

    test('memo: duplicate ADDED of an active RS returns the SAME activeRsNames reference', () => {
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      const before = activeRsNames.value
      // Duplicate ADDED — same uid, same name, same replica counts.
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      expect(activeRsNames.value).toBe(before) // no-op tick → reference preserved
    })

    test('memo: no-op MODIFIED (status 2→3) of an already-active RS keeps the SAME reference', () => {
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u1', 'rs1', { specReplicas: 3, statusReplicas: 2 }),
      })
      const before = activeRsNames.value
      // Replica count changes but the RS was already active → name set is
      // identical → memo returns the prior reference (a no-op tick).
      h.getEventCb()({
        eventType: 'MODIFIED',
        object: makeRs('u1', 'rs1', { specReplicas: 3, statusReplicas: 3 }),
      })
      expect(activeRsNames.value).toBe(before)
    })

    test('memo: genuine scale-up from 0/0 (dormant→active) yields a NEW reference with correct membership', () => {
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      // Starts dormant — NOT in activeRsNames.
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u1', 'rs1', { specReplicas: 0, statusReplicas: 0 }),
      })
      const before = activeRsNames.value
      expect(before.has('rs1')).toBe(false)
      // Scale up → wasActive flips → name set genuinely changes.
      h.getEventCb()({
        eventType: 'MODIFIED',
        object: makeRs('u1', 'rs1', { specReplicas: 2, statusReplicas: 0 }),
      })
      expect(activeRsNames.value).not.toBe(before) // genuine change → new reference
      expect(activeRsNames.value.has('rs1')).toBe(true)
    })

    test('memo: DELETED of an active RS yields a NEW reference and drops the name', () => {
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u1', 'rs1', { specReplicas: 3, statusReplicas: 3 }),
      })
      const before = activeRsNames.value
      expect(before.has('rs1')).toBe(true)
      h.getEventCb()({
        eventType: 'DELETED',
        object: makeRs('u1', 'rs1', { specReplicas: 3, statusReplicas: 3 }),
      })
      expect(activeRsNames.value).not.toBe(before) // membership change → new reference
      expect(activeRsNames.value.has('rs1')).toBe(false)
    })

    // --- comparator + dormant-flip + closure-cache edges -----
    // These cover the three non-trivial branches the four baseline cases do not
    // exercise: the equal-size-but-different-membership false-equal guard
    // (the comparator's membership loop — a silent
    // regression risk), a dormant→active flip while another RS stays active
    // (in a multi-RS set), and the per-instance prevActive
    // closure not leaking a stale reference across a stop()/start() reset.

    test('memo: equal-size membership swap yields a NEW reference (false-equal guard)', () => {
      // Two active RSes (size 2). One is DELETED and, in the same observed
      // window, a previously-dormant RS scales up — the set stays size 2 but
      // its membership differs. The size-check-first comparator would wrongly
      // short-circuit if it stopped at .size; the membership loop must
      // catch the swap and force a new reference. Without this, a rolling
      // update that swaps one active RS for another at constant cardinality
      // would silently suppress the tick.
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      // rs1 active, rs2 dormant → active set { rs1 } (size 1).
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u2', 'rs2', { specReplicas: 0, statusReplicas: 0 }),
      })
      // Flip rs2 active too → active set { rs1, rs2 } (size 2).
      h.getEventCb()({
        eventType: 'MODIFIED',
        object: makeRs('u2', 'rs2', { specReplicas: 1, statusReplicas: 1 }),
      })
      const before = activeRsNames.value
      expect(before).toEqual(new Set(['rs1', 'rs2']))

      // Delete rs1 and bring in a brand-new rs3 active → active set
      // { rs2, rs3 } — STILL size 2, but membership differs from { rs1, rs2 }.
      h.getEventCb()({ eventType: 'DELETED', object: makeRs('u1', 'rs1') })
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u3', 'rs3') })

      const after = activeRsNames.value
      expect(after).not.toBe(before) // equal size, different members → new ref
      expect(after).toEqual(new Set(['rs2', 'rs3']))
    })

    test('memo: dormant RS flipping wasActive ticks while a sibling stays active', () => {
      // Multi-RS context: rs1 is already active and must
      // remain; rs2 starts dormant. When rs2 flips active the projected set
      // grows { rs1 } → { rs1, rs2 } and MUST yield a new reference — the memo
      // must not anchor on the still-present rs1 and suppress the change.
      const { activeRsNames } = setupOwned(
        ref('c1'),
        ref<DeploymentLike | null>({ namespace: 'ns', name: 'd' }),
      )
      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      h.getEventCb()({
        eventType: 'ADDED',
        object: makeRs('u2', 'rs2', { specReplicas: 0, statusReplicas: 0 }),
      })
      const before = activeRsNames.value
      expect(before).toEqual(new Set(['rs1']))

      h.getEventCb()({
        eventType: 'MODIFIED',
        object: makeRs('u2', 'rs2', { specReplicas: 2, statusReplicas: 0 }),
      })
      const after = activeRsNames.value
      expect(after).not.toBe(before) // sibling flip → genuine change → new ref
      expect(after).toEqual(new Set(['rs1', 'rs2']))
    })

    test('memo: prevActive closure does not leak a stale reference across stop()/start()', () => {
      // The prevActive cache is closure-scoped per composable instance and
      // survives a stop()/start() reset (it is NOT cleared on restart — only
      // rsReplicasByUid is). After a restart that repopulates with the SAME
      // name set, the memo must still return a coherent reference (content
      // equal to the pre-restart set) and a genuine post-restart change must
      // still produce a NEW reference — proving the cache tracks the live
      // reducer state, not a frozen pre-restart snapshot.
      const { api, dep } = mountComposable('c1', { namespace: 'ns', name: 'd' })
      const { activeRsNames } = api

      h.getEventCb()({ eventType: 'ADDED', object: makeRs('u1', 'rs1') })
      const beforeRestart = activeRsNames.value
      expect(beforeRestart).toEqual(new Set(['rs1']))

      // Identity-keyed restart (new deployment name) → stop()+start() resets
      // rsReplicasByUid to empty; the watchResources mock re-captures a fresh
      // event callback.
      dep.value = { namespace: 'ns', name: 'd2' }
      return nextTick().then(() => {
        // After reset the reducer is empty → projected set is empty and differs
        // from the cached { rs1 }, so a fresh empty Set is returned.
        const afterReset = activeRsNames.value
        expect(afterReset).not.toBe(beforeRestart)
        expect(afterReset.size).toBe(0)

        // Repopulate with the same name post-restart → genuine change off the
        // empty set → new reference, correct membership (no stale carryover).
        h.getEventCb()({ eventType: 'ADDED', object: makeRs('u9', 'rs1') })
        const afterRepopulate = activeRsNames.value
        expect(afterRepopulate).not.toBe(afterReset)
        expect(afterRepopulate).toEqual(new Set(['rs1']))
      })
    })
  })
})

