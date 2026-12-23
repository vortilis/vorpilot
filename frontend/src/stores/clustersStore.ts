/**
 * ClustersStore - Global store for available Kubernetes clusters
 *
 * Singleton Pinia store that:
 * - Loads cluster list once on init
 * - Subscribes to cluster updates (add/modify/remove)
 * - Shares state across all components
 * - Auto-retries with exponential backoff on connection errors
 * - Auto-reconnects when stream ends or network restores
 *
 * Unlike useWatchClusters composable, this store persists across
 * component mounts/unmounts.
 */
import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { useScoutClient, isWailsMode } from '@/services/scoutClient'
import type { ClusterInfo, ClusterEvent, ValidationProgress } from '@/services/adapters/types'
import { useSubscriptionDebugStore } from '@/stores/subscriptionDebugStore'
import { startupProbe } from '@/lib/startupTrace'
import { createOpenClusterRevalidator } from './clustersStore-openCluster'

// Module-level generation counter for debug tracking
let clusterWatchGeneration = 0

// Retry configuration
const RETRY_CONFIG = {
  initialDelay: 1000,    // 1s
  maxDelay: 30000,       // 30s
  multiplier: 2,
}

// Frontend timeout for probeCluster. 60_000ms covers legitimate
// full-SSO flows (browser 2FA, hardware token, device code). Scout
// has its own 5s ctx-deadline (independent of this constant); this timer is
// defence-in-depth + UI feedback ("give up showing spinner") and exists even
// though Scout kills the exec-auth subprocess on cancel.
const PROBE_TIMEOUT_MS = 60_000

// Backstop for the persisted "connecting" spinner (Desktop async probe).
// The probe RPC resolves UNVERIFIED in µs and `probing` is now held
// until the WatchClusters stream delivers a terminal MODIFIED (HEALTHY/UNHEALTHY). This timer
// is the only net for "sign-in abandoned, no verdict ever arrives" — generous enough to cover
// a full interactive sign-in (browser 2FA / device code). Distinct from PROBE_TIMEOUT_MS, which
// guards the RPC race (a hung transport), not the sign-in duration.
const PROBE_SIGN_IN_BACKSTOP_MS = 180_000  // 3 min

// Narrowable error class for probeCluster timeouts. Callers MUST
// branch via `err instanceof ProbeTimeoutError` rather than string-matching
// the message (per no-fake-simulated-results constraint).
class ProbeTimeoutError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'ProbeTimeoutError'
  }
}

