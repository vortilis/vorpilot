/**
 * useDetailEvents.ts — Live Kubernetes events for a single resource.
 *
 * Wraps adapter.watchResourceEvents (optional method — checked before use).
 * Accumulates EventEntry[] sorted by eventTime (or lastTimestamp/firstTimestamp) desc.
 * Dedup key: metadata.uid (primary) with composite-key fallback (reason+source+kind+name+message)
 * for pre-1.19 K8s clusters or defensive coverage of absent UIDs.
 * Capped by maxEvents (default MAX_DETAIL_EVENTS = 500). Generation counter prevents stale callbacks.
 * Lifecycle managed by useDetailSubscriptions orchestrator.
 */
import { ref, type Ref, type MaybeRefOrGetter, toValue } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useSubscriptionLifecycle } from '@/composables/useSubscriptionLifecycle'
import type { EventEntry, ResourceEventsRequest } from '@/services/adapters/types'

/**
 * Default maximum number of events retained on the detail page.
 *
 * Exported so `EventsSection.vue` can import it as the prop default — single
 * source of truth, no hardcoded duplication across the component file.
 *
 * Chosen to match K8s default `--event-ttl=1h` realistic ceiling (~100-200
 * events/hour on active resources) with 2-5× headroom. Follows the pattern
 * of `MAX_EVENT_BUFFER` / `MAX_CONCURRENT_STATS` in `healthTypes.ts`.
 */
export const MAX_DETAIL_EVENTS = 500

export interface UseDetailEventsOptions {
  clusterId: MaybeRefOrGetter<string>
  namespace: MaybeRefOrGetter<string | undefined>
  /** K8s kind (e.g. "Pod", "Deployment") — maps to proto `kind` field */
  resourceKind: MaybeRefOrGetter<string>
  resourceName: MaybeRefOrGetter<string>
  /** Maximum events to accumulate (default: MAX_DETAIL_EVENTS = 500). Kept configurable for tests and debug scenarios. */
  maxEvents?: number
}

export interface UseDetailEventsReturn {
  events: Ref<EventEntry[]>
  isAvailable: boolean  // false when adapter lacks watchResourceEvents
  start: () => void
  stop: () => void
}

/**
 * Dedup key: K8s metadata.uid is the primary contract. Falls back to a composite key that
 * INCLUDES message so that two distinct K8s Event resources with identical reason+source+
 * involvedObject but different message text are NOT collapsed into one row (that was the
 * original bug).
 *
 * Note: empty-string UID is already coerced to undefined at the mapper layer
 * (grpcWeb-mappers-sessions.ts uses `entry.uid || undefined`; Go side uses `json:"uid,omitempty"`),
 * so by the time events reach this function an empty UID is always `undefined` and `??`
 * routes correctly to the composite fallback.
 *
 * Exported so unit tests can import and test the pure function in isolation.
 */
export function eventKey(e: EventEntry): string {
  return e.uid ?? `${e.reason}|${e.source ?? ''}|${e.involvedObjectKind ?? ''}|${e.involvedObjectName ?? ''}|${e.involvedObjectNamespace ?? ''}|${e.message}`
}

/**
 * Sort key: eventTime (K8s Events v1 API primary timestamp) is preferred.
 * Falls back to lastTimestamp, then firstTimestamp, then 0.
 * Sort is descending (newest first).
 *
 * Exported for pure-function tests.
 */
export function eventSortTs(e: EventEntry): number {
  const ts = e.eventTime ?? e.lastTimestamp ?? e.firstTimestamp
  return ts ? new Date(ts).getTime() : 0
}

export function useDetailEvents(options: UseDetailEventsOptions): UseDetailEventsReturn {
  const adapter = useScoutClient()
  const maxEvents = options.maxEvents ?? MAX_DETAIL_EVENTS
  const isAvailable = !!adapter.watchResourceEvents

  const events = ref<EventEntry[]>([])
  let stopStream: (() => void) | null = null
  let subscriptionGen = 0

  // Layer 4 of the subscription lifecycle: force-resubscribe on App Nap / clock-skew.
  // The skew listener is attached on first start() and torn down in stop().
  let stopSkewListener: (() => void) | null = null
  const lifecycle = useSubscriptionLifecycle()

  function start() {
    if (!adapter.watchResourceEvents) return
    // Stop existing stream without clearing accumulated events (reconnect-safe)
    stopStream?.()
    stopStream = null

    // Attach skew listener lazily on first start; it triggers a fresh start()
    // when the JS detects App-Nap-class hibernation (which the Wails reaper
    // would have already used to cancel our backend goroutine).
    if (!stopSkewListener) {
      stopSkewListener = lifecycle.onClockSkew(() => {
        console.log('[useDetailEvents] clock skew detected — forcing resubscribe')
        start()
      })
    }

    const gen = ++subscriptionGen

    const request: ResourceEventsRequest = {
      clusterId: toValue(options.clusterId),
      namespace: toValue(options.namespace) ?? '',  // '' for cluster-scoped resources (e.g., Node)
      resourceType: toValue(options.resourceKind),
      resourceName: toValue(options.resourceName),
    }

    stopStream = adapter.watchResourceEvents(
      request,
      (entry: EventEntry) => {
        if (gen !== subscriptionGen) return
        // Watch diagnostics are not Kubernetes Events and must not become blank rows.
        if (entry.streamEventType && entry.streamEventType !== 'EVENT') return

        // Dedup: replace existing event with same key (K8s updates count/timestamps)
        const key = eventKey(entry)
        const current = [...events.value]
        const dupeIdx = current.findIndex(e => eventKey(e) === key)
        if (dupeIdx !== -1) {
          current.splice(dupeIdx, 1, entry)
        } else {
          current.push(entry)
        }

        // Sort by eventTime/lastTimestamp desc, trim to maxEvents
        current.sort((a, b) => eventSortTs(b) - eventSortTs(a))
        events.value = current.slice(0, maxEvents)
      },
      (reason) => {
        // Auto-reconnect on stream end (network error, server restart)
        if (gen !== subscriptionGen) return  // Stale stream — ignore
        console.warn(`[useDetailEvents] Stream ended: ${reason}, reconnecting...`)
        setTimeout(() => {
          if (gen === subscriptionGen) start()  // Only if no newer start()/stop() happened
        }, 2000)
      }
    )
  }

  function stop() {
    subscriptionGen++
    stopStream?.()
    stopStream = null
    if (stopSkewListener) {
      stopSkewListener()
      stopSkewListener = null
    }
    events.value = []
  }

  // Note: no onUnmounted here — lifecycle is managed by the orchestrator
  // (useDetailSubscriptions) which calls stop() on unmount for all composables.
  // This avoids double stop() calls on unmount.

  return { events, isAvailable, start, stop }
}
