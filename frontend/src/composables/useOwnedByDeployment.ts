/**
 * useOwnedByDeployment.ts — Live subscription to ReplicaSets owned by a Deployment.
 *
 * Watches replicasets in the Deployment's namespace, filtered server-side by:
 *   fieldSelector: 'metadata.ownerReferences[].name=<name>,metadata.ownerReferences[].kind=Deployment'
 *
 * Returns reactive state:
 *   - rsUids:         Ref<Set<string>> of ReplicaSet UIDs (consumers use
 *                     `rsUids.value.has(pod.ownerRefUid)` to determine whether
 *                     a Pod is (indirectly) owned by the Deployment).
 *   - rsNames:        Ref<Set<string>> of ReplicaSet metadata.name values
 *                     (lockstep with rsUids; consumed by
 *                     <DeploymentRsTracker> for fieldSelector construction).
 *   - activeRsNames:  Ref<Set<string>> — subset of rsNames that is or has
 *                     ever been "active" during this subscription session.
 *                     An RS is active when
 *                       (spec.replicas ?? 0) > 0  ||  (status.replicas ?? 0) > 0
 *                     Sticky semantics: once an RS matches the predicate at
 *                     least once, it stays in activeRsNames until either the
 *                     RS is DELETED, the subscription restarts (start()/stop()),
 *                     or BULK_SYNC_START fires. This covers a pod-drain race
 *                     window where status.replicas drops to 0 momentarily
 *                     while terminating pods still exist in etcd — dropping
 *                     the RS from the filter at that instant would hide its
 *                     terminating pods until K8s GC catches up. Fully-dormant
 *                     historical RSes (Deployment's revisionHistoryLimit
 *                     retention) never flip the sticky bit and stay excluded.
 *                     Content-memoized: the computed returns the
 *                     PRIOR Set reference when the projected active-name set is
 *                     unchanged, so no-op RS events do not notify downstream
 *                     consumers (Vue 3.4+ computed stability). A genuine
 *                     active-set change still yields a new reference.
 *   - sawFirstEvent:  Ref<boolean> — flips true ONLY on BULK_SYNC_END. Used by
 *                     the tracker to gate URL writes until the initial sync
 *                     has populated rsNames. Reset to false in start() / stop(),
 *                     so every reconnect restarts the warmup window.
 *
 * Auto-reconnects on stream end with 2s delay (same pattern as useEmbeddedEndpoints).
 *
 * Event handling:
 *   BULK_SYNC_START   — reset rsUids/rsNames to empty Sets (fresh sync incoming)
 *   BULK_SYNC_END     — flip sawFirstEvent to true (Scout's initial-sync-complete
 *                       signal — same pattern as useWatchRelatedResources.ts)
 *   ADDED / MODIFIED  — add uid to rsUids; add name to rsNames (if present)
 *   DELETED           — remove uid from rsUids (membership guard); remove name
 *                       from rsNames (name-membership guard)
 *   All others (HEARTBEAT, TABLE_DEFINITION, METRICS_UPDATE, RECONNECTED,
 *               STATE_UPDATE, METRICS_DEGRADED, METRICS_RESTORED,
 *               SUBSCRIPTION_CLOSED, ERROR, unknown) — ignored (no Set mutation,
 *               no sawFirstEvent change)
 *
 * Vue reactivity note: Set.add()/Set.delete() on a Ref<Set> are NOT tracked
 * by Vue. We reassign: `rsUids.value = new Set(prev); rsUids.value.add(uid)`.
 * Same pattern applies to rsNames. The exception is activeRsNames: it is a
 * content-memoized computed, not a reassigned Ref — it returns
 * the prior reference on a no-op active-set change rather than rebuilding a
 * new Set per pass, while rsUids/rsNames continue to reassign as above.
 */
import { ref, computed, watch, onUnmounted, type Ref } from 'vue'
import { useClusterSubscriptionGate } from './useClusterSubscriptionGate'
import { useScoutClient } from '@/services/scoutClient'
import { buildOwnerRefFieldSelector } from '@/composables/useDrilldown'

// =============================================================================
// Types
// =============================================================================

/** Minimal shape required from a Deployment resource (namespace + name). */
export interface DeploymentLike {
  namespace: string
  name: string
}

export interface UseOwnedByDeploymentReturn {
  /** Reactive Set of ReplicaSet UIDs owned by the Deployment. */
  rsUids: Ref<Set<string>>
  /** Reactive Set of ReplicaSet names owned by the Deployment (lockstep with rsUids). */
  rsNames: Ref<Set<string>>
  /**
   * Reactive Set of ReplicaSet names that are or have been active during
   * this subscription session. Sticky once active: an RS that was active
   * and later drops to spec=0/status=0 stays in the set until DELETED,
   * so the pods subscription filter still matches terminating pods.
   * Historical dormant RSes (never active) stay excluded.
   */
  activeRsNames: Ref<Set<string>>
  /**
   * True once BULK_SYNC_END processed. Initial false; reset in start()/stop().
   * Flips ONLY on BULK_SYNC_END — matches useWatchRelatedResources.ts.
   */
  sawFirstEvent: Ref<boolean>
}

