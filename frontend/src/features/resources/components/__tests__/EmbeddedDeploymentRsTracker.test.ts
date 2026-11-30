/**
 * EmbeddedDeploymentRsTracker.test.ts — Integration suite for the embedded
 * Deployment Pods owner-ref chain.
 *
 * Exercises the wrapper + composable end-to-end:
 *   <EmbeddedDeploymentRsTracker>
 *     └── default slot → <TestEmbeddedPodsChild> (drives useEmbeddedPods
 *                        with slot props forwarded as tracker inputs)
 *
 * Why a test-harness child instead of <EmbeddedPodsSection>?
 *   The production <EmbeddedPodsSection> pulls in ResourceTable + useRouter()
 *   + column-definition pipeline + buildDetailUrl — none of which contribute
 *   to the assertions we need (pods subscription request shape + restart
 *   counts). A minimal test-harness child that reads slot props and passes
 *   them to a test spy is enough. The child below does
 *   exactly that: it mounts useEmbeddedPods with `activeRsNames` /
 *   `sawFirstEvent` forwarded in getter form, mirroring the prop-flow in
 *   <EmbeddedPodsSection>.
 *
 * Harness discrimination pattern (extended from DeploymentRsTracker.test.ts):
 *   vi.mock('@/services/scoutClient') captures every watchResources call
 *   with its (request, onEvent, onEnd) triplet. The harness discriminates
 *   between resourceType 'replicasets' (RS subscription started by the
 *   tracker via useOwnedByDeployment) and 'pods' (pods subscription started
 *   by useEmbeddedPods inside the child component). Dedicated accessors
 *   (`getRsEventCb`, `getRsEndCb`, `getPodsEventCb`) encode the lane the
 *   test is driving, instead of relying on raw indices.
 *
 * Subscription-order invariant (guarded at harness level):
 *   Vue 3 <script setup> parent-then-child setup order ⇒ tracker runs first
 *   (RS call #0), then the slot renders the child which runs useEmbeddedPods
 *   (pods call #1). The harness records lane membership as each call comes
 *   in, so a future re-order surfaces as a clear mis-labelled-lane failure.
 *
 * Stop-spy semantics (load-bearing for the stream-end reconnect test):
 *   useOwnedByDeployment's end-callback at useOwnedByDeployment.ts:287-294
 *   nulls the LOCAL `stopStream` pointer and schedules setTimeout(start, 2000).
 *   It does NOT invoke the stop spy returned by watchResources. On reconnect,
 *   the next start() runs `stopStream?.()` which no-ops (pointer is null).
 *   Result: the ORIGINAL RS stop spy stays uninvoked across the end-cb path.
 *
 * File header scope: test harness + 12 integration tests.
 */

import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, ref, nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import EmbeddedDeploymentRsTracker from '../EmbeddedDeploymentRsTracker.vue'
import type { DeploymentLike } from '@/composables/useOwnedByDeployment'
import type { ParsedResource } from '@/composables/useResourceDetail'
import { useEmbeddedPods, type EmbeddedMode } from '@/composables/useEmbeddedPods'

vi.mock('@/services/scoutClient')
import { useScoutClient } from '@/services/scoutClient'

// =============================================================================
// Harness
// =============================================================================

type EventCb = (event: Record<string, unknown>) => void
type EndCb = (reason: string) => void
type Lane = 'replicasets' | 'pods'

interface CapturedCall {
  lane: Lane
  request: Record<string, unknown>
  onEvent: EventCb
  onEnd: EndCb
  stopSpy: ReturnType<typeof vi.fn>
}

interface Harness {
  watchResources: ReturnType<typeof vi.fn>
  stopSpies: ReturnType<typeof vi.fn>[]
  /** Raw call list (all lanes mixed) in arrival order. */
  calls: CapturedCall[]
  callCount: () => number
  /** RS-lane only. Indexed by RS restart #; most tests need i=0. */
  getRsEventCb: (i?: number) => EventCb
  getRsEndCb: (i?: number) => EndCb
  getRsRequest: (i?: number) => Record<string, unknown>
  /** Pods-lane only. Default: last captured pods call. */
  getPodsEventCb: (i?: number) => EventCb
  getPodsRequest: (i?: number) => Record<string, unknown>
  /** Counts per lane. */
  rsCallCount: () => number
  podsCallCount: () => number
}

