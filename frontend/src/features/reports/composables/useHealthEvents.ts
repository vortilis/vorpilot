/**
 * useHealthEvents.ts — Warning events via WatchNamespaceEvents streaming.
 *
 * Server filter: watchNamespaceEvents({ types: ["Warning"] }) — only Warning events.
 * Client filter: isRelevantHealthEvent() — Pod/Node kinds + known critical/warning reasons.
 * Ring buffer: max MAX_EVENT_BUFFER events, oldest evicted first (memory protection).
 * Dedup: K8s metadata.uid is primary key; composite fallback (reason+kind+ns+name+source+message)
 *        covers pre-1.19 clusters and defensive coverage of absent UIDs.
 *        Replace in-place on dupe to avoid summing stale + fresh counts in groupEventsByReason.
 * Groups by reason with severity classification (Critical/Warning).
 * Time filter: sinceMinutes ref controls server-side time window (Scout filters before streaming).
 * Stale filter: hideStale ref — when true, computed excludes events with firstTimestamp > 1 hour.
 *
 * Limitation: watchNamespaceEvents has no onStreamEnd callback (unlike watchResources).
 * Stream loss = silent stop. Buffered data persists. Reconnect on cluster switch only.
 *
 * SWR: the ring buffer is retained across a same-cluster re-subscribe (stop() no longer clears it),
 * so Alerts don't blank when the orchestrator tears down and restarts subscriptions (e.g. a
 * subscription-gate flap). The buffer is cleared only when the cluster actually changes (start()),
 * the time window changes (sinceMinutes watch), or the composable unmounts.
 */
import { ref, computed, watch, onUnmounted, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { groupEventsByReason, isRelevantHealthEvent } from '../lib/healthAggregation'
import { MAX_EVENT_BUFFER } from '../lib/healthTypes'
import type { EventGroup } from '../lib/healthTypes'
import type { EventEntry } from '@/services/adapters/types'

/** Max age of firstTimestamp before event is considered stale (1 hour in ms). */
const STALE_THRESHOLD_MS = 60 * 60_000

export function useHealthEvents(clusterId: Ref<string>, sinceMinutes: Ref<number | null>, hideStale: Ref<boolean>) {
  const adapter = useScoutClient()

  // Ring buffer — bounded array, oldest evicted when full
  const eventBuffer = ref<EventEntry[]>([])

  const eventGroups = computed<EventGroup[]>(() => {
    let events = eventBuffer.value
    if (hideStale.value) {
      const cutoff = Date.now() - STALE_THRESHOLD_MS
      events = events.filter(e => {
        if (!e.firstTimestamp) return true
        return new Date(e.firstTimestamp).getTime() >= cutoff
      })
    }
    return groupEventsByReason(events)
  })

  let stopStream: (() => void) | null = null
  let subscriptionGen = 0
  // SWR: cluster this composable last buffered events for. A restart against the SAME cluster
  // keeps the buffer (see start()); only a real cluster change drops the previous events.
  let lastClusterId: string | null = null

  function start() {
    if (!adapter.watchNamespaceEvents) return
    stop()

    // Blank the buffer only on an actual cluster change — a same-cluster re-subscribe keeps the
    // last-known events visible so Alerts don't flicker on every restart. Window changes clear
    // explicitly in the sinceMinutes watch below.
    if (clusterId.value !== lastClusterId) {
      eventBuffer.value = []
      lastClusterId = clusterId.value
    }

    const gen = ++subscriptionGen

    stopStream = adapter.watchNamespaceEvents(
      {
        clusterId: clusterId.value,
        namespace: '',   // all namespaces
        types: ['Warning'],
        sinceMinutes: sinceMinutes.value ?? undefined,
      },
      (entry: EventEntry) => {
        // Generation counter: ignore stale callbacks (defense-in-depth, matches useHealthNodes pattern)
        if (gen !== subscriptionGen) return
        // Client-side filter: only Pod/Node + known critical/warning reasons
        if (!isRelevantHealthEvent(entry)) return

        // Dedup: K8s sends updated events with growing .count for the same resource+reason.
        // Primary: metadata.uid (stable across updates to the same Event resource).
        // Fallback: composite with message (pre-1.19 K8s or defensive).
        // Empty-UID is already `undefined` by the time we get here (mapper coerces via
        // `entry.uid || undefined`), so `entry.uid ? ... : ...` routes correctly.
        const dupeIdx = entry.uid
          ? eventBuffer.value.findIndex(e => e.uid === entry.uid)
          : eventBuffer.value.findIndex(e =>
              e.reason === entry.reason &&
              e.source === entry.source &&
              e.involvedObjectKind === entry.involvedObjectKind &&
              e.involvedObjectName === entry.involvedObjectName &&
              e.involvedObjectNamespace === entry.involvedObjectNamespace &&
              e.message === entry.message
            )
        if (dupeIdx >= 0) {
          eventBuffer.value.splice(dupeIdx, 1, entry)
        } else {
          // Ring buffer: evict oldest if full
          if (eventBuffer.value.length >= MAX_EVENT_BUFFER) {
            eventBuffer.value.shift()
          }
          eventBuffer.value.push(entry)
        }
      }
    )
  }

  function stop() {
    subscriptionGen++ // invalidate stale callbacks
    stopStream?.()
    stopStream = null
    // Buffer intentionally retained (SWR) — cleared on cluster change (start), window change
    // (sinceMinutes watch), or teardown (onUnmounted). Blanking here is what made Alerts flicker
    // on every same-cluster re-subscribe.
  }

  // Restart stream when sinceMinutes changes (user changed dropdown). The previous window's
  // events are no longer authoritative — clear explicitly so the server re-streams the new window.
  watch(sinceMinutes, () => {
    if (stopStream) {
      eventBuffer.value = []
      start() // start() calls stop() internally
    }
  })

  onUnmounted(() => {
    stop()
    eventBuffer.value = []  // explicit teardown clear (stop() no longer blanks)
  })

  return {
    eventGroups,
    start,
    stop,
  }
}
