/**
 * useNetworkState - Network connectivity tracking composable
 *
 * Provides:
 * - isOnline: reactive boolean tracking browser online/offline state
 * - Dispatches 'vorp:network-restored' event when coming back online
 * - Dispatches 'vorp:connection-recover' when streams may have gone stale —
 *   either the OS woke from sleep (reason 'wake', Wails only) or the window
 *   came back after a long spell in the background (reason 'visible')
 *
 * One event, two reasons. Both describe the same recovery, and a real
 * wake with a backgrounded window emits both signals by construction — the
 * old split into 'vorp:system-wake' / 'vorp:tab-visible' made every consumer
 * pick a subset, so no two stores recovered on the same set of conditions.
 * A third reason, 'identity', is not produced here: an extension whose
 * deployment tells people apart dispatches it when the user's groups change.
 * The reason type below is the contract for all three producers.
 *
 * Wake detection technique: setInterval timers freeze during OS sleep. On wake
 * the next tick runs late, and a drift beyond WAKE_THRESHOLD_MS means the
 * system was asleep rather than merely throttled. Works on macOS/Windows/Linux
 * WebView. The threshold — not a visibility check — is what separates sleep
 * from OS timer coalescing; see the constant for the measurements behind it.
 *
 * Visibility: browsers freeze timers in minimized/background windows.
 * visibilitychange fires on restore — stores use it to re-check session
 * health and reconnect stale streams.
 *
 * Use in App.vue to globally track network/wake state and trigger
 * reconnection logic in stores.
 */
import { ref, onMounted, onUnmounted } from 'vue'
import { isWailsMode } from '@/services/scoutClient'

/**
 * Why 'vorp:connection-recover' fired. The catalog stores (clusters /
 * discovery / context) reconnect on every reason; only 'visible' may be
 * skipped by their stream-freshness guard, because only a window returning
 * from the background is routine enough to be a no-op on a live stream.
 *
 * - 'wake'     — OS woke from sleep (Wails only; detected here).
 * - 'visible'  — window restored after > TAB_HIDDEN_THRESHOLD_MS hidden
 *                (both transports; detected here).
 * - 'identity' — the user's groups changed (dispatched by an extension; never
 *                on Desktop or Server CE). The open
 *                streams were authorised against the old groups, and Scout
 *                re-checks a stream on open and on a visibility-policy change,
 *                never on a group change — so they must be
 *                reopened even when they are perfectly alive.
 *
 * A new recovery cause becomes a reason here, never a second event.
 */
export type ConnectionRecoverReason = 'wake' | 'visible' | 'identity'

/** `detail` of 'vorp:connection-recover'. Consumers must still tolerate a
 *  missing detail — a throw in a listener silently cancels the recovery. */
export interface ConnectionRecoverDetail {
  reason: ConnectionRecoverReason
  /** Only on 'visible': how long the window was hidden. */
  hiddenMs?: number
  /** Only on 'wake': how late the detector tick ran. */
  driftMs?: number
}

// Wake detection constants.
//
// The threshold must clear OS timer coalescing by a wide margin,
// not merely exceed a screen dim. A backgrounded macOS window gets its timers
// aligned to a ~30s cycle: measured drifts were 10.0–20.0s under plain window
// occlusion and up to 30.2s under fast user switching. The old 10s threshold
// sat *inside* that band, so every routine tick of a backgrounded app read as
// a wake — 15 false wakes in 7 minutes, each tearing down three subscriptions.
// 120s is 24× the tick and 4× the worst measured coalesced drift. The
// already-correct Layer-4 watcher in useSubscriptionLifecycle uses the same
// shape (30s tick / 6min threshold) and has never produced a false positive.
const WAKE_THRESHOLD_MS = 120_000
const WAKE_CHECK_INTERVAL_MS = 5_000  // poll interval for drift detection

// Visibility threshold: only dispatch on restore if hidden > 30s.
// Filters quick alt-tab / window switching which doesn't cause timer freeze.
const TAB_HIDDEN_THRESHOLD_MS = 30_000