function makeHarness(): Harness {
  const calls: CapturedCall[] = []
  const stopSpies: ReturnType<typeof vi.fn>[] = []
  const watchResources = vi.fn(
    (req: Record<string, unknown>, onEvent: EventCb, onEnd: EndCb) => {
      const lane = (req.resourceType as Lane) ?? 'pods'
      const stopSpy = vi.fn()
      calls.push({ lane, request: req, onEvent, onEnd, stopSpy })
      stopSpies.push(stopSpy)
      return stopSpy
    },
  )

  const rsCalls = () => calls.filter(c => c.lane === 'replicasets')
  const podsCalls = () => calls.filter(c => c.lane === 'pods')

  function pick<T>(list: T[], i?: number): T {
    const idx = i ?? list.length - 1
    if (idx < 0 || idx >= list.length) {
      throw new Error(
        `[harness] requested index ${idx} out of range (len=${list.length}); ` +
          `callCount=${calls.length}, lanes=[${calls.map(c => c.lane).join(',')}]`,
      )
    }
    return list[idx]!
  }

  return {
    watchResources,
    stopSpies,
    calls,
    callCount: () => calls.length,
    rsCallCount: () => rsCalls().length,
    podsCallCount: () => podsCalls().length,
    getRsEventCb: (i?: number) => pick(rsCalls(), i).onEvent,
    getRsEndCb: (i?: number) => pick(rsCalls(), i).onEnd,
    getRsRequest: (i?: number) => pick(rsCalls(), i).request,
    getPodsEventCb: (i?: number) => pick(podsCalls(), i).onEvent,
    getPodsRequest: (i?: number) => pick(podsCalls(), i).request,
  }
}

// =============================================================================
// Fixtures
// =============================================================================

/**
 * Build a minimal RS object suitable for feeding useOwnedByDeployment events.
 * Defaults specReplicas=1/statusReplicas=1 so the RS flips the sticky active
 * bit. Pass {specReplicas:0, statusReplicas:0} for a dormant historical RS.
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
 * Build a ParsedResource of kind Deployment — shape-equivalent to the fixture
 * used by useEmbeddedPods.test.ts (createDeployment). Shared here so the
 * tracker's `deployment` prop and the child's `resource` prop can be derived
 * from the same source object, mirroring GenericDetail.vue's lock-step flow.
 */
function makeDeploymentResource(namespace: string, name: string): ParsedResource {
  return {
    kind: 'Deployment',
    apiVersion: 'apps/v1',
    metadata: { name, namespace, uid: `uid-${namespace}-${name}`, resourceVersion: '1' },
    spec: {
      selector: { matchLabels: { app: name } },
      replicas: 1,
    } as Record<string, unknown>,
  } as ParsedResource
}

/**
 * Test-harness child: mounts useEmbeddedPods with tracker props forwarded as
 * getter-form options, mirroring <EmbeddedPodsSection>:89-98. Exposes only
 * the composable's side-effect surface (watchResources calls) — the actual
 * return values (rows/columns/etc.) are unused.
 *
 * Props:
 *   clusterId    — mirror EmbeddedPodsSection.props.clusterId (non-null)
 *   resource     — mirror EmbeddedPodsSection.props.resource (nullable in harness
 *                  for the dual-null test #5; production type is non-nullable)
 *   activeRsNames — tracker slot prop (undefined when deployment=null)
 *   sawFirstEvent — tracker slot prop
 */
