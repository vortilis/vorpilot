<script setup lang="ts">
/**
 * DeploymentRsTracker — lifecycle wrapper for Deployment → Pods drilldown.
 *
 * Mounted by ResourceView.vue under v-if="isDeploymentToPodsDrilldown".
 * Renders nothing; existence anchors Vue mount/unmount which drives the RS
 * subscription start/stop via useOwnedByDeployment.
 *
 * Responsibilities:
 *   1. Subscribe to ReplicaSets owned by the Deployment via useOwnedByDeployment.
 *   2. Register metadata.ownerReferences[].name and .kind as managed keys
 *      in fieldFilterStore (FilterBar hides them from orange chip list).
 *   3. Push live ACTIVE RS names into fieldFilterStore via surgical
 *      setKeyValues (preserves user-added filters on other keys). "Active"
 *      per the composable's union predicate (spec.replicas > 0 || status.replicas > 0)
 *      excludes historical dormant RSes that contribute no pods.
 *   4. 100 ms upstream debounce via refDebounced on activeRsNames (Ref<Set<string>>);
 *      the composable now content-memoizes activeRsNames at the source:
 *      it returns the prior reference on a no-op active-set change and a
 *      new Set only on a genuine change, so reference-based watching fires only
 *      when the active set actually changes (the 100 ms debounce remains a
 *      downstream smoother; no deep watching needed).
 *   5. Gate the watch on sawFirstEvent (flips true on BULK_SYNC_END)
 *      to keep the ?fieldSelector= in the URL during warmup — the one the
 *      drilldown computed before navigating (useDrilldown
 *      fetchDeploymentPodSelector), or a deep link's; finding the same set
 *      at sync, the first write is a no-op and the pods stream stays. Watch
 *      source is [debouncedActiveRsNames, sawFirstEvent] so the handler re-runs
 *      when the gate opens even if the debounced value has already settled
 *      (covered by a regression test).
 *
 * Null-prop contract: when the deployment prop is null (e.g. deep-link
 * without ?ns= — predicate true but ResourceView's drilldownDeployment
 * resolves to null), useOwnedByDeployment's own `!d || !d.namespace ||
 * !d.name` bailout in its start() skips the subscription
 * entirely. Tracker mounts but no watchResources call, no error, no stale
 * fire. Same for clusterId === null.
 *
 * Cleanup: onBeforeUnmount clears tracker-owned filters via two empty
 * setKeyValues calls then clears managed-keys registration. Any in-flight
 * refDebounced setTimeout fires into a disposed watch effect → no side
 * effects (the setTimeout itself isn't cancelled, but its effect-handler
 * is gone).
 */
import { computed, watch, onMounted, onBeforeUnmount, type Ref } from 'vue'
import { refDebounced } from '@vueuse/core'
import { useOwnedByDeployment, type DeploymentLike } from '@/composables/useOwnedByDeployment'
import { useFieldFilterStore } from '@/stores/fieldFilterStore'

const props = defineProps<{
  clusterId: string | null
  deployment: DeploymentLike | null
}>()

// Vue 3: ComputedRef<T> is structurally assignable to Ref<T> for read access;
// the composable only reads .value. The cast documents intent that the
// composable does not mutate these inputs.
const clusterIdRef = computed<string | null>(() => props.clusterId) as Ref<string | null>
const deploymentRef = computed<DeploymentLike | null>(() => props.deployment) as Ref<DeploymentLike | null>

const { activeRsNames, sawFirstEvent } = useOwnedByDeployment(clusterIdRef, deploymentRef)
const debouncedActiveRsNames = refDebounced(activeRsNames, 100)
const fieldStore = useFieldFilterStore()

const NAME_KEY = 'metadata.ownerReferences[].name'
const KIND_KEY = 'metadata.ownerReferences[].kind'

onMounted(() => {
  fieldStore.setManagedKeys(new Set([NAME_KEY, KIND_KEY]))
})

onBeforeUnmount(() => {
  // Clear tracker-owned filters first (surgical — preserves other keys),
  // then release managed-keys registration. Order matters for FilterBar:
  // during the brief window after filter clear but before setManagedKeys,
  // FilterBar's visibleFieldFilters computed returns the (now empty)
  // tracker keys filtered out — no visual glitch.
  fieldStore.setKeyValues(NAME_KEY, [], 'equals')
  fieldStore.setKeyValues(KIND_KEY, [], 'equals')
  fieldStore.setManagedKeys(new Set())
})

