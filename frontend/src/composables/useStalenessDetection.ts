/**
 * useStalenessDetection.ts — Staleness detection composable for resource subscriptions.
 *
 * Monitors subscription health via heartbeat timestamps and triggers
 * auto-reconnect when heartbeat timeout is exceeded. Extracted from useResourceData.ts.
 *
 * Uses Vue reactivity (ref, setInterval) for staleness check polling.
 * Dependencies are injected via StalenessDetectionDeps to keep the composable
 * testable without full component context.
 */
import { ref, type Ref } from 'vue'
import type { ResourceSlot } from '@/stores/clusterCache'

// Staleness detection configuration
// Note: Scout sends HEARTBEAT every 60s, so threshold must be > 60s
const HEARTBEAT_RECONNECT_THRESHOLD = 180_000 // 180s (3 min) = auto-reconnect
const STALENESS_CHECK_INTERVAL = 10_000       // Check every 10s
const RECONNECTING_TIMEOUT = 60_000            // 60s — force resubscribe if stuck in reconnecting
const INITIAL_LOAD_TIMEOUT = 70_000            // 70s — must be > Scout HEARTBEAT interval (60s)

/**
 * Dependencies injected into useStalenessDetection.
 * Avoids coupling to specific store instances or composables.
 */
export interface StalenessDetectionDeps {
  getContext: () => { clusterId: string | null; slotKey: string | null }
  getSlot: (clusterId: string, key: string) => ResourceSlot | undefined
  getSubscriptionStartedAt: () => number
  onReconnect: () => void  // reopens the stream keeping the data (useResourceData.reconnect)
}

/**
 * Return type for useStalenessDetection.
 */
export interface UseStalenessDetectionReturn {
  /** Timestamp ref used by connectionHealth computed for reactivity polling */
  stalenessCheckTimestamp: Ref<number>
  checkStalenessAndReconnect(): void
  startStalenessCheck(): void
  stopStalenessCheck(): void
}

/**
 * Create staleness detection for a resource subscription.
 *
 * Periodically checks heartbeat timestamps and triggers reconnection
 * when the stream appears dead or stuck.
 */
export function useStalenessDetection(deps: StalenessDetectionDeps): UseStalenessDetectionReturn {
  const stalenessCheckTimestamp = ref(Date.now())
  let stalenessInterval: ReturnType<typeof setInterval> | null = null

  /**
   * Check staleness and auto-reconnect if heartbeat timeout exceeded
   */
  function checkStalenessAndReconnect(): void {
    const { clusterId, slotKey } = deps.getContext()
    if (!clusterId || !slotKey) return

    const slot = deps.getSlot(clusterId, slotKey)
    if (!slot || slot.subscriptionStatus !== 'active') return

    // Server is handling reconnection — don't interfere (unless stuck too long)
    if (slot.connectionHealth === 'reconnecting' || slot.connectionHealth === 'error') {
      // Escape hatch: if stuck in reconnecting > 60s, force resubscribe
      if (slot.reconnectingSince) {
        const duration = Date.now() - slot.reconnectingSince.getTime()
        if (duration > RECONNECTING_TIMEOUT) {
          console.warn(
            `[useResourceData] Stuck in '${slot.connectionHealth}' for ${Math.round(duration / 1000)}s, forcing resubscribe for ${slotKey}`
          )
          deps.onReconnect()
          return
        }
      }
      stalenessCheckTimestamp.value = Date.now()
      return
    }

    if (!slot.lastHeartbeatAt) {
      // If no heartbeat has ever arrived, check whether the initial load
      // has been waiting too long. If so, force a resubscribe (refresh).
      // This fires when Scout goroutine silently exited before sending any event.
      const subscriptionStartedAt = deps.getSubscriptionStartedAt()
      if (subscriptionStartedAt > 0 && Date.now() - subscriptionStartedAt > INITIAL_LOAD_TIMEOUT) {
        console.warn(
          `[useResourceData] No heartbeat within ${INITIAL_LOAD_TIMEOUT / 1000}s of subscribe, reconnecting ${slotKey}`
        )
        deps.onReconnect()
      }
      return
    }

    const silentDuration = Date.now() - slot.lastHeartbeatAt.getTime()

    // Auto-reconnect after 3 minutes of silence (only for stale, not server-managed errors)
    if (silentDuration > HEARTBEAT_RECONNECT_THRESHOLD) {
      console.warn(`[useResourceData] No heartbeat for ${Math.round(silentDuration / 1000)}s, reconnecting ${slotKey}`)
      deps.onReconnect()
      return
    }

    // Update timestamp for reactivity
    stalenessCheckTimestamp.value = Date.now()
  }

  function startStalenessCheck(): void {
    if (stalenessInterval) return
    stalenessInterval = setInterval(checkStalenessAndReconnect, STALENESS_CHECK_INTERVAL)
  }

  function stopStalenessCheck(): void {
    if (stalenessInterval) {
      clearInterval(stalenessInterval)
      stalenessInterval = null
    }
  }

  return {
    stalenessCheckTimestamp,
    checkStalenessAndReconnect,
    startStalenessCheck,
    stopStalenessCheck,
  }
}