const TestEmbeddedPodsChild = defineComponent({
  name: 'TestEmbeddedPodsChild',
  props: {
    clusterId: { type: String, required: true },
    resource: { type: Object as () => ParsedResource | null, default: null },
    activeRsNames: { type: Object as () => Set<string> | undefined, default: undefined },
    sawFirstEvent: { type: Boolean as unknown as () => boolean | undefined, default: undefined },
  },
  setup(props) {
    // Mirror EmbeddedPodsSection:74-76's effectiveMode getter. The getter
    // form keeps modeKey's watch reactive to props.resource identity
    // changes (needed for tests #5 / #7 where resource is swapped).
    const modeGetter = (): EmbeddedMode => {
      if (!props.resource) {
        // Null resource: mode carries a null resource; composable bails in
        // start() at `if (!res) return` (useEmbeddedPods.ts:233). Shape
        // lifted from useEmbeddedPods.test.ts:120.
        return { kind: 'workload', resource: null as unknown as ParsedResource }
      }
      return { kind: 'workload', resource: props.resource }
    }
    useEmbeddedPods({
      clusterId: () => props.clusterId,
      resource: () => props.resource,
      mode: modeGetter,
      activeRsNames: () => props.activeRsNames,
      sawFirstEvent: () => props.sawFirstEvent,
    })
    return () => h('div', { 'data-testid': 'embedded-pods-child' })
  },
})

/**
 * mountTree — top-level harness helper. Renders:
 *   <EmbeddedDeploymentRsTracker :cluster-id :deployment v-slot="slot">
 *     <TestEmbeddedPodsChild :cluster-id :resource :active-rs-names :saw-first-event />
 *   </EmbeddedDeploymentRsTracker>
 *
 * Parameters mirror production (clusterId + deployment drive the tracker;
 * resource drives the child's useEmbeddedPods). When `resource` is omitted
 * AND `deployment` is non-null, the child mounts with a resource derived
 * from deployment.namespace/deployment.name — matching GenericDetail.vue's
 * single-source flow where deploymentForTracker and props.resource come
 * from the same underlying object.
 *
 * Returns the wrapper plus mutable refs for prop mutation during tests.
 */
function mountTree(
  initialClusterId: string | null,
  initialDeployment: DeploymentLike | null,
  initialResource?: ParsedResource | null,
) {
  const clusterId = ref<string | null>(initialClusterId)
  const deployment = ref<DeploymentLike | null>(initialDeployment)
  // Default resource: derived from deployment when non-null; explicit null
  // passed through verbatim to exercise the pods-bailout path (test #5).
  const derived =
    initialResource === undefined
      ? initialDeployment
        ? makeDeploymentResource(initialDeployment.namespace, initialDeployment.name)
        : null
      : initialResource
  const resource = ref<ParsedResource | null>(derived)

  const Wrapper = defineComponent({
    setup() {
      return () =>
        h(
          EmbeddedDeploymentRsTracker,
          {
            clusterId: clusterId.value,
            deployment: deployment.value,
          },
          {
            // Slot scope: tracker exposes { activeRsNames, sawFirstEvent } as
            // plain (auto-unwrapped) values. We forward them into the child.
            default: (slotProps: { activeRsNames: Set<string>; sawFirstEvent: boolean }) => {
              // When deployment=null, the tracker's useOwnedByDeployment bails
              // and the refs stay at their initial empty-Set / false. We pass
              // undefined for both props so the child's useEmbeddedPods takes
              // the defensive path (no tracker inputs) — identical observable
              // shape as production where the tracker is simply not wrapping.
              // This keeps test #5's "no watchResources call at all" assertion
              // precise even though the slot itself renders.
              const depNull = deployment.value === null
              return h(TestEmbeddedPodsChild, {
                // Pass empty string when cluster is null — child's computed
                // bails at `if (!cid) return` (useEmbeddedPods.ts:222).
                clusterId: clusterId.value ?? '',
                resource: resource.value,
                activeRsNames: depNull ? undefined : slotProps.activeRsNames,
                sawFirstEvent: depNull ? undefined : slotProps.sawFirstEvent,
              })
            },
          },
        )
    },
  })

  const wrapper = mount(Wrapper)
  return { wrapper, clusterId, deployment, resource }
}

const NAME_EQ = 'metadata.ownerReferences[].name'
const KIND_EQ = 'metadata.ownerReferences[].kind'

function sentinelSelector(depName: string): string {
  return `${NAME_EQ}=${depName},${KIND_EQ}=Deployment`
}