export const useClustersStore = defineStore('clusters', () => {
  const client = useScoutClient()
  const openCluster = createOpenClusterRevalidator(client, isWailsMode)

  // State
  const clusters = ref<ClusterInfo[]>([])
  const status = ref<'idle' | 'loading' | 'live' | 'error'>('idle')
  const error = ref<string | null>(null)

  // Per-cluster probe state. Transient UI-local "is the user waiting?",
  // separate from clusters.value (canonical identity flows from the WatchClusters stream).
  // Both are replaced as fresh Set/Map on mutation so Vue reactivity fires on membership
  // changes.
  // `probing`'s clear-condition couples to the stream: on Wails the async
  // probe resolves UNVERIFIED in µs, so `probing` is HELD (spinner persists) until a terminal
  // MODIFIED (HEALTHY/UNHEALTHY) arrives, the sign-in backstop fires, or the probe errors —
  // see probeCluster / handleClusterEvent / clearProbing. (gRPC-Web's synchronous probe still
  // clears immediately.) Mutate `probing` only via clearProbing/clearAllProbing so the paired
  // backstop timer is never orphaned.
  const probing = ref<Set<string>>(new Set())
  const probeErrors = ref<Map<string, string>>(new Map())

  // Retry state
  const retryAttempt = ref(0)
  const retryCountdown = ref(0)  // seconds until next retry

  // UI flag for the "Recheck all" button. True between
  // forceRevalidate() entry and its underlying RPC settling; drives button
  // disabled state to avoid a thundering herd.
  const isForceRevalidating = ref<boolean>(false)

  // Subscription management
  let unsubscribe: (() => void) | null = null
  let initialized = false

  // The real generation counter for the WatchClusters subscription.
  // Deliberately NOT the module-level `clusterWatchGeneration` declared above:
  // that one is DEV-only debug bookkeeping (incremented inside
  // `if (import.meta.env.DEV)`, read only by the subscription debug panel), so in
  // a production build it is forever 0 and can gate nothing.
  //
  // Per-store-instance rather than module-level, matching `unsubscribe` — the two
  // are read and written together and must reset in lockstep on an HMR dispose.
  let watchGeneration = 0

  // Guards the startup probes in doInit() to the first attempt of a launch —
  // the one that belongs to boot. doInit also runs on retry, on wake and on
  // license re-activation.
  let startupTraced = false

  // Retry timers
  let retryTimer: ReturnType<typeof setTimeout> | null = null
  let countdownInterval: ReturnType<typeof setInterval> | null = null
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null

  // Per-cluster backstop timers for the persisted "connecting" spinner.
  // Keyed by context; armed in probeCluster (Wails), cancelled the moment `probing` is
  // cleared for that ctx (terminal MODIFIED / error / removal / wake / cleanup) via
  // clearProbing/clearAllProbing — so a timer never outlives its `probing` entry.
  const probeBackstopTimers = new Map<string, ReturnType<typeof setTimeout>>()

  // Progress of scout's FIRST validation pass, for the switcher
  // footer. Two refs rather than one nullable object because the two states are
  // genuinely different: `validationPassActive` is armed the moment we know a
  // pass is running, `validationProgress` fills in only once the first work item
  // completes. Between them the footer shows a spinner with no numbers, which is
  // honest — the denominator is scout's bucket sum and cannot be known earlier
  // (ForceRevalidateResponse.clusters_count counts every cluster, including the
  // ones the pass will skip, so it is not that number).
  const validationPassActive = ref<boolean>(false)
  const validationProgress = ref<Pick<ValidationProgress, 'done' | 'total'> | null>(null)

  // How many clusters scout's last pass did not take at all. STICKY
  // by design, and that is the whole point: the progress row above lives for the
  // twenty seconds a pass runs, while the cause of a skip (a sticky auth cooldown)
  // outlives it until the token is renewed or the app restarts. A
  // number shown only during the pass would tell the user just as little as the
  // shrinking denominator did — twenty seconds later.
  //
  // Self-clearing: scout streams `skipped` in EVERY event of a pass (it is fixed
  // by the bucket sort before the first worker starts), so the first healthy pass
  // writes 0 here without any expiry logic. clearValidationPass deliberately does
  // NOT touch it — the end of a pass does not undo the skip.
  const lastPassSkipped = ref<number>(0)

  // Backstop for the progress row, mirroring the probe-backstop discipline: the timer is
  // armed with the row and cancelled in lockstep with it, so it can never
  // outlive its entry. Needed because the terminal message can be DROPPED —
  // scout's fan-out is non-blocking and discards events for a full watcher
  // buffer — and a row with no terminal would otherwise spin forever.
  // 90s: scout bounds a pass by ValidationHardTimeout (30s default, floored at
  // max(30s, ValidationTimeout*6)), so this is well clear of a healthy pass.
  let validationBackstopTimer: ReturnType<typeof setTimeout> | null = null
  const VALIDATION_PROGRESS_BACKSTOP_MS = 90_000

  // Single chokepoint: arm the row and its backstop together. Idempotent —
  // called both from the kick (forceRevalidate) and from the first progress
  // event, because scout can start the INITIAL pass without us (its periodic
  // ticker runs it as a backstop when no host ever asks).
  function armValidationPass(): void {
    validationPassActive.value = true
    if (validationBackstopTimer === null) {
      validationBackstopTimer = setTimeout(() => {
        validationBackstopTimer = null
        clearValidationPass()
      }, VALIDATION_PROGRESS_BACKSTOP_MS)
    }
  }

  // The other half of the chokepoint: drop the row and cancel the backstop in
  // lockstep. Called on the terminal message, on the backstop, and from doInit —
  // the one place every stream reset funnels through (boot, retry, wake,
  // network-restored) — plus cleanup.
  //
  // Does NOT reset lastPassSkipped. The row describes a pass that is
  // over; the skip it reported is not.
  function clearValidationPass(): void {
    if (validationBackstopTimer !== null) {
      clearTimeout(validationBackstopTimer)
      validationBackstopTimer = null
    }
    validationPassActive.value = false
    validationProgress.value = null
  }

  // Generic "cluster re-greened" pulse. Fired on every MODIFIED
  // event whose status is HEALTHY (incl. the HEALTHY→HEALTHY re-broadcast — the
  // object is replaced at the MODIFIED branch). Carries only the cluster context;
  // consumers self-filter by their own clusterId. Reuses the existing WatchClusters
  // server-stream carrier — no new RPC. Set so duplicate-listener add is a no-op.
  const greenPulseListeners = new Set<(context: string) => void>()

  function subscribeGreenPulse(listener: (context: string) => void): () => void {
    greenPulseListeners.add(listener)
    return () => greenPulseListeners.delete(listener)
  }

  // Clear `probing` for one ctx AND cancel its backstop in lockstep. Single
  // chokepoint so a backstop can never outlive its probing entry (which would orphan the
  // timer and later fire a spurious "sign-in timed out" probeError). Called from
  // probeCluster (error/timeout + gRPC-Web success), handleClusterEvent (terminal MODIFIED,
  // REMOVED), and the backstop expiry.
  function clearProbing(ctx: string): void {
    const timer = probeBackstopTimers.get(ctx)
    if (timer !== undefined) {
      clearTimeout(timer)
      probeBackstopTimers.delete(ctx)
    }
    if (probing.value.has(ctx)) {
      const next = new Set(probing.value)
      next.delete(ctx)
      probing.value = next
    }
  }

  // Bulk variant for paths that reset all probe state at once (wake, cleanup) — cancels
  // every backstop so none survives the reset.
  function clearAllProbing(): void {
    probeBackstopTimers.forEach(t => clearTimeout(t))
    probeBackstopTimers.clear()
    probing.value = new Set()
  }

  // Heartbeat for zombie stream detection
  let lastEventTime = Date.now()
  let heartbeatInterval: ReturnType<typeof setInterval> | null = null
  const HEARTBEAT_CHECK_INTERVAL = 30_000  // Check every 30s
  const HEARTBEAT_TIMEOUT = 60_000         // Reconnect if no events for 60s

  // Freshness window for the recover no-op guard. Matched to
  // HEARTBEAT_TIMEOUT: "fresh enough that the zombie-stream watchdog is happy"
  // is exactly "fresh enough that there is nothing to reconnect". Comfortable
  // for this store — WatchClusters is chatty (651 cluster updates in 8 minutes
  // on a 58-cluster config, plus a 30s heartbeat), so a live stream keeps
  // lastEventTime sub-second fresh.
  const RECOVER_GUARD_MS = 60_000

  // Computed
  const isLoading = computed(() => status.value === 'loading')
  const isLive = computed(() => status.value === 'live')
  const clusterCount = computed(() => clusters.value.length)

  /**
   * Get cluster by context name
   */
  function getCluster(context: string): ClusterInfo | undefined {
    return clusters.value.find((c) => c.context === context)
  }

  /**
   * Check if cluster is healthy
   */
  function isHealthy(clusterStatus: string): boolean {
    return clusterStatus === 'CLUSTER_STATUS_HEALTHY'
  }

  /**
   * Cluster requires interactive sign-in before health is known
   * (Scout deferred the probe because the kubeconfig user has an exec block).
   */
  function isUnverified(clusterStatus: string): boolean {
    return clusterStatus === 'CLUSTER_STATUS_UNVERIFIED'
  }

  // Symmetric predicate for UNHEALTHY click-to-retry.
  function isUnhealthy(clusterStatus: string): boolean {
    return clusterStatus === 'CLUSTER_STATUS_UNHEALTHY'
  }

  /**
   * Trigger on-demand probe of an UNVERIFIED cluster.
   *
   * Called when the user clicks an unverified cluster in ClusterSwitcher
   * or CommandPaletteHeader. The RPC invokes the exec credential plugin
   * (browser SSO, device code, hardware token, ...) with a 5s deadline.
   *
   * Success path: Scout broadcasts the new status (HEALTHY) via the existing
   * WatchClusters stream → clusters.value updates organically → templates
   * re-render. We only manage the transient probing flag here.
   *
   * Error path: store the error in probeErrors so the template can render
   * an inline red-dot tooltip. The user can click again to retry.
   *
   * Supersede, NOT idempotent. A second invocation while a probe
   * is in flight SUPERSEDES the in-flight probe: clearProbing cancels the prior
   * sign-in backstop, then a fresh probe re-arms in the same synchronous tick
   * (no spinner flicker, ≤1 backstop per ctx). A per-cluster epoch
   * (probeEpoch + isCurrent()) neutralises the superseded invocation's late
   * gRPC-Web tails (RPC-resolve and 60s timeout/reject) so they cannot clobber
   * the newer probe's probing/probeErrors. Mirrors scout's nextProbeGen supersede.
   */
  async function probeCluster(clusterId: string): Promise<void> {
    // Re-click SUPERSEDES the in-flight probe instead of no-op'ing.
    // clearProbing cancels the prior backstop in lockstep; the probing.add below
    // re-arms a fresh one in the SAME synchronous tick → no spinner flicker,
    // ≤1 backstop per ctx. Mirrors scout's nextProbeGen + CancelAllSignIn supersede.
    if (probing.value.has(clusterId)) clearProbing(clusterId)

    // Capture this invocation's epoch. A later re-click bumps it; the
    // gRPC-Web tails below gate on isCurrent() so a superseded invocation no-ops.
    const myEpoch = (probeEpoch.get(clusterId) ?? 0) + 1
    probeEpoch.set(clusterId, myEpoch)
    const isCurrent = () => probeEpoch.get(clusterId) === myEpoch

    if (probeErrors.value.has(clusterId)) {
      const next = new Map(probeErrors.value)
      next.delete(clusterId)
      probeErrors.value = next
    }

    probing.value = new Set(probing.value).add(clusterId)

    // Arm the sign-in backstop, Wails (async-probe) only. The probe RPC
    // resolves UNVERIFIED in µs and we now HOLD `probing` until the watch delivers a
    // terminal MODIFIED; this is the only net for "sign-in abandoned, no verdict ever
    // arrives". On gRPC-Web the verdict is synchronous, so there's nothing to back up.
    if (isWailsMode) {
      const existing = probeBackstopTimers.get(clusterId)
      if (existing !== undefined) clearTimeout(existing)
      probeBackstopTimers.set(clusterId, setTimeout(() => {
        clearProbing(clusterId)  // also deletes this (now-fired) timer entry
        const nextErrors = new Map(probeErrors.value)
        nextErrors.set(clusterId, 'Sign-in timed out. The auth flow may still be open in ' +
          'your browser — close the tab and click to retry.')
        probeErrors.value = nextErrors
      }, PROBE_SIGN_IN_BACKSTOP_MS))
    }

    // Bound the RPC race with a frontend timeout. This guards a hung
    // transport (Scout's own 5s ctx cancellation runs independently); it is NOT the sign-in
    // backstop above — the async probe wins this race in µs, so it only fires if the RPC
    // itself never returns.
    let timeoutHandle: ReturnType<typeof setTimeout> | undefined
    try {
      const rpcPromise = client.probeCluster(clusterId)

      // Scout may reject the underlying RPC AFTER our timeout
      // already fired (Scout's 5s ctx + subprocess kill arrives late on JS
      // side). Attach a swallow handler so the late rejection does NOT surface
      // as 'unhandled rejection' in the console. The rpcPromise variable still
      // races below — the swallow is purely a no-op tail consumer.
      rpcPromise.catch(() => {})

      const timeoutPromise = new Promise<never>((_, reject) => {
        timeoutHandle = setTimeout(() => {
          reject(new ProbeTimeoutError(
            'Probe timed out. The auth flow may still be open in your browser. ' +
            'Close the browser tab and try again, or wait for it to complete ' +
            'in the background.'
          ))
        }, PROBE_TIMEOUT_MS)
      })

      await Promise.race([rpcPromise, timeoutPromise])
      // Success branch — clear the RPC-race timer (no orphan timer).
      if (timeoutHandle !== undefined) clearTimeout(timeoutHandle)

      // On Wails the probe resolved UNVERIFIED; KEEP `probing` (+ the backstop)
      // until the watch greens/reds the cluster (cleared in handleClusterEvent). On other
      // transports the verdict is already known synchronously → clear now.
      if (!isWailsMode && isCurrent()) {
        clearProbing(clusterId)
      }
    } catch (err) {
      // Timeout / RPC-rejection branch — release the RPC-race timer and surface the error.
      // Release the 60s RPC-race timer FIRST so a superseded tail never orphans it.
      if (timeoutHandle !== undefined) clearTimeout(timeoutHandle)
      // A superseded invocation's reject/timeout tail must not clobber the
      // newer probe's state. Early-out AFTER the timer is released, BEFORE any write.
      if (!isCurrent()) return
      const message = err instanceof Error ? err.message : String(err)
      const nextErrors = new Map(probeErrors.value)
      nextErrors.set(clusterId, message)
      probeErrors.value = nextErrors
      // Sign-in failed / timed out → stop the spinner and cancel the backstop.
      clearProbing(clusterId)
    }
  }

  // Last cluster the user expressed intent to probe-and-switch into.
  // Used inside probeAndSwitch as a supersession guard: when the user clicks
  // UV A, then UV C while A's probe is still in flight, the late-resolving call
  // for A sees that lastProbeAndSwitchIntent has moved on to C and returns false
  // instead of navigating. Intentionally declared inside the defineStore factory
  // (per-store-instance, not module-scope) so HMR dispose + multi-Pinia test
  // isolation reset it automatically — and NOT exposed via the return block,
  // so only probeAndSwitch reads or writes it.
  const lastProbeAndSwitchIntent = ref<string | null>(null)

  // Per-ctx shared in-flight promise map. Two probeAndSwitch
  // calls for the same ctx during one in-flight RPC share the same
  // Promise<boolean>; both callers see the same outcome. Factory scope (NOT
  // module scope) so HMR dispose and multi-store-instance test isolation
  // reset it automatically, mirroring lastProbeAndSwitchIntent's placement.
  const inFlightProbeAndSwitch = new Map<string, Promise<boolean>>()

  // Per-cluster probe generation. A re-click bumps the epoch; a
  // SUPERSEDED invocation's late gRPC-Web tails (RPC-resolve + 60s timeout/reject)
  // see isCurrent() === false and no-op. Mirrors scout nextProbeGen (cluster.go).
  // Factory scope (NOT module) so HMR dispose + multi-Pinia test isolation reset it.
  const probeEpoch = new Map<string, number>()

  /**
   * One-click "probe then switch" composition helper.
   *
   * Wraps probeCluster() with two guards so a click on an UNVERIFIED or UNHEALTHY
   * cluster navigates: on gRPC-Web after a verdict that is not a failure; on Wails
   * at once (the verdict follows on WatchClusters; the view shows the probe):
   *
   *   - supersession: lastProbeAndSwitchIntent tracks the most recent click;
   *     a late-resolving call for ctx A sees the ref has moved on to ctx C
   *     and returns false instead of navigating to A.
   *
   *   - shared in-flight: a second probeAndSwitch call
   *     for the SAME ctx while the first is still in flight returns the
   *     same pending Promise<boolean>; the underlying probeCluster RPC fires
   *     EXACTLY ONCE. After the first call settles (success OR failure), a
   *     subsequent call re-enters and fires a fresh probeCluster RPC
   *     ("re-enter after fail" semantics).
   *
   * Returns true if the caller should navigate, false otherwise:
   *  - false if the probe call failed (probeErrors.has(ctx))
   *  - false if a subsequent probeAndSwitch call superseded this one
   *  - true otherwise (on Wails before the verdict, see above)
   *
   * NB there is deliberately no sync-true shortcut: the "worst case =
   * brief UV render before HEALTHY fires" assumption does not hold, because
   * hung probes can produce permanent broken contexts unless the JS
   * side bounds them.
   *
   * Callers MUST also re-check route.params (or equivalent) before navigating,
   * to defend against manual navigation that happened mid-probe.
   */
  async function probeAndSwitch(ctx: string): Promise<boolean> {
    lastProbeAndSwitchIntent.value = ctx

    const existing = inFlightProbeAndSwitch.get(ctx)
    if (existing !== undefined) return existing

    const pending = (async () => {
      try {
        await probeCluster(ctx)
        if (probeErrors.value.has(ctx)) return false
        if (lastProbeAndSwitchIntent.value !== ctx) return false
        return true
      } finally {
        // Critical: delete in finally so a subsequent call (after this one
        // settles, success OR failure) re-enters cleanly and fires a fresh
        // probeCluster RPC. This also avoids a map leak.
        inFlightProbeAndSwitch.delete(ctx)
      }
    })()

    inFlightProbeAndSwitch.set(ctx, pending)
    return pending
  }

  /**
   * Calculate exponential backoff delay
   */
  function calculateBackoff(attempt: number): number {
    const delay = RETRY_CONFIG.initialDelay * Math.pow(RETRY_CONFIG.multiplier, attempt - 1)
    return Math.min(delay, RETRY_CONFIG.maxDelay)
  }

  /**
   * Start heartbeat to detect zombie streams
   */
  function startHeartbeat(): void {
    stopHeartbeat()
    lastEventTime = Date.now()
    heartbeatInterval = setInterval(() => {
      const silentDuration = Date.now() - lastEventTime
      if (silentDuration > HEARTBEAT_TIMEOUT && status.value === 'live') {
        console.warn(`[ClustersStore] No events for ${silentDuration}ms, reconnecting...`)
        stopHeartbeat()
        scheduleReconnect()
      }
    }, HEARTBEAT_CHECK_INTERVAL)
  }

  /**
   * Stop heartbeat interval
   */
  function stopHeartbeat(): void {
    if (heartbeatInterval) {
      clearInterval(heartbeatInterval)
      heartbeatInterval = null
    }
  }

  /**
   * Cancel any pending retry or reconnect.
   *
   * This genuinely cancels because the backoff is a
   * self-scheduling timer (see scheduleRetry). It is safe to call from a path
   * that does NOT restart initialization afterwards; a promise-based backoff would have
   * left the store wedged in `status === 'error'` with the retry loop suspended
   * on a promise nothing could resolve.
   */
  function cancelRetry(): void {
    if (retryTimer) {
      clearTimeout(retryTimer)
      retryTimer = null
    }
    if (countdownInterval) {
      clearInterval(countdownInterval)
      countdownInterval = null
    }
    if (reconnectTimer) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }
    retryCountdown.value = 0
  }

  /**
   * Schedule reconnection after stream ends
   */
  function scheduleReconnect(): void {
    if (reconnectTimer) return // Already scheduled
    console.log('[ClustersStore] Scheduling reconnect in 1s...')
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null
      initWithRetry()
    }, 1000)
  }

  /**
   * The single chokepoint for releasing the WatchClusters stream.
   *
   * `handleStreamEnd` used to do `unsubscribe = null` under the comment "Stream
   * is already gone". The stream is; the handle is not merely a reference to it.
   * Calling it runs cancelEvent(), cancelError(), clusterCallbacks.delete(),
   * StopWatchClusters(subId) and lifecycle.unregister(subId) (see wails.ts).
   * Dropping it unrun leaves two EventsOn registrations, a callbacks entry, and —
   * the one that grows without bound — a dead subId in `activeSubIds`, which the
   * 5-minute heartbeat then ships to the backend for the rest of the process.
   *
   * Calling it on an already-dead stream is safe by construction: CancelBySubID
   * is documented as a no-op on an unknown subId and idempotent
   * (backend/subscription_registry.go), and lifecycle.unregister is a Set delete.
   */
  function stopCurrentStream(): void {
    if (!unsubscribe) return
    try {
      unsubscribe()
    } catch (e) {
      console.warn('[ClustersStore] Error during unsubscribe:', e)
    }
    unsubscribe = null
  }

  /**
   * Handle stream end — trigger reconnection.
   *
   * Takes the generation of the subscription it belongs to. Passed
   * bare, the callback could not tell whose end it was reporting, so a late
   * notification from an already-replaced stream nulled the CURRENT handle;
   * nothing else in the store holds that reference, so the live stream would run
   * to process exit. The only producer of such a late notification in Wails is
   * the `.catch` on the WatchClusters binding, guarded at source (see
   * wails.ts); gRPC-Web has always gated both paths on its abort signal. The
   * check stays anyway — it costs one comparison, and adapters have been seen to find
   * ways to deliver stale callbacks.
   *
   * Same shape as useDetailEvents' stale-stream guard.
   */
  function handleStreamEnd(gen: number, reason: 'error' | 'closed'): void {
    if (gen !== watchGeneration) {
      console.log(`[ClustersStore] Ignoring stream end from stale gen=${gen}, current=${watchGeneration}`)
      return
    }
    console.log(`[ClustersStore] Stream ended: ${reason}`)
    stopHeartbeat()      // Stop heartbeat - stream is dead
    stopCurrentStream()  // CALL the handle, do not merely drop it
    scheduleReconnect()
  }

  /**
   * Set up listener for network restoration events
   */
  function setupNetworkListener(): void {
    window.addEventListener('vorp:network-restored', () => {
      console.log('[ClustersStore] Network restored, reconnecting...')
      scheduleReconnect()
    })
  }

  /**
   * Set up listener for connection-recovery events — OS wake ('wake', desktop
   * only), window back from a long background spell ('visible') and changed
   * user groups ('identity', from an extension only; never guarded —
   * a live stream still carries the old groups). Resets backoff and triggers
   * a full reconnect; on 'wake' alone it then asks Scout to re-validate every
   * cluster (see the handler) and, on the
   * single-cluster route, the open one.
   *
   * No isWailsMode gate here. The producer already emits 'wake'
   * only under Wails; gating the listener would swallow 'visible' in gRPC-Web,
   * where this store previously had no restore path at all.
   *
   * IMPORTANT: Handler is intentionally synchronous (no async/await) to prevent
   * interleaving with vorp:network-restored handler.
   */
  function setupRecoverListener(): void {
    window.addEventListener('vorp:connection-recover', (e) => {
      // Optional chaining, not destructuring: a throw here is swallowed by the
      // event loop and the recovery silently never happens. Degrading to
      // 'unknown' keeps the reconnect running.
      const reason = (e as CustomEvent).detail?.reason ?? 'unknown'

      // No-op guard, 'visible' only. A window coming back after a
      // spell in the background is routine and usually costs nothing to ignore:
      // if the stream delivered an event moments ago there is nothing to
      // rebuild. Skipping also spares clearAllProbing(), which on a live stream
      // would drop the spinner for a cluster whose interactive sign-in is still
      // open in the browser — the terminal MODIFIED will arrive on its own and
      // the 3-minute backstop is still ticking.
      //
      // 'wake' is deliberately never guarded. The detector only emits it after
      // 125s+ of frozen timers, so it is already filtered; and stream freshness
      // is worthless evidence at that point. Measured on a 10-minute sleep: the
      // validation pass that spanned the sleep flushed a burst of "cluster still
      // unhealthy" events 830ms before the wake tick, arming this guard with the
      // very notifications that said every cluster was unreachable. Local stream
      // liveness is not cluster reachability.
      //
      // Cannot mask a needed reconnect: a pending retry means either the stream
      // ended (handleStreamEnd releases `unsubscribe` first — it calls
      // the handle instead of dropping it, but the field is still nulled) or the
      // watchdog fired — and the watchdog's own trigger is "no events for
      // HEARTBEAT_TIMEOUT", which fails the freshness check below by construction.
      const silentFor = Date.now() - lastEventTime
      if (reason === 'visible' && unsubscribe && silentFor < RECOVER_GUARD_MS) {
        console.log(
          `[ClustersStore] Connection recover (${reason}) — stream alive ${silentFor}ms ago, no-op`
        )
        return
      }

      console.log(`[ClustersStore] Connection recover (${reason}), force reconnecting...`)

      // 1. Stop heartbeat first — prevent race where heartbeat fires
      // between cancelRetry() and doInit(), triggering stale scheduleReconnect
      stopHeartbeat()

      // Clear any in-flight probes. RPCs in flight at
      // sleep are in undefined state on wake (OS may have cancelled them, JS
      // engine may still hold the promise); treat as cancelled. We leave
      // probeErrors intact so the user sees the last-known error until they
      // explicitly click retry. The wake re-probe follows doInit, below.
      // clearAllProbing (not a bare Set reset) so any in-flight sign-in
      // backstop timers are cancelled too; otherwise they'd fire post-wake with a
      // spurious "timed out" probeError for a cluster the user may have since connected.
      clearAllProbing()

      // Cancel any pending retry/reconnect and reset backoff
      cancelRetry()
      retryAttempt.value = 0

      // Full reconnect (fire-and-forget, no await — keeps handler synchronous
      // to prevent interleaving with vorp:network-restored handler).
      //
      // Two-argument .then rather than .then().catch(): the rejection handler
      // must cover doInit only, so a throw from forceRevalidate could never
      // push a healthy reconnect into the retry loop.
      doInit().then(
        () => {
          // Ask Scout to re-probe every cluster now, and only
          // after doInit has re-established WatchClusters, or the resulting
          // MODIFIED events would land on a stream that does not exist yet.
          //
          // A wake-time revalidate was once dropped on
          // the grounds that Scout's periodic healthcheck re-syncs status
          // organically. It does — measured at 43s after a real wake, while the
          // validation work item itself took 226ms. That gap is not idle time:
          // namespaces and pods cannot resubscribe while the cluster is
          // UNVERIFIED (subscription gate), so the whole window is dead UI.
          //
          // Dropping it was sound when this handler fired every ~30s on
          // false wakes — forcing a full validation pass that often would have
          // been a hammer. A wake now means 125s+ of frozen timers: one per
          // actual sleep. 'visible' is excluded for the same reason it is
          // guarded above — a window returning from the background is routine.
          //
          // One hole knowingly left open: if this doInit was
          // preempted by a concurrent one it resolves without having subscribed,
          // so the re-probe can land while the preemptor is still awaiting
          // listClusters. Gating this on "did I actually subscribe?" would be
          // worse — the preemptor is initWithRetry, which never revalidates, so
          // the wake re-probe would simply be lost. The window is
          // sub-millisecond against a pass that takes seconds; see doInit.
          //
          // Plus the open cluster on the gate-free single route.
          if (reason === 'wake') {
            forceRevalidate()
            openCluster.revalidate()
          }
        },
        () => {
          console.warn('[ClustersStore] Recover reconnect failed, entering retry loop')
          initWithRetry()
        }
      )
    })
  }

  // Set up listeners on store creation
  setupNetworkListener()
  setupRecoverListener()

  /**
   * Core initialization logic (single attempt)
   */
  async function doInit(): Promise<void> {
    // Claim a generation BEFORE the teardown, and therefore before
    // the single await further down. Everything between releasing the old handle
    // and writing the new one used to be blind: two concurrent callers each wrote
    // the field, and whoever resumed second stranded the other's live stream with
    // no reference to it left anywhere in the store.
    //
    // Callers that can overlap: the vorp:connection-recover handler (fire-and-
    // forget), initWithRetry (reached from scheduleReconnect and retryNow), and
    // init. `initialized` short-circuits init() only, never doInit itself.
    const gen = ++watchGeneration

    // Check if we already have a subscription running
    if (unsubscribe) {
      console.log('[ClustersStore] Subscription already exists, cleaning up first')
      stopCurrentStream()
    }

    // A progress row belongs to the stream that fed it. Every
    // reset of that stream funnels through here (boot, retry, wake,
    // network-restored), so this is the one place the row can be dropped without
    // enumerating the callers: a pass that was mid-flight when the stream went
    // away would otherwise spin with stale numbers until the 90s backstop.
    // lastPassSkipped survives on purpose — it describes scout's state, not ours.
    clearValidationPass()

    status.value = 'loading'
    error.value = null

    // Initial load
    console.log('[ClustersStore] Loading clusters...')
    // The JS half of the startup anchor pair (the Go half is in
    // backend/clusters.go; probe tags D5call / D5reject / D5resolve). The
    // first listClusters() of a launch is the earliest full round trip through
    // the Wails binding, and the interval between these two probes is where a
    // previous investigation lost seven seconds. Probed on the first attempt
    // only; retries and revalidation reuse this path.
    const tracedInit = startupTraced
    startupTraced = true
    if (!tracedInit) startupProbe('D5call', 'listclusters-call')
    let fetched: ClusterInfo[]
    try {
      fetched = await client.listClusters()
    } catch (e) {
      // A D5call with no counterpart would read as "the promise never settled",
      // which is the opposite of what a fast rejection means. Rethrown
      // unchanged -- initWithRetry still owns the retry decision.
      if (!tracedInit) startupProbe('D5reject', 'listclusters-reject')
      throw e
    }
    // Above the generation check on purpose: this probe describes the RPC, not
    // the subscription, so even a preempted call must close its D5call pair.
    if (!tracedInit) startupProbe('D5resolve', 'listclusters-resolve')

    // Preempted while awaiting. Return BEFORE touching
    // clusters.value (fresh, but no longer ours to publish) and before
    // subscribing, so the preemptor owns the one and only stream. Trace: A gen=1
    // stops U1 and waits; B gen=2 has nothing to stop and waits; B subscribes U2;
    // A sees 1 !== 2 and leaves. No orphan, in either resume order.
    //
    // This returns SUCCESSFULLY rather than throwing, so a preempted
    // initWithRetry exits its loop believing it connected. Correct — the
    // preemptor is finishing the job — with one knock-on: the recover handler's
    // .then fires forceRevalidate() while the preemptor may still be awaiting
    // listClusters, which bends the "revalidate only once the watch is back up"
    // ordering documented at that call site. Accepted: the preemptor's own await
    // has already settled or is settling (143-296µs in Desktop, measured), while
    // a scout validation pass takes seconds before its first MODIFIED.
    if (gen !== watchGeneration) {
      console.log(`[ClustersStore] doInit gen=${gen} preempted by gen=${watchGeneration}, standing down`)
      return
    }

    clusters.value = fetched
    console.log(`[ClustersStore] Loaded ${clusters.value.length} clusters`)
    status.value = 'live'

    // Start watching for updates with stream end callback for auto-reconnect
    console.log('[ClustersStore] Starting watch subscription...')
    // Bind the generation. A bare reference let a late
    // end-notification from a superseded stream null the current handle.
    unsubscribe = client.watchClusters(
      handleClusterEvent,
      (reason) => handleStreamEnd(gen, reason)
    )
    console.log('[ClustersStore] Watch subscription started')

    // Report to debug store. Its own counter, distinct from `gen`
    // above — this one is DEV-only and keyed to the debug panel's rows.
    if (import.meta.env.DEV) {
      const debugGen = ++clusterWatchGeneration
      useSubscriptionDebugStore().reportSubscribe('clusters:watch', debugGen, 'clusters', '*')
    }

    // Start heartbeat to detect zombie streams
    startHeartbeat()
  }

  /**
   * Schedule the next attempt. Self-scheduling timer, deliberately
   * NOT a promise awaited inside a loop.
   *
   * The retry loop used to be `while (true)` with
   * `await new Promise(resolve => retryTimer = setTimeout(resolve, delay))`, and
   * cancelRetry's `clearTimeout(retryTimer)` then destroyed the only thing that
   * could ever resolve that promise: the loop did not stop, it hung, and the
   * frame lived on forever. It happened to be harmless because all four callers
   * of cancelRetry restart initialization straight after — preemption worked by
   * accident, through a suspended frame rather than an actual cancellation. A
   * fifth caller that cancels WITHOUT restarting (sign-out, cluster removed,
   * window closing) would have got a store stuck in `status === 'error'` with no
   * timers, no errors and nothing to debug.
   *
   * With the timer owning the schedule, clearTimeout genuinely cancels and the
   * invariant "cancelRetry cancels the retry" holds by construction rather than
   * by a check someone must remember to keep. Same shape as
   * discoveryStore.scheduleRetry — the two stores solve one problem and had no
   * business disagreeing about how.
   */
  function scheduleRetry(): void {
    // Supersede any pending attempt, so concurrent failures collapse into one
    // chain instead of racing two.
    if (retryTimer) clearTimeout(retryTimer)
    if (countdownInterval) clearInterval(countdownInterval)

    const delay = calculateBackoff(retryAttempt.value)
    console.log(`[ClustersStore] Retry ${retryAttempt.value} in ${delay}ms`)

    // Start countdown for UI
    retryCountdown.value = Math.ceil(delay / 1000)
    countdownInterval = setInterval(() => {
      retryCountdown.value = Math.max(0, retryCountdown.value - 1)
    }, 1000)

    retryTimer = setTimeout(() => {
      retryTimer = null
      if (countdownInterval) {
        clearInterval(countdownInterval)
        countdownInterval = null
      }
      retryCountdown.value = 0
      attemptInit()
    }, delay)
  }

  /**
   * One initialization attempt; on failure it schedules the next one and
   * returns. Never rejects — the retry decision lives here, so callers stay
   * fire-and-forget (App.vue, retryNow, the recover handler, the reconnect
   * timer) exactly as they were with the loop.
   */
  function attemptInit(): Promise<void> {
    return doInit().then(
      () => {
        retryAttempt.value = 0
        console.log('[ClustersStore] Connected successfully')
      },
      (e) => {
        retryAttempt.value++
        error.value = String(e)
        status.value = 'error'
        console.log(`[ClustersStore] Init attempt ${retryAttempt.value} failed:`, e)
        scheduleRetry()
      }
    )
  }

  /**
   * Initialize with automatic retry on failure
   *
   * Uses exponential backoff: 1s → 2s → 4s → 8s → 16s → 30s (max)
   * Continues indefinitely until success or cancelRetry().
   *
   * The returned promise settles after the FIRST attempt, not
   * after eventual success. No caller awaits "resolves when
   * connected" semantics (all four are fire-and-forget), and keeping them would
   * have meant reintroducing the very promise-across-a-cancellable-timer that
   * caused the hang.
   */
  async function initWithRetry(): Promise<void> {
    // Cancel any pending retry
    cancelRetry()

    // Reset retry state
    retryAttempt.value = 0
    initialized = true

    await attemptInit()
  }

  /**
   * Shared force-revalidate action. Called by:
   *   - retryNow (manual reconnect button)
   *   - ClusterSwitcher footer "Recheck all" button
   *   - the wake handler and the boot kick in App.vue
   *
   * Fire-and-forget: returns void (the actual RPC failure is logged at warn
   * level — same idiom as retryNow). Sets isForceRevalidating
   * true between entry and RPC settle so UI can disable triggering buttons.
   */
  function forceRevalidate(): void {
    if (!(isWailsMode && client.forceRevalidateClusters)) return
    isForceRevalidating.value = true
    client.forceRevalidateClusters('')
      .then((res) => {
        // Arm the progress row the moment we know a pass is
        // running, so the footer has something to show before the first work
        // item completes. Applies to BOTH callers: the boot kick and the
        // "Recheck all" button — a click that starts tens of seconds of work
        // deserves the same readout as boot does.
        //
        // `triggered` only; the response's clusters_count is NOT the
        // denominator (it counts every cluster, including the ones the pass
        // skips) and is deliberately unused. triggered=false means scout's gate
        // was already held — our request folded into a pass that is already
        // running, and if that pass is the periodic one we deliberately show
        // nothing for it.
        if (res?.triggered) armValidationPass()
      })
      .catch((err: unknown) => {
        console.warn('[ClustersStore] ForceRevalidate failed (non-fatal):', err)
      })
      .finally(() => {
        isForceRevalidating.value = false
      })
  }

  /**
   * Trigger immediate retry (skip countdown)
   */
  function retryNow(): void {
    console.log('[ClustersStore] Manual retry requested')
    // Delegate the Wails-only revalidate to the shared action.
    forceRevalidate()
    cancelRetry()
    initWithRetry()
  }

  /**
   * Simple init without retry (for backwards compatibility)
   *
   * Safe to call multiple times - will only init once.
   * Uses module-level flag to survive Pinia HMR resets.
   */
  async function init(): Promise<void> {
    if (initialized) {
      console.log('[ClustersStore] Already initialized, skipping (clusters:', clusters.value.length, ')')
      return
    }

    initialized = true

    try {
      await doInit()
    } catch (e) {
      console.error('[ClustersStore] Init error:', e)
      error.value = String(e)
      status.value = 'error'
      initialized = false // Allow retry
    }
  }

  /**
   * Handle cluster events from watch
   */
  function handleClusterEvent(event: ClusterEvent): void {
    // Reset heartbeat timer on each event (including HEARTBEAT)
    lastEventTime = Date.now()

    // Report event to debug store
    if (import.meta.env.DEV) {
      const details = event.action === 'HEARTBEAT'
        ? 'heartbeat'
        : event.cluster?.context || 'unknown'
      useSubscriptionDebugStore().reportEvent(
        'clusters:watch',
        event.action,
        details,
        clusterWatchGeneration,
        '*'
      )
    }

    switch (event.action) {
      case 'HEARTBEAT':
        // Connection liveness confirmation - timer already reset above, no data update needed
        return

      // Validation-pass progress. Returns rather than breaks: the
      // event carries no cluster, so nothing below it may run.
      case 'VALIDATION_PROGRESS': {
        const p = event.progress
        if (!p) return
        // FIRST, above every filter and early return below. Three
        // reasons this line cannot move down:
        //   1. The kind filter drops PERIODIC. Skips outlive a pass, so a user
        //      who never clicks "Recheck all" would otherwise never learn of one.
        //   2. A pass that skipped EVERYTHING reports total=0 and is terminal on
        //      arrival — it exits through the `finished` branch below and would
        //      carry its own reason for existing out with it.
        //   3. The terminal message can be dropped by scout's non-blocking
        //      fan-out. `skipped` is constant for the pass, so reading it from
        //      whichever event does arrive is both correct and robust.
        lastPassSkipped.value = p.skipped
        // INITIAL and FORCED are drawn; PERIODIC is not. The two shown kinds are
        // the ones a person is waiting on — boot, and the "Recheck all" they
        // just clicked. The periodic tick is nobody's request, and a counter
        // twitching once a minute annoys more than it informs. Applies to the
        // SPINNER only — the skip count above is taken from every pass.
        if (
          p.kind !== 'VALIDATION_PASS_KIND_INITIAL' &&
          p.kind !== 'VALIDATION_PASS_KIND_FORCED'
        ) {
          return
        }
        if (p.finished) {
          clearValidationPass()
          return
        }
        // An empty pass (nothing to validate) reports total=0 and is terminal on
        // arrival; showing "0/0" for it would be noise.
        if (p.total <= 0) {
          clearValidationPass()
          return
        }
        // Arms on the event as well as on our kick — scout runs the INITIAL pass
        // on its own periodic backstop when no host ever asks for it.
        armValidationPass()
        validationProgress.value = { done: p.done, total: p.total }
        return
      }

      case 'ADDED':
        if (!clusters.value.find((c) => c.context === event.cluster.context)) {
          clusters.value = [...clusters.value, event.cluster]
        }
        break

      case 'MODIFIED':
        clusters.value = clusters.value.map((c) =>
          c.context === event.cluster.context ? event.cluster : c
        )
        // A background flip to HEALTHY must drop any
        // stale probeError so the (now-breathing) red dot disappears without
        // re-interaction. Gated on HEALTHY only: a non-HEALTHY MODIFIED leaves
        // the probeError intact. Mirrors the REMOVED clear (new-Map/delete).
        if (
          event.cluster.status === 'CLUSTER_STATUS_HEALTHY' &&
          probeErrors.value.has(event.cluster.context)
        ) {
          const nextErrors = new Map(probeErrors.value)
          nextErrors.delete(event.cluster.context)
          probeErrors.value = nextErrors
        }
        // A terminal verdict (HEALTHY or UNHEALTHY) ends the sign-in:
        // stop the persisted "connecting" spinner and cancel its backstop. UNVERIFIED
        // MODIFIED events leave `probing` intact (sign-in still in flight).
        if (
          event.cluster.status === 'CLUSTER_STATUS_HEALTHY' ||
          event.cluster.status === 'CLUSTER_STATUS_UNHEALTHY'
        ) {
          clearProbing(event.cluster.context)
        }
        // Green pulse for the dashboard's node-stats backoff reset.
        // HEALTHY-only (incl. HEALTHY→HEALTHY re-broadcast); the validator-race
        // window never leaves HEALTHY, so this MODIFIED carrier is the only signal
        // there. Generic — node-stats coupling lives in useClusterDashboard, not here.
        // Narrower than the terminal-verdict gate above (HEALTHY||UNHEALTHY) on purpose: a kick
        // must fire only when the cluster is actually green.
        if (event.cluster.status === 'CLUSTER_STATUS_HEALTHY') {
          greenPulseListeners.forEach((fn) => fn(event.cluster.context))
        }
        break

      case 'REMOVED':
        clusters.value = clusters.value.filter(
          (c) => c.context !== event.cluster.context
        )
        // Drop any orphaned probe/error entries for the
        // disappearing cluster. Otherwise stale entries would linger
        // until cleanup() (max bound ≈ cluster count, but still noisy).
        // Via clearProbing so the backstop timer is cancelled too.
        clearProbing(event.cluster.context)
        if (probeErrors.value.has(event.cluster.context)) {
          const nextErrors = new Map(probeErrors.value)
          nextErrors.delete(event.cluster.context)
          probeErrors.value = nextErrors
        }
        break
    }
  }

  /**
   * Cleanup - call on app unmount if needed.
   * Cancels retry timers to prevent orphaned timers.
   */
  function cleanup(): void {
    stopHeartbeat()  // Stop heartbeat interval
    cancelRetry()    // Cancel any pending retry timers

    // Preempt any doInit still awaiting listClusters. Without the
    // bump such a call resumes after teardown, finds its generation current, and
    // subscribes a fresh stream into a store that is being disposed — the handle
    // then lives only in a closure nobody will call again. Same discipline as
    // useDetailEvents.stop().
    watchGeneration++

    if (unsubscribe) {
      // Through the chokepoint, so this path gets the same
      // exception isolation as the other two and there is one place that knows
      // how a stream is released.
      stopCurrentStream()

      // Confirm unsubscribe to debug store
      if (import.meta.env.DEV) {
        useSubscriptionDebugStore().confirmUnsubscribe('clusters:watch')
      }
    }
    initialized = false
    status.value = 'idle'
    // Reset transient probe state. HMR dispose inherits this
    // via store.cleanup(); see the import.meta.hot hook below.
    // clearAllProbing also cancels any pending sign-in backstop timers.
    clearAllProbing()
    probeErrors.value = new Map()
    probeEpoch.clear()            // Drop per-ctx epoch counters (no leak)
    greenPulseListeners.clear()   // Drop all green-pulse subscribers
    clearValidationPass()         // Drop the progress row + its backstop
    lastPassSkipped.value = 0     // Full store reset; unlike a pass ending, this IS a reset
  }

  return {
    // State
    clusters,
    status,
    error,

    // Retry state
    retryAttempt,
    retryCountdown,
    isForceRevalidating,                       // Drives "Recheck all" button disabled state

    // Per-cluster probe state
    probing,
    probeErrors,

    // First validation pass, for the switcher footer. `active`
    // without `progress` is the legitimate in-between state: a pass is running
    // but no work item has completed yet, so there are no numbers to show.
    validationPassActive,
    validationProgress,

    // Clusters scout's last pass did not take at all. Sticky across
    // the end of a pass; zeroed by the first pass that skips nothing.
    lastPassSkipped,

    // Computed
    isLoading,
    isLive,
    clusterCount,

    // Actions
    init,
    initWithRetry,
    retryNow,
    forceRevalidate,                           // Shared force-revalidate action
    setOpenClusterSource: openCluster.setSource, // App.vue injects contextStore's open cluster
    cleanup,
    getCluster,
    isHealthy,
    isUnverified,
    isUnhealthy,                               // Predicate (symmetric with isHealthy / isUnverified)
    probeCluster,
    probeAndSwitch,
    subscribeGreenPulse,   // Subscribe to the generic green pulse
  }
})

// HMR cleanup to prevent orphaned timers on hot reload
if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    console.log('[ClustersStore] HMR dispose - cleaning up')
    const store = useClustersStore()
    store.cleanup()
  })
}