// =============================================================================
// Helpers
// =============================================================================

/**
 * Extract UID from a raw K8s object.
 *
 * Note: this helper is intentionally duplicated from useEmbeddedEndpoints.ts.
 * Extracting it to a shared util is deliberately deferred.
 */
function getObjectUid(obj: Record<string, unknown>): string | undefined {
  const metadata = obj.metadata as Record<string, unknown> | undefined
  return metadata?.uid as string | undefined
}

/**
 * Extract metadata.name from a raw K8s object. Companion to getObjectUid;
 * same defensive duplication pattern.
 */
function getObjectName(obj: Record<string, unknown>): string | undefined {
  const metadata = obj.metadata as Record<string, unknown> | undefined
  return metadata?.name as string | undefined
}

/**
 * Extract spec.replicas and status.replicas from a raw ReplicaSet object.
 * Missing or non-numeric values coerce to 0 so the active-predicate treats
 * them as "no pods" (excluded from activeRsNames). A ReplicaSet is active
 * iff either count is strictly positive.
 */
function getReplicas(obj: Record<string, unknown>): { spec: number; status: number } {
  const spec = obj.spec as Record<string, unknown> | undefined
  const status = obj.status as Record<string, unknown> | undefined
  const specReplicas = typeof spec?.replicas === 'number' ? spec.replicas : 0
  const statusReplicas = typeof status?.replicas === 'number' ? status.replicas : 0
  return { spec: specReplicas, status: statusReplicas }
}

interface RsReplicaInfo {
  name: string | undefined
  specReplicas: number
  statusReplicas: number
  /**
   * Sticky flag: flips true the first time the active-predicate matches
   * (spec.replicas > 0 || status.replicas > 0). Never flips back — only
   * way out is entry removal (DELETED / BULK_SYNC_START / start()/stop()).
   * Keeps the RS in activeRsNames during the pod-drain window where the
   * RS may briefly report status=0 while terminating pods are still
   * observable in etcd.
   */
  wasActive: boolean
}

// =============================================================================
// Composable
// =============================================================================

