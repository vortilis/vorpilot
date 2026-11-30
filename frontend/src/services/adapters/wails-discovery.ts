/**
 * wails-discovery.ts — Discovery watcher factory for WailsAdapter.
 *
 * subId-scoped lifecycle. Each watchKubernetesApiDiscovery call
 * mints a fresh UUID via useSubscriptionLifecycle.register(), subscribes to
 * a per-sub Wails channel (`scout:discovery:{subId}`), and cleans itself up
 * on unsubscribe. The legacy global-listener-with-clusterId-multiplexing
 * scheme is gone — channels are 1:1 with subscriptions, no shared dispatcher.
 *
 * The factory still exists (createDiscoveryWatcher) to maintain the cleanup()
 * hook used by WailsAdapter.disconnect() — it tears down any subs still alive
 * at adapter disposal time. Per-call state (handlers, timers, subId) lives in
 * the closure of each watchKubernetesApiDiscovery invocation.
 */
import { EventsOn } from '../../../wailsjs/runtime/runtime'
import {
  WatchApiDiscovery,
  StopWatchApiDiscovery,
} from '../../../wailsjs/go/backend/ScoutBackend'
import { useSubscriptionLifecycle } from '@/composables/useSubscriptionLifecycle'
import { cancelListenersLater } from './wails-listeners'
import type {
  ApiDiscoverySnapshot,
  ApiDiscoveryEventCallback,
  WatchApiDiscoveryRequest,
} from './types-core'

/**
 * Timer helpers injected from WailsAdapter.
 * Allows discovery watcher to manage activity timers without
 * exposing WailsAdapter internals.
 */
export interface DiscoveryTimerHelpers {
  resetActivityTimer(
    timers: Map<string, ReturnType<typeof setTimeout>>,
    key: string,
    onStreamEnd: ((reason: 'error' | 'closed') => void) | undefined
  ): void
  clearActivityTimer(
    timers: Map<string, ReturnType<typeof setTimeout>>,
    key: string
  ): void
}

/**
 * Public interface for the discovery watcher.
 * The per-call unsubscribe closure owns the subId; no global
 * stopWatchKubernetesApiDiscovery(req) — it would be ambiguous with multiple
 * concurrent subs.
 */
export interface DiscoveryWatcher {
  watchKubernetesApiDiscovery(
    request: WatchApiDiscoveryRequest,
    callback: ApiDiscoveryEventCallback,
    onStreamEnd?: (reason: 'error' | 'closed') => void
  ): () => void
  cleanup(): void
}

/**
 * Create a discovery watcher instance.
 *
 * Per-subscription state (handler, timer, subId) lives in the closure of
 * each watchKubernetesApiDiscovery invocation. The factory-level state is
 * limited to the set of active subIds for the cleanup() path.
 */
export function createDiscoveryWatcher(timerHelpers: DiscoveryTimerHelpers): DiscoveryWatcher {
  // Tracks all per-call subscription cleanups so cleanup() can dispose them.
  const activeUnsubscribers = new Set<() => void>()

  function watchKubernetesApiDiscovery(
    request: WatchApiDiscoveryRequest,
    callback: ApiDiscoveryEventCallback,
    onStreamEnd?: (reason: 'error' | 'closed') => void
  ): () => void {
    // Per-call subId; per-sub channel removes the JS-side dispatcher.
    const lifecycle = useSubscriptionLifecycle()
    const subId = lifecycle.register()
    const channelName = `scout:discovery:${subId}`

    const activityTimers = new Map<string, ReturnType<typeof setTimeout>>()

    // The WatchApiDiscovery promise can settle after this
    // subscription was already torn down. Without this flag the .then below
    // re-armed a 70s activity timer inside a dead closure: unsubscribe had
    // already cleared it and will never run again, so nothing could cancel it.
    // On expiry it fired onStreamEnd('closed') for a subscription the store had
    // long replaced, and the store's handler then dropped the handle of the
    // LIVE stream. That stream ran to process exit, reaper-immune because its
    // subId stayed registered and the heartbeat kept refreshing it.
    // gRPC-Web has had the equivalent guard all along (`!signal.aborted`).
    let disposed = false

    const handler = (snapshot: ApiDiscoverySnapshot) => {
      if (disposed) return // listener removal still pending (see unsubscribe)
      // Reset the per-sub activity timer.
      timerHelpers.resetActivityTimer(activityTimers, subId, onStreamEnd)
      callback(snapshot)
    }
    const cancelEvent = EventsOn(channelName, handler)

    WatchApiDiscovery({
      clusterId: request.clusterId,
      subscriptionId: subId,
      clientSessionId: lifecycle.clientSessionId,
    }).then(() => {
      if (disposed) return
      timerHelpers.resetActivityTimer(activityTimers, subId, onStreamEnd)
    }).catch((err) => {
      if (disposed) return
      console.error('[WailsAdapter] WatchApiDiscovery error:', err)
      timerHelpers.clearActivityTimer(activityTimers, subId)
      onStreamEnd?.('error')
    })

    const unsubscribe = () => {
      if (disposed) return
      disposed = true
      // Deferred: a store may unsubscribe from its snapshot callback, inside
      // this channel's dispatch (wails-listeners.ts)
      cancelListenersLater(cancelEvent)
      timerHelpers.clearActivityTimer(activityTimers, subId)
      // Explicit Stop is race-free — subId UUID-unique per call,
      // no key-collision possible.
      StopWatchApiDiscovery(subId).catch(() => {})
      lifecycle.unregister(subId)
      activeUnsubscribers.delete(unsubscribe)
    }
    activeUnsubscribers.add(unsubscribe)
    return unsubscribe
  }

  /**
   * Full cleanup of all discovery state. Called from WailsAdapter.disconnect().
   * Iterates over a copy because each unsubscribe mutates the set.
   */
  function cleanup(): void {
    for (const fn of [...activeUnsubscribers]) {
      try { fn() } catch (e) { console.warn('[wails-discovery] cleanup unsubscribe failed:', e) }
    }
    activeUnsubscribers.clear()
  }

  return {
    watchKubernetesApiDiscovery,
    cleanup,
  }
}