// Source-side equality guard. The composable's
// activeRsNames is content-memoized at the source — it no longer reassigns a
// new Set per reducer pass, so identity-watching mostly fires only on a
// genuine active-set change. This guard is therefore now belt-and-suspenders
// (kept deliberately) rather than the primary churn defense. These
// per-instance `let` bindings (each SFC mount gets its own <script setup>
// closure) cache the last-applied set so we can short-circuit before calling
// setKeyValues twice per fire.
//
// Two pieces of state: previousNames covers content; previousSaw covers
// the race where sawFirstEvent flips true after the debouncer has
// already settled. The first fire after gate-open must NOT be blocked
// by equality on names (which could otherwise match a stale previousNames
// across a hypothetical scope reuse — not the case for this component
// today, but the precision is cheap insurance).
let previousNames: Set<string> | null = null
let previousSaw = false

function setsEqual(a: Set<string>, b: Set<string>): boolean {
  if (a.size !== b.size) return false
  for (const v of a) {
    if (!b.has(v)) return false
  }
  return true
}

// Dual-source watch: handler re-runs when either the debounced Set changes
// OR sawFirstEvent flips true after the debouncer has already settled.
// NO immediate:true — handler is gated on sawFirstEvent.
//
// Empty-active-set fallback: when the Deployment has zero active RSes
// (e.g. user scaled it to 0, or all replicas are dormant historical),
// writing an empty `name in (...)` clause would drop the filter entirely
// and the pods subscription would return every pod in scope. Instead we
// write a sentinel `name=<deployment.name>, kind=Deployment` — pods never
// have a direct ownerReference to a Deployment (they go through a
// ReplicaSet), so this filter matches zero pods while keeping the
// drilldown context intact. FilterBar gates blue-RS-chip rendering on
// `kind=ReplicaSet`, so the sentinel intentionally renders no chips.
watch([debouncedActiveRsNames, sawFirstEvent], ([debouncedNames, saw]) => {
  if (!saw) {
    // Gate closed (initial mount OR composable reset on prop-change). Reset
    // guard state so the first fire after gate reopen is NOT mis-blocked by
    // a stale snapshot from the previous deployment instance. Without
    // this, a zero-active-RS → zero-active-RS prop change keeps `previousSaw`
    // and `previousNames` from the prior deployment, so the gate-reopen fire
    // matches the equality guard and the sentinel never gets rewritten with
    // the new deployment's name — leaving a stale ?fieldSelector= in the URL.
    previousNames = null
    previousSaw = false
    return
  }

  // The fire that opens the gate reads the live set: a sync arrives as one
  // burst ending in BULK_SYNC_END, so the debounced copy still holds the set
  // from before it (empty on mount). Writing that would put the sentinel over
  // the selector the drilldown stamped and reopen the pods stream twice.
  const names = previousSaw ? debouncedNames : activeRsNames.value

  // Equality guard: short-circuit when nothing has changed
  // since the last applied write. The composable's activeRsNames is now
  // content-stable at the source, so this guard is
  // defense-in-depth — previously the source reassigned a new Set per
  // reducer pass and a steady stream of pod heartbeats would call
  // setKeyValues twice per event, churning filters.value identity even with
  // the store-level guard in place.
  if (previousNames !== null && previousSaw === saw && setsEqual(names, previousNames)) {
    return
  }
  previousNames = new Set(names)
  previousSaw = saw

  if (names.size === 0) {
    const depName = props.deployment?.name
    if (!depName) {
      // Null-prop path: no deployment to key the sentinel on. Clear both
      // keys; pods sub will subscribe without owner filter. The tracker
      // is only mounted while the predicate is true, so this window is
      // transient (props settle quickly after route change).
      fieldStore.setKeyValues(NAME_KEY, [], 'equals')
      fieldStore.setKeyValues(KIND_KEY, [], 'equals')
      return
    }
    fieldStore.setKeyValues(NAME_KEY, [depName], 'equals')
    fieldStore.setKeyValues(KIND_KEY, ['Deployment'], 'equals')
    return
  }
  fieldStore.setKeyValues(NAME_KEY, [...names], 'in')
  fieldStore.setKeyValues(KIND_KEY, ['ReplicaSet'], 'equals')
})
</script>

<template>
  <!-- Lifecycle anchor only. The component owns a subscription + managed-key
       registration through setup() hooks; the rendered output carries no
       semantics. Hidden <span> keeps Vue's template-root validator happy
       without introducing layout side effects. -->
  <span aria-hidden="true" class="hidden" />
</template>