function inRsSelector(sortedRsNames: string[]): string {
  return `${NAME_EQ} in (${sortedRsNames.join(',')}),${KIND_EQ}=ReplicaSet`
}

// Read a request field with the right type — keeps inline casts minimal.
function fieldSelectorOf(req: Record<string, unknown>): string {
  return req.fieldSelector as string
}

// Silence the one intentional console.warn inside useOwnedByDeployment's
// end-callback path (stream-end reconnect test). Re-raised as a real spy per-test when
// needed; otherwise vitest's default console passthrough is unchanged.
let warnSpy: ReturnType<typeof vi.spyOn> | null = null

// =============================================================================
// Tests
// =============================================================================

describe('EmbeddedDeploymentRsTracker integration', () => {
  let harness: Harness

  beforeEach(() => {
    vi.useFakeTimers()
    harness = makeHarness()
    vi.mocked(useScoutClient).mockReturnValue({
      watchResources: harness.watchResources,
    } as unknown as ReturnType<typeof useScoutClient>)
    warnSpy = null
  })

  afterEach(() => {
    vi.useRealTimers()
    warnSpy?.mockRestore()
    vi.restoreAllMocks()
  })

  // ---------------------------------------------------------------------------
  // #1: warmup-sentinel-on-mount
  // ---------------------------------------------------------------------------
  test('#1 warmup: both subs start with Deployment sentinel fieldSelector', () => {
    mountTree('c1', { namespace: 'ns', name: 'web' })

    // Subscription order invariant: RS first (tracker setup), pods second
    // (child setup inside slot). 2 calls total; no events fed yet.
    expect(harness.callCount()).toBe(2)
    expect(harness.rsCallCount()).toBe(1)
    expect(harness.podsCallCount()).toBe(1)

    const rsReq = harness.getRsRequest()
    expect(rsReq.resourceType).toBe('replicasets')
    expect(rsReq.clusterId).toBe('c1')
    expect(rsReq.namespace).toBe('ns')
    expect(fieldSelectorOf(rsReq)).toBe(sentinelSelector('web'))

    const podsReq = harness.getPodsRequest()
    expect(podsReq.resourceType).toBe('pods')
    expect(podsReq.clusterId).toBe('c1')
    expect(podsReq.namespace).toBe('ns')
    // Warmup: sawFirstEvent=false ⇒ sentinel.
    expect(fieldSelectorOf(podsReq)).toBe(sentinelSelector('web'))
    expect(podsReq.labelSelector).toBeUndefined()
  })

  // ---------------------------------------------------------------------------
  // #2: BULK_SYNC_END with active RSes → pods restart with in-form selector
  // ---------------------------------------------------------------------------
  test('#2 gate flip with active RSes: pods restart with alpha-sorted `in (...)` selector', async () => {
    mountTree('c1', { namespace: 'ns', name: 'web' })
    const rsEvent = harness.getRsEventCb()

    rsEvent({ eventType: 'BULK_SYNC_START' })
    // Order chosen to verify alpha-sort (feed b before a).
    rsEvent({ eventType: 'ADDED', object: makeRs('u-b', 'rs-b') })
    rsEvent({ eventType: 'ADDED', object: makeRs('u-a', 'rs-a') })
    // Warmup gate still closed — no pods restart yet (modeKey sig stays
    // `sentinel:false` until BULK_SYNC_END flips sawFirstEvent).
    await nextTick()
    expect(harness.podsCallCount()).toBe(1)

    rsEvent({ eventType: 'BULK_SYNC_END' })
    await nextTick()

    // Exactly one pods restart triggered by the modeKey transition.
    expect(harness.podsCallCount()).toBe(2)
    expect(harness.callCount()).toBe(3)

    const podsReq = harness.getPodsRequest()
    expect(fieldSelectorOf(podsReq)).toBe(inRsSelector(['rs-a', 'rs-b']))
  })

  // ---------------------------------------------------------------------------
  // #3: active-to-empty post-warmup → sentinel
  // ---------------------------------------------------------------------------
  test('#3 DELETED drops activeRsNames to empty ⇒ pods reverts to sentinel', async () => {
    mountTree('c1', { namespace: 'ns', name: 'web' })
    const rsEvent = harness.getRsEventCb()

    rsEvent({ eventType: 'BULK_SYNC_START' })
    rsEvent({ eventType: 'ADDED', object: makeRs('u-a', 'rs-a') })
    rsEvent({ eventType: 'BULK_SYNC_END' })
    await nextTick()
    // After first BULK_SYNC_END: pods restart with in-form selector.
    expect(harness.podsCallCount()).toBe(2)
    expect(fieldSelectorOf(harness.getPodsRequest())).toBe(inRsSelector(['rs-a']))

    // DELETED removes the RS entry entirely — activeRsNames drops to empty.
    // sawFirstEvent stays true (DELETED does not reset the gate). modeKey
    // transitions `:in:rs-a` → `:sentinel:true` ⇒ one more pods restart.
    rsEvent({ eventType: 'DELETED', object: makeRs('u-a', 'rs-a') })
    await nextTick()

    expect(harness.podsCallCount()).toBe(3)
    expect(harness.callCount()).toBe(4)
    expect(fieldSelectorOf(harness.getPodsRequest())).toBe(sentinelSelector('web'))
  })

  // ---------------------------------------------------------------------------
  // #4: rolling-update with sticky wasActive
  // ---------------------------------------------------------------------------
  test('#4 rolling update: old drained RS stays sticky-active; restart count ≤ 3', async () => {
    mountTree('c1', { namespace: 'ns', name: 'web' })
    const rsEvent = harness.getRsEventCb()

    rsEvent({ eventType: 'BULK_SYNC_START' })
    rsEvent({ eventType: 'ADDED', object: makeRs('u-old', 'rs-old', { specReplicas: 1, statusReplicas: 1 }) })
    rsEvent({ eventType: 'BULK_SYNC_END' })
    await nextTick()
    expect(harness.podsCallCount()).toBe(2)

    // Drain: spec=0/status=2 — status>0 still qualifies as active; even if
    // both dropped to 0, the sticky-wasActive bit preserves membership.
    rsEvent({
      eventType: 'MODIFIED',
      object: makeRs('u-old', 'rs-old', { specReplicas: 0, statusReplicas: 2 }),
    })
    // New RS enters: spec=1/status=0 — activeRsNames widens.
    rsEvent({
      eventType: 'ADDED',
      object: makeRs('u-new', 'rs-new', { specReplicas: 1, statusReplicas: 0 }),
    })
    await nextTick()

    // MODIFIED does NOT restart (wasActive sticky; modeKey sig unchanged at
    // `:in:rs-old`). ADDED rs-new widens the sig to `:in:rs-new,rs-old` →
    // one more pods restart. Total pods calls: 3.
    expect(harness.podsCallCount()).toBe(3)
    expect(fieldSelectorOf(harness.getPodsRequest())).toBe(inRsSelector(['rs-new', 'rs-old']))

    // Performance target: ≤ 3 restarts per
    // rollout event (initial sentinel → in-form on gate flip → widened in-form
    // on new RS ADDED). No per-event churn from MODIFIED / status flicker.
    expect(harness.podsCallCount()).toBeLessThanOrEqual(3)
  })

  // ---------------------------------------------------------------------------
  // #5: null-deployment-and-resource quiet mount
  // ---------------------------------------------------------------------------
  test('#5 null deployment + null resource: quiet mount, zero watchResources calls', async () => {
    const { deployment, resource } = mountTree('c1', null, null)
    await nextTick()

    // Both bailouts fire — no RS call (useOwnedByDeployment.ts:185), no pods
    // call (useEmbeddedPods.ts workload-mode null-resource guard). Precise
    // zero assertion: nothing else could be subscribing at this point.
    expect(harness.callCount()).toBe(0)

    // Lock-step prop flip: deployment + resource become non-null together
    // (mirrors GenericDetail.vue's single-source pattern where both derive
    // from the same Deployment manifest load).
    deployment.value = { namespace: 'ns', name: 'web' }
    resource.value = makeDeploymentResource('ns', 'web')
    await nextTick()

    // Both subscriptions start; both carry the warmup sentinel.
    expect(harness.callCount()).toBe(2)
    expect(harness.rsCallCount()).toBe(1)
    expect(harness.podsCallCount()).toBe(1)
    expect(fieldSelectorOf(harness.getRsRequest())).toBe(sentinelSelector('web'))
    expect(fieldSelectorOf(harness.getPodsRequest())).toBe(sentinelSelector('web'))
  })

  // ---------------------------------------------------------------------------
  // #6: cluster-switch restarts both subscriptions
  // ---------------------------------------------------------------------------
  test('#6 cluster switch: RS + pods both restart; pods reverts to warmup sentinel', async () => {
    const { clusterId } = mountTree('c1', { namespace: 'ns', name: 'web' })
    const rsEventC1 = harness.getRsEventCb()

    rsEventC1({ eventType: 'BULK_SYNC_START' })
    rsEventC1({ eventType: 'ADDED', object: makeRs('u1', 'rs-a') })
    rsEventC1({ eventType: 'BULK_SYNC_END' })
    await nextTick()
    expect(harness.callCount()).toBe(3) // RS:1 + pods:2 (sentinel + in-form)

    // Mutate cluster. useOwnedByDeployment's deep watcher on [cid, dep] fires
    // stop()+start() (stopSpies[0] called explicitly). The tracker's slot
    // refs reset (rsNames empty, sawFirstEvent=false) ⇒ child modeKey sig
    // flips back to `:sentinel:false` ⇒ pods restart with the c2 sentinel.
    clusterId.value = 'c2'
    await nextTick()

    // Explicit stop via stop() in start() for RS; pods-side also stops via
    // useEmbeddedPods's own watcher restart chain.
    expect(harness.stopSpies[0]).toHaveBeenCalled()
    expect(harness.rsCallCount()).toBe(2)
    expect(harness.podsCallCount()).toBe(3)
    expect(harness.callCount()).toBe(5)

    const newRsReq = harness.getRsRequest() // last (index 1) RS call
    expect(newRsReq.clusterId).toBe('c2')
    expect(fieldSelectorOf(newRsReq)).toBe(sentinelSelector('web'))

    const newPodsReq = harness.getPodsRequest()
    expect(newPodsReq.clusterId).toBe('c2')
    expect(fieldSelectorOf(newPodsReq)).toBe(sentinelSelector('web'))
  })

  // ---------------------------------------------------------------------------
  // #7: deployment-prop change opens a new warmup window
  // ---------------------------------------------------------------------------
  test('#7 deployment prop change: fresh RS sub + pods reverts to new sentinel', async () => {
    const { deployment, resource } = mountTree('c1', { namespace: 'ns', name: 'web' })
    const rsEventWeb = harness.getRsEventCb()

    rsEventWeb({ eventType: 'BULK_SYNC_START' })
    rsEventWeb({ eventType: 'ADDED', object: makeRs('u-web', 'rs-web-abc') })
    rsEventWeb({ eventType: 'BULK_SYNC_END' })
    await nextTick()
    expect(harness.callCount()).toBe(3)
    expect(fieldSelectorOf(harness.getPodsRequest())).toBe(inRsSelector(['rs-web-abc']))

    // Lock-step prop swap to 'api'. Mirror GenericDetail.vue's
    // deploymentForTracker memoization: both props flip together because
    // both derive from the same underlying Deployment manifest.
    deployment.value = { namespace: 'ns', name: 'api' }
    resource.value = makeDeploymentResource('ns', 'api')
    await nextTick()

    expect(harness.stopSpies[0]).toHaveBeenCalled() // RS web stopped
    expect(harness.rsCallCount()).toBe(2)
    expect(harness.podsCallCount()).toBe(3)
    expect(harness.callCount()).toBe(5)

    expect(fieldSelectorOf(harness.getRsRequest())).toBe(sentinelSelector('api'))
    expect(fieldSelectorOf(harness.getPodsRequest())).toBe(sentinelSelector('api'))
  })

  // ---------------------------------------------------------------------------
  // #8: unmount tears down both subscriptions
  // ---------------------------------------------------------------------------
  test('#8 unmount: RS stop invoked; pods in-form stop invoked; sentinel already replaced', async () => {
    const { wrapper } = mountTree('c1', { namespace: 'ns', name: 'web' })
    const rsEvent = harness.getRsEventCb()

    rsEvent({ eventType: 'BULK_SYNC_START' })
    rsEvent({ eventType: 'ADDED', object: makeRs('u1', 'rs-a') })
    rsEvent({ eventType: 'BULK_SYNC_END' })
    await nextTick()

    // stopSpies layout at this point:
    //   [0] — RS sub (still live)
    //   [1] — pods warmup-sentinel sub (replaced by [2] when modeKey flipped)
    //   [2] — pods in-form sub (live)
    // [1] was called during pods restart inside useEmbeddedPods.start().
    expect(harness.stopSpies[1]).toHaveBeenCalled()
    expect(harness.stopSpies[0]).not.toHaveBeenCalled()
    expect(harness.stopSpies[2]).not.toHaveBeenCalled()

    wrapper.unmount()

    // onUnmounted fires: RS stops explicitly (useOwnedByDeployment.ts:298-306),
    // pods in-form stops via useEmbeddedPods's own onUnmounted.
    expect(harness.stopSpies[0]).toHaveBeenCalledTimes(1)
    expect(harness.stopSpies[2]).toHaveBeenCalledTimes(1)
  })

  // ---------------------------------------------------------------------------
  // sawFirstEvent flip re-emits after names already set
  // ---------------------------------------------------------------------------
  test('regression: names set before BULK_SYNC_END still triggers restart on gate flip', async () => {
    mountTree('c1', { namespace: 'ns', name: 'web' })
    const rsEvent = harness.getRsEventCb()

    // ADDED before BULK_SYNC_END — activeRsNames populates, but sawFirstEvent
    // stays false. modeKey sig stays `:sentinel:false` ⇒ NO pods restart.
    rsEvent({ eventType: 'ADDED', object: makeRs('u-a', 'rs-a') })
    await nextTick()
    expect(harness.podsCallCount()).toBe(1)
    expect(fieldSelectorOf(harness.getPodsRequest())).toBe(sentinelSelector('web'))

    // BULK_SYNC_END flips the gate. modeKey sig flips to `:in:rs-a` even
    // though activeRsNames was already stable — the sig includes
    // `saw` specifically to catch this order.
    rsEvent({ eventType: 'BULK_SYNC_END' })
    await nextTick()

    expect(harness.podsCallCount()).toBe(2)
    expect(fieldSelectorOf(harness.getPodsRequest())).toBe(inRsSelector(['rs-a']))
  })

  // ---------------------------------------------------------------------------
  // Stable-deployment-prop no-restart (referential stability)
  // ---------------------------------------------------------------------------
  test('stable deployment + resourceVersion churn: no RS restart, no pods restart', async () => {
    const { resource } = mountTree('c1', { namespace: 'ns', name: 'web' })
    await nextTick()
    expect(harness.rsCallCount()).toBe(1)
    expect(harness.podsCallCount()).toBe(1)

    // Mutate an unrelated resource field (resourceVersion is NOT part of
    // modeKey nor of the tracker's DeploymentLike descriptor). Production
    // uses hand-memoized `deploymentForTracker` so the tracker's prop stays
    // referentially stable across resourceVersion churn; in the harness the
    // deployment ref also stays referentially identical. Result: neither
    // the RS watcher nor the pods modeKey watch fires.
    const current = resource.value!
    const next: ParsedResource = {
      ...current,
      metadata: { ...current.metadata, resourceVersion: '2' },
    }
    resource.value = next
    await nextTick()

    // RS subscription must not storm on live manifest updates (regression pin).
    expect(harness.rsCallCount()).toBe(1)
    // Pods modeKey depends on kind+ns+name+sig — resourceVersion has no
    // effect, so no pods restart either.
    expect(harness.podsCallCount()).toBe(1)
  })

  // ---------------------------------------------------------------------------
  // Empty-Deployment BULK_SYNC_END → sentinel:false → sentinel:true flip
  // ---------------------------------------------------------------------------
  test('empty Deployment BULK_SYNC_END: sentinel ⇒ sentinel restart on sig flip', async () => {
    mountTree('c1', { namespace: 'ns', name: 'web' })
    const rsEvent = harness.getRsEventCb()

    // Empty Deployment: BULK_SYNC_START + BULK_SYNC_END, no ADDEDs.
    rsEvent({ eventType: 'BULK_SYNC_START' })
    rsEvent({ eventType: 'BULK_SYNC_END' })
    await nextTick()

    // modeKey sig flips `:sentinel:false` → `:sentinel:true` ⇒ one pods
    // restart even though the fieldSelector string is identical on both
    // sides (restart is key-driven, not shape-driven).
    expect(harness.podsCallCount()).toBe(2)
    expect(fieldSelectorOf(harness.getPodsRequest(0))).toBe(sentinelSelector('web'))
    expect(fieldSelectorOf(harness.getPodsRequest(1))).toBe(sentinelSelector('web'))
    expect(harness.callCount()).toBe(3)
  })

  // ---------------------------------------------------------------------------
  // Stream-ended reconnect re-enters the warmup sentinel
  // ---------------------------------------------------------------------------
  test('stream-end reconnect: fresh RS + pods re-enter warmup sentinel after 2s', async () => {
    // Silence the one expected console.warn from useOwnedByDeployment's
    // end-cb path — production behaviour, not a test failure signal.
    warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})

    mountTree('c1', { namespace: 'ns', name: 'web' })
    const rsEvent = harness.getRsEventCb()
    const rsEnd = harness.getRsEndCb()

    rsEvent({ eventType: 'BULK_SYNC_START' })
    rsEvent({ eventType: 'BULK_SYNC_END' })
    await nextTick()
    // Pre-reconnect layout: RS:1, pods:2 (warmup sentinel → sentinel:true).
    expect(harness.rsCallCount()).toBe(1)
    expect(harness.podsCallCount()).toBe(2)
    expect(harness.callCount()).toBe(3)

    // Trigger the stream-end path. End-cb nulls LOCAL stopStream pointer
    // and schedules setTimeout(start, 2000). Does NOT invoke stopSpies[0].
    rsEnd('connection-closed')
    await nextTick()
    expect(harness.stopSpies[0]).not.toHaveBeenCalled()

    // Advance past the 2s reconnect delay. Pending microtasks flush via
    // the async variant so composable watchers re-run in-tick.
    await vi.advanceTimersByTimeAsync(2100)
    await nextTick()

    // Post-reconnect: fresh RS call (rsCallCount goes to 2). The second
    // call's start() runs `stopStream?.()` but the pointer is null (nulled
    // by the end-cb), so stopSpies[0] STILL uninvoked.
    expect(harness.stopSpies[0]).not.toHaveBeenCalled()
    expect(harness.rsCallCount()).toBe(2)

    const rsReq2 = harness.getRsRequest()
    expect(fieldSelectorOf(rsReq2)).toBe(sentinelSelector('web'))

    // State reset in useOwnedByDeployment.ts:178-181 cleared rsReplicasByUid
    // and sawFirstEvent — tracker slot refs flip back to empty Set + false.
    // Child's modeKey sig flips `:sentinel:true` → `:sentinel:false` ⇒ one
    // pods restart (podsCallCount 2 → 3). Total callCount = 5.
    expect(harness.podsCallCount()).toBe(3)
    expect(harness.callCount()).toBe(5)

    const podsReq3 = harness.getPodsRequest()
    expect(fieldSelectorOf(podsReq3)).toBe(sentinelSelector('web'))

    // Earlier pods subs (sentinel-false and sentinel-true) were stop-replaced
    // by their successors during the test's lifetime.
    expect(harness.stopSpies[1]).toHaveBeenCalled()
    expect(harness.stopSpies[2]).toHaveBeenCalled()
  })
})