export function useOwnedByDeployment(
  clusterId: Ref<string | null>,
  deployment: Ref<DeploymentLike | null>,
): UseOwnedByDeploymentReturn {
  const adapter = useScoutClient()

  let stopStream: (() => void) | null = null
  let subscriptionGen = 0
  const rsUids = ref<Set<string>>(new Set())
  const rsNames = ref<Set<string>>(new Set())
  const rsReplicasByUid = ref<Map<string, RsReplicaInfo>>(new Map())
  const sawFirstEvent = ref(false)

  // Closure-scoped cache for the activeRsNames memo. Holds the
  // last *returned* Set so a content-equal re-eval can return the SAME
  // reference → Vue 3.4+ computed stability suppresses the no-op notify to
  // all three downstream consumers. Per-instance (each useOwnedByDeployment
  // call gets its own closure); GC'd with the composable, no leak.
  let prevActive: Set<string> | null = null

  // Inline size+membership comparator (kept local — extracting it to a shared
  // src/lib helper is deferred). Mirrors DeploymentRsTracker.setsEqual. Size check
  // first keeps it total over a small Set<string>.
  const activeNamesContentEqual = (a: Set<string>, b: Set<string>): boolean => {
    if (a.size !== b.size) return false
    for (const v of a) {
      if (!b.has(v)) return false
    }
    return true
  }

  // Derived: RS names with sticky-active bit set. See RsReplicaInfo.wasActive
  // docstring for the rationale (pod-drain race coverage). Content-memoized:
  // returns the prior reference when the projected active-name
  // set is unchanged, so no-op RS events stop churning downstream identity.
  const activeRsNames = computed<Set<string>>(() => {
    const next = new Set<string>()
    for (const info of rsReplicasByUid.value.values()) {
      if (info.name && info.wasActive) {
        next.add(info.name)
      }
    }
    if (prevActive && activeNamesContentEqual(prevActive, next)) {
      return prevActive
    }
    prevActive = next
    return next
  })

  const cid = computed(() => clusterId.value)
  const dep = computed(() => deployment.value)

  // Gate the owned-ReplicaSets watch on cluster readiness (mid-session re-auth).
  const { canSubscribe } = useClusterSubscriptionGate(cid)

  function start() {
    stopStream?.()
    stopStream = null
    // Reset all state BEFORE the null-input bailout so that switching to
    // null inputs also clears state (tracker sees a clean slate).
    rsUids.value = new Set()
    rsNames.value = new Set()
    rsReplicasByUid.value = new Map()
    sawFirstEvent.value = false

    const cluster = cid.value
    const d = dep.value
    if (!cluster || !d || !d.namespace || !d.name) return
    // Don't open against a not-ready cluster; the canSubscribe watch re-runs start() on HEALTHY.
    if (!canSubscribe.value) return

    const gen = ++subscriptionGen

    stopStream = adapter.watchResources(
      {
        clusterId: cluster,
        namespace: d.namespace,
        resourceType: 'replicasets',
        fieldSelector: buildOwnerRefFieldSelector(d.name, 'Deployment'),
        includeObject: true,
        includeTableCells: false,
      },
      (event) => {
        if (gen !== subscriptionGen) return
        const eventType = event.eventType
        const obj = event.object

        if (eventType === 'BULK_SYNC_START') {
          // Fresh sync — clear existing state; ADDED events will repopulate.
          rsUids.value = new Set()
          rsNames.value = new Set()
          rsReplicasByUid.value = new Map()
          return
        }

        if (eventType === 'BULK_SYNC_END') {
          // Scout's initial-sync-complete signal. Flip the gate; the
          // tracker uses this to unblock URL writes after the first sync.
          sawFirstEvent.value = true
          return
        }

        if (
          eventType === 'HEARTBEAT' ||
          eventType === 'TABLE_DEFINITION' ||
          eventType === 'METRICS_UPDATE' ||
          eventType === 'RECONNECTED' ||
          eventType === 'STATE_UPDATE' ||
          eventType === 'METRICS_DEGRADED' ||
          eventType === 'METRICS_RESTORED' ||
          eventType === 'SUBSCRIPTION_CLOSED' ||
          eventType === 'ERROR'
        ) {
          return
        }

        if (!obj) return
        const uid = getObjectUid(obj)
        if (!uid) return

        if (eventType === 'ADDED' || eventType === 'MODIFIED') {
          // Reassign to trigger Vue reactivity (Set.add alone is NOT tracked).
          const nextUids = new Set(rsUids.value)
          nextUids.add(uid)
          rsUids.value = nextUids
          const name = getObjectName(obj)
          if (name) {
            const nextNames = new Set(rsNames.value)
            nextNames.add(name)
            rsNames.value = nextNames
          }
          // Track replicas (for activeRsNames predicate). MODIFIED events
          // carry updated counts as a RS scales up/down; Map reassignment
          // propagates the change through the computed.
          const replicas = getReplicas(obj)
          const prev = rsReplicasByUid.value.get(uid)
          const isActiveNow = replicas.spec > 0 || replicas.status > 0
          const nextReplicas = new Map(rsReplicasByUid.value)
          nextReplicas.set(uid, {
            name,
            specReplicas: replicas.spec,
            statusReplicas: replicas.status,
            // Sticky: once active, stays active until DELETED / reset.
            wasActive: isActiveNow || (prev?.wasActive ?? false),
          })
          rsReplicasByUid.value = nextReplicas
          return
        }

        if (eventType === 'DELETED') {
          if (!rsUids.value.has(uid)) return
          const nextUids = new Set(rsUids.value)
          nextUids.delete(uid)
          rsUids.value = nextUids
          const name = getObjectName(obj)
          if (name && rsNames.value.has(name)) {
            const nextNames = new Set(rsNames.value)
            nextNames.delete(name)
            rsNames.value = nextNames
          }
          if (rsReplicasByUid.value.has(uid)) {
            const nextReplicas = new Map(rsReplicasByUid.value)
            nextReplicas.delete(uid)
            rsReplicasByUid.value = nextReplicas
          }
          return
        }

        // Unknown event type — ignore silently (no throw, no warn: Scout may
        // add new event types in the future, composable stays forward-compatible).
      },
      (reason) => {
        if (gen !== subscriptionGen) return
        console.warn(`[useOwnedByDeployment] Stream ended: ${reason}, reconnecting in 2s…`)
        stopStream = null
        setTimeout(() => {
          if (gen === subscriptionGen) start()
        }, 2000)
      },
    )
  }

  function stop() {
    subscriptionGen++
    stopStream?.()
    stopStream = null
    rsUids.value = new Set()
    rsNames.value = new Set()
    rsReplicasByUid.value = new Map()
    sawFirstEvent.value = false
  }

  // Identity-keyed watch. Earlier revision used
  // `deep: true` on `dep` to catch in-place mutation of namespace/name, but
  // that also fires on every mutation of `deployment.status.*` and
  // `deployment.spec.*` — which Wails embedded Scout delivers continuously
  // as Scout enriches and updates deployment fields on each pod event.
  // The result was a stop()→start() loop at ~200-400 ms cadence, churning
  // gRPC subscriptions and oscillating activeRsNames between empty (during
  // BULK_SYNC_START) and the active RS set — visible as backend Stop/
  // Start WatchResources spam and a UI flicker of the RS chip + a
  // momentary blank pods table on every cycle.
  //
  // Narrowing the watch to clusterId + namespace + name keeps the correct
  // restart semantics (route change / cluster switch / refetch with a new
  // deployment identity) without re-firing on status churn. In-place
  // mutation of `dep.value.name` / `dep.value.namespace` is still observed:
  // the inner getters are reactive property accesses on the reactive object
  // wrapped by Vue 3's automatic deep-reactive transform inside ref().
  watch(
    [cid, computed(() => dep.value?.namespace), computed(() => dep.value?.name), canSubscribe],
    () => { stop(); start() },
    { immediate: true },
  )
  onUnmounted(() => { stop() })

  return { rsUids, rsNames, activeRsNames, sawFirstEvent }
}