export function useNetworkState() {
  const isOnline = ref(navigator.onLine)
  const lastOfflineTime = ref<number | null>(null)

  function handleOnline() {
    const offlineDuration = lastOfflineTime.value
      ? Date.now() - lastOfflineTime.value
      : 0
    isOnline.value = true
    console.log(`[NetworkState] Online after ${offlineDuration}ms offline`)
    window.dispatchEvent(
      new CustomEvent('vorp:network-restored', {
        detail: { offlineDuration },
      })
    )
  }

  function handleOffline() {
    isOnline.value = false
    lastOfflineTime.value = Date.now()
    console.log('[NetworkState] Offline')
  }

  // Visibility detection — both Wails and web mode.
  // Browsers freeze setInterval in background/minimized windows. On restore,
  // stores need to immediately re-check session health and reconnect streams.
  let lastHiddenTime = 0

  // Wake detection state — Wails desktop only.
  // Plain vars (not reactive — no need for Vue reactivity here).
  let wakeCheckInterval: ReturnType<typeof setInterval> | null = null
  let lastTickTime = Date.now()

  function handleVisibilityChange() {
    if (document.hidden) {
      lastHiddenTime = Date.now()
      return
    }
    const hiddenDuration = lastHiddenTime ? Date.now() - lastHiddenTime : 0
    if (hiddenDuration > TAB_HIDDEN_THRESHOLD_MS) {
      // Absorb the freeze into the wake detector too. A real sleep
      // with a backgrounded window emits both signals: visibilitychange fires
      // here, and the next timer tick still sees the whole slept-through drift.
      // Without this the two would reconnect the same streams twice, seconds
      // apart. Reset lives INSIDE the dispatch branch on purpose: a spurious
      // hidden→visible pair on resume (hiddenDuration ≈ 0, no dispatch) must
      // not swallow the wake signal, or nothing would recover at all.
      lastTickTime = Date.now()

      console.log(`[NetworkState] Window visible after ${Math.round(hiddenDuration / 1000)}s hidden`)
      window.dispatchEvent(
        new CustomEvent<ConnectionRecoverDetail>('vorp:connection-recover', {
          detail: { reason: 'visible', hiddenMs: hiddenDuration },
        })
      )
    }
  }

  onMounted(() => {
    window.addEventListener('online', handleOnline)
    window.addEventListener('offline', handleOffline)
    document.addEventListener('visibilitychange', handleVisibilityChange)

    if (isWailsMode) {
      lastTickTime = Date.now()
      wakeCheckInterval = setInterval(() => {
        const now = Date.now()
        // Drift, not raw elapsed: subtract the interval we asked for, so the
        // number means "how much longer than scheduled did this tick take".
        // Mirrors the Layer-4 watcher in useSubscriptionLifecycle.
        const drift = (now - lastTickTime) - WAKE_CHECK_INTERVAL_MS
        lastTickTime = now

        // No cooldown: a drift above the threshold means at least
        // WAKE_THRESHOLD_MS + WAKE_CHECK_INTERVAL_MS of wall clock has passed
        // since the previous tick, so consecutive dispatches are inherently
        // that far apart. The old 10s cooldown only ever mattered because the
        // old threshold was 10s.
        if (drift > WAKE_THRESHOLD_MS) {
          console.log(`[NetworkState] System wake detected, drift: ${drift}ms`)
          window.dispatchEvent(
            new CustomEvent<ConnectionRecoverDetail>('vorp:connection-recover', {
              detail: { reason: 'wake', driftMs: drift },
            })
          )
        }
      }, WAKE_CHECK_INTERVAL_MS)
    }
  })

  onUnmounted(() => {
    window.removeEventListener('online', handleOnline)
    window.removeEventListener('offline', handleOffline)
    document.removeEventListener('visibilitychange', handleVisibilityChange)

    if (wakeCheckInterval) {
      clearInterval(wakeCheckInterval)
      wakeCheckInterval = null
    }
  })

  return { isOnline }
}
