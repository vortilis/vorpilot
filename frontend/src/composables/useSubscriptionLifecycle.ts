/**
 * useSubscriptionLifecycle.ts — module-scope singleton coordinating subId-scoped
 * subscription lifecycle.
 *
 * Responsibilities:
 * - Mint per-call UUID `subscriptionId` (`register()`).
 * - Maintain a per-app-boot `clientSessionId` (regenerated on hard reload / HMR).
 * - Drive the Wails Layer-3 heartbeat schedule (`bindHeartbeat`) — adapter-owned
 *   emit callback so this module stays transport-agnostic.
 * - Run a JS-side Layer-4 App Nap / clock-skew watcher. On large skew (laptop
 *   slept past the Wails Layer-3 TTL), broadcast `skew` so consumer composables
 *   force-resubscribe to a fresh stream.
 *
 * WARNING — module-scope side effects:
 *   Importing this module starts a setInterval (skew watcher). In tests, call
 *   `vi.useFakeTimers()` BEFORE the first import, OR use `vi.resetModules()`
 *   between describe blocks to avoid timer pollution across suites.
 *
 * HMR caveat:
 *   `clientSessionId` is regenerated on every module re-evaluation. This is
 *   intentional in dev — it exercises the Wails-backend Layer-2 supersession
 *   path. In production builds, no HMR exists, so the ID is stable for the
 *   process lifetime.
 *
 * Symmetry note:
 *   gRPC-Web adapter calls `register()` / `unregister()` for symmetry with the
 *   Wails adapter (skew watcher applies to both), but does NOT push the subId
 *   onto the wire — HTTP/2 owns transport lifecycle there.
 */

import { ref } from 'vue'

const HEARTBEAT_INTERVAL_MS = 5 * 60 * 1000  // 5 min — Wails Layer 3 refresh
const SKEW_CHECK_INTERVAL_MS = 30 * 1000     // 30 s — watcher tick
const SKEW_THRESHOLD_MS = 6 * 60 * 1000      // 6 min — must be < Wails reaper TTL (12m)

// ---- module-scope singleton state ----
const clientSessionId = crypto.randomUUID()
const activeSubIds = ref(new Set<string>())
const skewBus = new EventTarget()

let heartbeatTimer: ReturnType<typeof setInterval> | null = null
let heartbeatBound = false   // idempotency guard
let lastTickAt = Date.now()
let skewTimer: ReturnType<typeof setInterval> | null = null

// ---- Layer 4 — App Nap / clock-skew watcher ----
// Hibernation pauses setInterval; on wake the first tick will be late by the
// hibernation duration. If that delta exceeds SKEW_THRESHOLD_MS, the Wails
// reaper has (most likely) already cancelled our subs; consumers must force-
// resubscribe. The watcher SSR-guards itself so the module imports cleanly
// in non-DOM environments.
if (typeof setInterval !== 'undefined') {
  skewTimer = setInterval(() => {
    const now = Date.now()
    const skew = (now - lastTickAt) - SKEW_CHECK_INTERVAL_MS
    lastTickAt = now
    if (skew > SKEW_THRESHOLD_MS) {
      console.warn(
        '[useSubscriptionLifecycle] App Nap / hibernation detected, skew=%dms — broadcasting resubscribe',
        skew,
      )
      skewBus.dispatchEvent(new Event('skew'))
    }
  }, SKEW_CHECK_INTERVAL_MS)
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
    /**
     * Subscribe to App Nap / clock-skew events. Returns an unsubscribe handle —
     * consumer composables call this in `onUnmounted` to avoid a slow leak.
     */
    onClockSkew(handler: () => void): () => void {
      const wrapped = () => handler()
      skewBus.addEventListener('skew', wrapped)
      return () => skewBus.removeEventListener('skew', wrapped)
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
 * Test-only: tear down module-scope timers. Vitest does not provide hooks to
 * un-load a module after `import`, so suites that need to assert on fresh state
 * call this in `afterAll` to release the setIntervals.
 *
 * Not exported in production runtime usage — exists purely for test ergonomics.
 */
export function __resetSubscriptionLifecycleForTests(): void {
  if (heartbeatTimer) {
    clearInterval(heartbeatTimer)
    heartbeatTimer = null
  }
  if (skewTimer) {
    clearInterval(skewTimer)
    skewTimer = null
  }
  heartbeatBound = false
  activeSubIds.value.clear()
}
