/**
 * useSubscriptionLifecycle.ts — module-scope singleton coordinating subId-scoped
 * subscription lifecycle.
 *
 * Responsibilities:
 * - Mint per-call UUID `subscriptionId` (`register()`).
 * - Maintain a per-app-boot `clientSessionId` (regenerated on hard reload / HMR).
 * - Drive the Wails Layer-3 heartbeat schedule (`bindHeartbeat`) — adapter-owned
 *   emit callback so this module stays transport-agnostic.
 * - Run the app's only late-timer clock (`onLateTick`): how much later than
 *   scheduled a tick ran is how long the machine slept or the page was frozen.
 *   Each listener has its own threshold. Two use it: the Layer-4 watcher here
 *   (`onClockSkew`: slept past the Wails Layer-3 TTL, so the views force-
 *   resubscribe) and useNetworkState (reason 'wake', the stores' recovery).
 *
 * The clock runs only while somebody listens, so importing this module starts
 * no timer. Tests call `__resetSubscriptionLifecycleForTests()` between cases.
 *
 * HMR caveat:
 *   `clientSessionId` is regenerated on every module re-evaluation. This is
 *   intentional in dev — it exercises the Wails-backend Layer-2 supersession
 *   path. In production builds, no HMR exists, so the ID is stable for the
 *   process lifetime.
 *
 * Symmetry note:
 *   gRPC-Web adapter calls `register()` / `unregister()` for symmetry with the
 *   Wails adapter (the clock applies to both), but does NOT push the subId
 *   onto the wire — HTTP/2 owns transport lifecycle there.
 */

import { ref } from 'vue'

const HEARTBEAT_INTERVAL_MS = 5 * 60 * 1000  // 5 min — Wails Layer 3 refresh
const CLOCK_TICK_MS = 5 * 1000               // 5 s — a wake is noticed within one tick
const SKEW_THRESHOLD_MS = 6 * 60 * 1000      // 6 min — must be < Wails reaper TTL (12m)

/** A listener of the late-timer clock (onLateTick). */
export interface LateTickHandle {
  stop: () => void
  /**
   * Forget the time that has passed so far, for this listener only: its next
   * tick is measured from now. The others still see the whole delay.
   */
  absorb: () => void
}

interface LateTickListener {
  thresholdMs: number
  handler: (driftMs: number) => void
  since: number
}

// ---- module-scope singleton state ----
const clientSessionId = crypto.randomUUID()
const activeSubIds = ref(new Set<string>())
const lateTickListeners = new Set<LateTickListener>()

let heartbeatTimer: ReturnType<typeof setInterval> | null = null
let heartbeatBound = false   // idempotency guard
let clockTimer: ReturnType<typeof setInterval> | null = null
let lastTickAt = 0

/**
 * One tick of the clock. Sleep pauses setInterval, so the first tick after it is
 * late by the time slept. The drift is what exceeds the interval asked for, and
 * a threshold must clear the OS's timer coalescing by a wide margin: the
 * measurements are at WAKE_THRESHOLD_MS (useNetworkState.ts).
 */
function onClockTick(): void {
  const now = Date.now()
  lastTickAt = now
  // A copy: a handler may stop its own or another listener.
  for (const listener of [...lateTickListeners]) {
    if (!lateTickListeners.has(listener)) continue
    const drift = now - listener.since - CLOCK_TICK_MS
    listener.since = now
    if (drift <= listener.thresholdMs) continue
    try {
      listener.handler(drift)
    } catch (e) {
      // One failed recovery must not cancel the others.
      console.error('[useSubscriptionLifecycle] late-tick handler failed:', e)
    }
  }
}

function stopClock(): void {
  if (clockTimer) {
    clearInterval(clockTimer)
    clockTimer = null
  }
}

/** Call `handler` with the drift whenever a tick runs over `thresholdMs` late. */
function onLateTick(thresholdMs: number, handler: (driftMs: number) => void): LateTickHandle {
  const listener: LateTickListener = { thresholdMs, handler, since: Date.now() }
  lateTickListeners.add(listener)
  if (!clockTimer) {
    lastTickAt = Date.now()
    clockTimer = setInterval(onClockTick, CLOCK_TICK_MS)
  }
  return {
    stop() {
      if (lateTickListeners.delete(listener) && lateTickListeners.size === 0) stopClock()
    },
    absorb() {
      listener.since = Date.now()
    },
  }
}

/**
 * Module-scope singleton accessor. Returning the same handle to every caller
 * is intentional — there is exactly ONE clientSessionId per app boot and one
 * heartbeat schedule. Use Vue's `useXxx` naming for ergonomic consumer code,
 * but the implementation is decidedly not a per-component composable.
 */
export function useSubscriptionLifecycle() {
  return {
    clientSessionId,
    activeSubIds,
    register(): string {
      const subId = crypto.randomUUID()
      activeSubIds.value.add(subId)
      return subId
    },
    unregister(subId: string): void {
      activeSubIds.value.delete(subId)
    },
    onLateTick,
    /**
     * How late the clock's next tick is right now: right after a wake, before
     * the tick has run, the time slept. Something else can notice the wake first,
     * such as a broken connection.
     */
    overdueMs(): number {
      return clockTimer ? Math.max(0, Date.now() - lastTickAt - CLOCK_TICK_MS) : 0
    },
    /**
     * Layer 4 — App Nap / clock skew: after a delay beyond SKEW_THRESHOLD_MS the
     * Wails reaper has (most likely) cancelled our subscriptions, so consumers
     * must force-resubscribe. The handler gets how long the delay was. Returns
     * an unsubscribe handle — consumer
     * composables call it in `onUnmounted` to avoid a slow leak.
     */
    onClockSkew(handler: (sleptMs: number) => void): () => void {
      return onLateTick(SKEW_THRESHOLD_MS, (skew) => {
        console.warn('[useSubscriptionLifecycle] App Nap / hibernation detected, skew=%dms — resubscribing', skew)
        handler(skew)
      }).stop
    },
    /**
     * Wire the heartbeat schedule with an adapter-supplied emit callback.
     * Idempotent: a second call from a different adapter (hybrid Wails+web
     * environment, tests, hot module replacement) is silently ignored to avoid
     * clobbering the schedule and silently dropping one adapter's heartbeats.
     */
    bindHeartbeat(emit: (sessId: string, subs: string[]) => void): void {
      if (heartbeatBound) {
        console.warn('[useSubscriptionLifecycle] bindHeartbeat called twice — second binding ignored')
        return
      }
      heartbeatBound = true
      // The first heartbeat goes out at once: it makes this page the backend's
      // current session, so the streams of the page it replaced (a reload) are
      // cancelled after the supersession grace, not five minutes later — and a
      // page reloaded within its first five minutes no longer leaves its
      // streams to the 12-minute reaper.
      emit(clientSessionId, [...activeSubIds.value])
      heartbeatTimer = setInterval(() => {
        emit(clientSessionId, [...activeSubIds.value])
      }, HEARTBEAT_INTERVAL_MS)
    },
  }
}

/**
 * Test-only: drop the module-scope timers and listeners. Vitest does not provide
 * hooks to un-load a module after `import`, so suites that need to assert on
 * fresh state call this between cases; the next listener starts the clock anew.
 *
 * Not exported in production runtime usage — exists purely for test ergonomics.
 */
export function __resetSubscriptionLifecycleForTests(): void {
  if (heartbeatTimer) {
    clearInterval(heartbeatTimer)
    heartbeatTimer = null
  }
  stopClock()
  lateTickListeners.clear()
  heartbeatBound = false
  activeSubIds.value.clear()
}
