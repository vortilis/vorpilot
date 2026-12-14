// useResourceLogs.ts - Composable for log streaming.
//
// Provides reactive log buffer with:
// - subscribePod() / subscribeController() for starting streams
// - stop() / resume() for the user's pause; suspend() / resumeSuspended() for
//   a system pause (hidden KeepAlive tab) that continues where it left off
// - failed: the stream ended for good; resume() is the user's retry
// - a reopened stream with a time range continues from the last line, but
//   never before the range: what it skips is marked by a gap line
// - Buffer limit (maxLines) to prevent memory leaks
// - Post-buffer filter (substring or regex) with dual-ring-buffer design
//   so the per-batch hot path stays O(pending) instead of O(buffer)
// - Automatic cleanup on unmount
//
// Find / highlight inside the displayed buffer is delegated to xterm.js'
// search-addon via LogsTerminal; the filter here is structural -- it hides
// non-matching lines outright so wide queries don't blow up the highlight
// budget (search-addon caps decorations at 200).
//
// Buffer model:
//   rawBuffer ......... ring trimmed to maxLines, holds every entry the
//                       backend gave us; used to rebuild filteredBuffer
//                       when the filter pattern changes.
//   filteredBuffer .... independent ring trimmed to maxLines, holds the
//                       subset of rawBuffer that matched the active
//                       filter at the time of arrival. Independence means
//                       a matched entry may outlive its raw counterpart
//                       through ring rollover (desirable -- if the user
//                       set a filter, those matches are the signal).
//   logs (ref) ........ public reactive view, reassigned on every flush
//                       to one of the two buffers (shared reference when
//                       filter is off so memory + reactivity overhead are
//                       identical to the un-filtered baseline).

import { ref, onUnmounted } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useSubscriptionLifecycle } from '@/composables/useSubscriptionLifecycle'
import { onIdentityChange } from '@/composables/useIdentityChange'
import { stripAnsi } from '@/lib/parseAnsi'
import { formatLogTimestamp } from '@/lib/format-utils'
import type { LogEntry, PodLogsRequest, ControllerLogsRequest, PodLifecycleInfo } from '@/services/adapters/types'

export interface UseResourceLogsOptions {
  maxLines?: number  // Buffer limit (default: 1000)
  onPodChange?: (info: PodLifecycleInfo) => void  // Callback for POD_ADDED/POD_REMOVED
}

/** Escape a substring so it can be fed to RegExp as a literal pattern. */
function escapeRegex(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

export function useResourceLogs(options: UseResourceLogsOptions = {}) {
  const client = useScoutClient()

  // ── Internal buffers (plain arrays so we can mutate without ref overhead).
  // logs.value is reassigned to point at one of them on every flush; the
  // arrays themselves never escape the composable.
  let rawBuffer: LogEntry[] = []
  let filteredBuffer: LogEntry[] = []

  const logs = ref<LogEntry[]>([])
  const status = ref<'idle' | 'streaming' | 'reconnecting' | 'paused' | 'error'>('idle')
  const error = ref<string | null>(null)
  // The stream ended for good (a refused cluster or credential, a missing pod):
  // nothing retries it; only a new subscription (resume) does. A controller
  // stream in 'error' after one pod closed is not failed — its other pods
  // still stream.
  const failed = ref(false)

  /**
   * Monotonic counter incremented whenever the contents of `logs` are
   * STRUCTURALLY rebuilt rather than appended:
   *   - setFilter (filteredBuffer rebuilt from rawBuffer, or filter cleared
   *     and logs switches back to rawBuffer view)
   *   - subscribePod / subscribeController (full reset to empty buffers)
   *   - clear()
   *
   * LogsTerminal's delta watcher cannot detect this on its own: its
   * lastWritten cursor remains valid against the NEW logs array, so it
   * computes a wrong delta (e.g. after un-filtering, the cursor lands in
   * the middle of rawBuffer and xterm only gets new tail — old raw entries
   * never written). Bumping this key gives consumers an explicit "drop
   * delta state, replay everything" signal.
   */
  const replayKey = ref(0)

  // ── Filter state. Compiled regex is cached on every setFilter() so the
  // hot path uses a ready RegExp instead of recompiling per-entry.
  const filter = ref<string>('')
  const useFilterRegex = ref<boolean>(false)
  const filterValid = ref<boolean>(true)
  let compiledFilter: RegExp | null = null

  let maxLines = options.maxLines ?? 1000
  let unsubscribe: (() => void) | null = null
  let lastPodRequest: PodLogsRequest | null = null
  let lastControllerRequest: ControllerLogsRequest | null = null
  let subscriptionGen = 0
  let retryTimer: ReturnType<typeof setTimeout> | null = null
  let retryAttempts = 0
  let retryablePodClose = false
  let completedPodContainer = false
  // A gap line is the last thing written: a retry that fails again adds none.
  let gapPending = false
  // When the stream stopped delivering (Date.now()): a pause, a hidden tab, the
  // first end of an outage. Failed retries keep it; the next delivered entry
  // clears it (retryRequest).
  let stoppedAt: number | null = null
  let disposed = false
  // True only while a live stream is stopped by suspend(). A user pause never
  // sets it, so resumeSuspended() cannot override the user's choice.
  let suspended = false

  type ReplayBoundary = { timestamp: string; countsAtTimestamp: Map<string, number> }
  // Keep the accepted high-water mark even when Clear hides the visible buffer.
  // Only suppress lines while replaying after an explicit reconnect signal.
  const highWatermarks = new Map<string, ReplayBoundary>()
  let replayBoundaries: Map<string, ReplayBoundary> | null = null
  let retryCursorTime: string | undefined

  function sourceKey(entry: LogEntry): string {
    return `${entry.podName ?? lastPodRequest?.podName ?? ''}\u0000${entry.containerName ?? ''}\u0000${entry.stream ?? ''}`
  }

  function lineKey(entry: LogEntry): string {
    return `${entry.fromPrevious ? 'previous' : 'current'}\u0000${entry.message}`
  }

  function compareTimestamps(left: string, right: string): number {
    const leftMs = Date.parse(left)
    const rightMs = Date.parse(right)
    if (!Number.isFinite(leftMs) || !Number.isFinite(rightMs)) return left.localeCompare(right)
    if (leftMs !== rightMs) return leftMs - rightMs
    const nanos = (value: string) => Number((/\.(\d+)/.exec(value)?.[1] ?? '').padEnd(9, '0').slice(0, 9))
    return nanos(left) - nanos(right)
  }

  function prepareReplayBoundary(source?: string): void {
    flushLogs()
    const clone = (boundary: ReplayBoundary): ReplayBoundary => ({
      timestamp: boundary.timestamp,
      countsAtTimestamp: new Map(boundary.countsAtTimestamp),
    })
    if (source !== undefined) {
      replayBoundaries ??= new Map()
      const boundary = highWatermarks.get(source)
      if (boundary) replayBoundaries.set(source, clone(boundary))
      else replayBoundaries.delete(source)
      return
    }
    replayBoundaries = new Map([...highWatermarks].map(([key, boundary]) => [key, clone(boundary)]))
    const boundaries = new Map<string, string>()
    // Filtered matches may outlive the raw ring. Include them so a replay does
    // not duplicate lines that remain visible only in the filtered view. A gap
    // line is ours, not a source's: it moves no cursor.
    for (const entry of new Set([...rawBuffer, ...filteredBuffer])) {
      if (!entry.timestamp || entry.gap) continue
      const source = sourceKey(entry)
      const boundary = boundaries.get(source)
      if (!boundary || compareTimestamps(entry.timestamp, boundary) > 0) {
        boundaries.set(source, entry.timestamp)
      }
    }
    // A global ring can evict a quiet sibling while a noisy source keeps
    // advancing. Its retained high-water is still needed to avoid a gap.
    for (const [key, boundary] of highWatermarks) {
      const current = boundaries.get(key)
      if (!current || compareTimestamps(boundary.timestamp, current) > 0) {
        boundaries.set(key, boundary.timestamp)
      }
    }
    const timestamps = [...boundaries.values()]
    const earliest = timestamps.length ? Math.min(...timestamps.map(Date.parse)) : NaN
    retryCursorTime = Number.isFinite(earliest) ? new Date(Math.max(0, earliest - 1)).toISOString() : undefined
  }

  function retrySinceTime(): string | undefined {
    return rawBuffer.some(entry => !entry.timestamp) ? undefined : retryCursorTime
  }

  /**
   * The request a reopened stream sends: from the cursor, but never before the
   * request's time range (sinceSeconds). A tab hidden for an hour, or an outage
   * as long, would otherwise load all of it — Scout bounds a follow stream by
   * time only. A cursor older than the range sends the range itself, which
   * Scout measures on its own clock (the replay boundaries drop what is shown
   * already); a sinceTime from this browser's clock would lose lines to a
   * clock ahead of the cluster's.
   *
   * The cursor is the oldest source's, so a quiet container can put it before
   * the range while the stream never stopped: only a stream that stopped
   * delivering before the range began (stoppedAt) skipped lines, and only
   * then is one gap line written, at the range's start — after every line
   * shown, since all of them came before the stop. A retry that fails again
   * adds no second one.
   */
  function retryRequest<T extends PodLogsRequest | ControllerLogsRequest>(request: T, sinceTime: string): T {
    const range = request.sinceSeconds ?? 0
    const rangeStart = Date.now() - range * 1000
    if (range <= 0 || Date.parse(sinceTime) >= rangeStart) {
      return { ...request, sinceTime, sinceSeconds: undefined, tailLines: undefined }
    }
    if (stoppedAt !== null && stoppedAt < rangeStart && !gapPending) {
      gapPending = true
      pendingLogs.push({
        timestamp: new Date(rangeStart).toISOString(), gap: true,
        message: `··· lines older than the selected ${rangeLabel(range)} range were skipped ···`,
      })
      if (!flushTimeout) flushTimeout = setTimeout(flushLogs, BATCH_INTERVAL)
    }
    return { ...request, sinceTime: undefined, tailLines: undefined }
  }

  function rangeLabel(seconds: number): string {
    return seconds % 3600 === 0 ? `${seconds / 3600}h` : `${Math.round(seconds / 60)}m`
  }

  /** A gap line stays visible whatever the filter: it explains what is missing. */
  function matchesFilter(entry: LogEntry, re: RegExp): boolean {
    return entry.gap === true || re.test(entry.message)
  }

  function isReplay(entry: LogEntry): boolean {
    if (!entry.timestamp || !replayBoundaries) return false
    const source = sourceKey(entry)
    const boundary = replayBoundaries.get(source)
    if (!boundary) return false
    const order = compareTimestamps(entry.timestamp, boundary.timestamp)
    if (order < 0) return true
    if (order > 0) {
      // The reopened Kubernetes stream is expected to be monotonic for this
      // source. Retain its floor so late buffered replay cannot move backward;
      // equal-timestamp live duplicates remain allowed after catch-up.
      boundary.timestamp = entry.timestamp
      boundary.countsAtTimestamp.clear()
      return false
    }
    const key = lineKey(entry)
    const remaining = boundary.countsAtTimestamp.get(key) ?? 0
    if (remaining === 0) return false
    boundary.countsAtTimestamp.set(key, remaining - 1)
    return true
  }

  function recordAcceptedEntry(entry: LogEntry): void {
    if (!entry.timestamp) return
    const source = sourceKey(entry)
    const key = lineKey(entry)
    let boundary = highWatermarks.get(source)
    if (!boundary) {
      boundary = { timestamp: entry.timestamp, countsAtTimestamp: new Map([[key, 1]]) }
    } else {
      const order = compareTimestamps(entry.timestamp, boundary.timestamp)
      if (order > 0) {
        boundary.timestamp = entry.timestamp
        boundary.countsAtTimestamp.clear()
      }
      if (order >= 0) {
        boundary.countsAtTimestamp.set(key, (boundary.countsAtTimestamp.get(key) ?? 0) + 1)
      }
    }
    highWatermarks.delete(source)
    highWatermarks.set(source, boundary)
    // Bounds matter for long-lived controller streams with high Pod churn.
    while (boundary.countsAtTimestamp.size > 64) {
      boundary.countsAtTimestamp.delete(boundary.countsAtTimestamp.keys().next().value!)
    }
    const sourceLimit = Math.max(64, Math.min(2048, maxLines * 2))
    while (highWatermarks.size > sourceLimit) {
      const evicted = highWatermarks.keys().next().value!
      highWatermarks.delete(evicted)
      replayBoundaries?.delete(evicted)
    }
  }

  function dropPodSources(podName: string): void {
    const prefix = `${podName}\u0000`
    for (const source of highWatermarks.keys()) {
      if (source.startsWith(prefix)) highWatermarks.delete(source)
    }
    if (replayBoundaries) {
      for (const source of replayBoundaries.keys()) {
        if (source.startsWith(prefix)) replayBoundaries.delete(source)
      }
    }
  }

  function cancelRetry(): void {
    if (retryTimer) clearTimeout(retryTimer)
    retryTimer = null
  }

  // Batching: accumulate logs and flush every 300ms to reduce reactivity overhead
  const BATCH_INTERVAL = 300
  let pendingLogs: LogEntry[] = []
  let flushTimeout: ReturnType<typeof setTimeout> | null = null

  // ── Filter helpers ───────────────────────────────────────────────────────

  function recompileFilter(): void {
    if (!filter.value) {
      compiledFilter = null
      filterValid.value = true
      return
    }
    try {
      compiledFilter = new RegExp(
        useFilterRegex.value ? filter.value : escapeRegex(filter.value),
        'i',
      )
      filterValid.value = true
    } catch {
      // Invalid regex while the user is mid-type -- fall back to "filter off"
      // and surface invalidity to the UI for an amber input affordance.
      compiledFilter = null
      filterValid.value = false
    }
  }

  function rebuildFiltered(): void {
    if (!compiledFilter) {
      filteredBuffer = []
      logs.value = rawBuffer
      return
    }
    const re = compiledFilter
    filteredBuffer = rawBuffer.filter(e => matchesFilter(e, re))
    if (filteredBuffer.length > maxLines) {
      filteredBuffer = filteredBuffer.slice(-maxLines)
    }
    logs.value = filteredBuffer
  }

  /**
   * Update the active filter. Compiles the pattern, then rebuilds the
   * filteredBuffer in one O(N) pass. Callers should debounce in the UI
   * layer if the user is typing.
   */
  function setFilter(pattern: string, useRegex: boolean): void {
    const prevPattern = filter.value
    const prevUseRegex = useFilterRegex.value
    filter.value = pattern
    useFilterRegex.value = useRegex
    recompileFilter()
    rebuildFiltered()
    // Only bump replayKey if the effective filter state actually changed --
    // a no-op setFilter (same pattern + same mode, e.g. from the syncing
    // watcher in LogsPanel) must not force a needless xterm replay.
    if (pattern !== prevPattern || useRegex !== prevUseRegex) {
      replayKey.value++
    }
  }

  // ── Flush hot path ───────────────────────────────────────────────────────

  function flushLogs() {
    if (pendingLogs.length === 0) return

    // Always extend rawBuffer + ring trim. Reassign rather than push so any
    // future raw-watching consumer would notice; cheap when matched-pending
    // is empty because filteredBuffer doesn't get touched.
    rawBuffer = rawBuffer.concat(pendingLogs)
    if (rawBuffer.length > maxLines) rawBuffer = rawBuffer.slice(-maxLines)

    if (compiledFilter) {
      const re = compiledFilter
      // Filter only the just-arrived batch -- amortised cost is O(pending),
      // not O(buffer). The "matched entry rolled out of raw but still in
      // filtered" invariant is acceptable: when a user sets a filter, those
      // matches ARE the signal they're looking at.
      let matchedPending: LogEntry[] | null = null
      for (const entry of pendingLogs) {
        if (matchesFilter(entry, re)) {
          if (!matchedPending) matchedPending = []
          matchedPending.push(entry)
        }
      }
      if (matchedPending) {
        filteredBuffer = filteredBuffer.concat(matchedPending)
        if (filteredBuffer.length > maxLines) {
          filteredBuffer = filteredBuffer.slice(-maxLines)
        }
        // Only reassign logs.value when filteredBuffer actually moved --
        // batches with zero matches cost nothing downstream.
        logs.value = filteredBuffer
      }
    } else {
      // Filter off: logs.value tracks rawBuffer. Every flush produces a new
      // array (concat above), so the ref reassignment is genuine and the
      // delta watcher in LogsTerminal sees the new reference.
      logs.value = rawBuffer
    }

    pendingLogs = []
    flushTimeout = null
  }

  function cancelFlush() {
    if (flushTimeout) {
      clearTimeout(flushTimeout)
      flushTimeout = null
    }
    pendingLogs = []
  }

  function setMaxLines(limit: number) {
    maxLines = limit
    if (rawBuffer.length > maxLines) rawBuffer = rawBuffer.slice(-maxLines)
    if (filteredBuffer.length > maxLines) filteredBuffer = filteredBuffer.slice(-maxLines)
    logs.value = compiledFilter ? filteredBuffer : rawBuffer
  }

  /**
   * Format log entries as plain text for clipboard copy.
   * Strips ANSI codes, includes timestamp/pod/container metadata.
   * Uses shared formatLogTimestamp() for consistent timestamp formatting.
   */
  function formatLogsForCopy(entries: LogEntry[]): string {
    return entries
      .map(entry => {
        const parts: string[] = []
        if (entry.timestamp) {
          parts.push(formatLogTimestamp(entry.timestamp))
        }
        if (entry.podName) parts.push(`[${entry.podName}]`)
        if (entry.containerName) parts.push(`[${entry.containerName}]`)
        parts.push(stripAnsi(entry.message))
        return parts.join(' ')
      })
      .join('\n')
  }

  /**
   * Resume streaming without clearing existing log buffer.
   * Used by resumeSuspended() after a hidden KeepAlive tab is shown again,
   * to continue receiving logs without wiping the existing buffer.
   *
   * Unlike resume() which calls subscribePod/subscribeController
   * (which reset both buffers), this only re-subscribes the underlying
   * stream, preserving all buffered logs (raw + filtered).
   *
   * Captures the retained boundary so replayed lines from the new stream
   * are not appended twice.
   */
  function softResume() {
    if (status.value !== 'paused') return

    cancelRetry()
    subscriptionGen++
    retryAttempts = 0
    failed.value = false
    retryablePodClose = false
    completedPodContainer = false
    prepareReplayBoundary()
    status.value = 'streaming'
    error.value = null
    if (lastPodRequest || lastControllerRequest) startStream(subscriptionGen, true)
  }

  // Internal: handle incoming log entry
  function onLogEntry(entry: LogEntry) {
    // Handle special events
    if (entry.eventType === 'RECONNECTED') {
      prepareReplayBoundary(sourceKey(entry))
      error.value = null
      status.value = 'streaming'
      retryAttempts = 0
      stoppedAt = null
      return
    }

    if (entry.eventType === 'ERROR' || entry.eventType === 'CLOSED') {
      // Flush buffered lines BEFORE any state change. A terminated
      // pod delivers all its logs in one burst immediately followed by CLOSED;
      // if logs.value is still empty when the status flips, <LogsTerminal>
      // unmounts (LogsPanel v-if) and the remount skips replay (attach() sees
      // the retained-but-empty xterm instance → isReconnect=true) → 0 lines.
      // Flushing synchronously keeps logs.length>0 so the terminal stays
      // mounted and its delta-watcher writes the lines.
      flushLogs()

      if (entry.eventType === 'CLOSED') {
        const code = entry.errorCode
        if (code === 'AUTHENTICATION_FAILED' || code === 'PERMISSION_DENIED' ||
          (lastPodRequest && (code === 'POD_NOT_FOUND' || code === 'POD_DELETED' || code === 'CONTAINER_NOT_FOUND'))) {
          failed.value = true
        } else if (lastPodRequest && code === 'CONTAINER_TERMINATED') {
          completedPodContainer = true
        } else if (lastPodRequest) {
          retryablePodClose = true
        }
        // A cleanly terminated container is NOT an error — its stream
        // legitimately ends (Job done, pod Failed/Succeeded, crashed-and-exited).
        // Only a genuine failure close (pod deleted mid-stream, timeout, auth…)
        // is surfaced as a panel error.
        if (code === 'CONTAINER_TERMINATED') {
          if (!retryablePodClose && !failed.value) error.value = null
          // Single-pod: the only stream ended → idle (no error bar).
          // Controller: this is one pod of many; siblings may still be
          // streaming, so leave the panel status untouched.
          if (lastPodRequest !== null && !retryablePodClose && !failed.value) status.value = 'idle'
        } else {
          error.value = entry.errorMessage ?? 'Stream closed'
          status.value = 'error'
        }
      } else {
        // ERROR (transient/permanent): surface the message but do not flip the
        // panel status — only CLOSED is terminal (matches prior behaviour).
        error.value = entry.errorMessage ?? 'Stream error'
        // CLUSTER_UNAVAILABLE from the transport is Scout refusing the
        // cluster itself (hidden or gone) — retrying cannot help.
        if (entry.errorCode === 'AUTHENTICATION_FAILED' || entry.errorCode === 'PERMISSION_DENIED' ||
          (entry.errorCode === 'CLUSTER_UNAVAILABLE' && entry.transportError) ||
          ((entry.errorCode === 'POD_NOT_FOUND' || entry.errorCode === 'CONTAINER_NOT_FOUND') &&
            (lastPodRequest !== null || entry.transportError))) {
          failed.value = true
          status.value = 'error'
        }
      }
      return
    }

    // The stream delivers again (retryRequest).
    stoppedAt = null
    if (status.value === 'reconnecting') {
      // Even a deduplicated replay proves the replacement stream is delivering.
      status.value = 'streaming'
      error.value = null
      retryAttempts = 0
    }

    if (entry.eventType === 'POD_ADDED' || entry.eventType === 'POD_REMOVED') {
      if (entry.eventType === 'POD_REMOVED' && entry.podLifecycle?.podName) {
        dropPodSources(entry.podLifecycle.podName)
      }
      if (entry.podLifecycle) {
        options.onPodChange?.(entry.podLifecycle)
      }
      return
    }

    if (entry.eventType === 'CONTROLLER_DELETED') {
      failed.value = true
      status.value = 'error'
      error.value = entry.errorMessage ?? 'Controller deleted'
      return
    }

    if (isReplay(entry)) return
    recordAcceptedEntry(entry)
    retryAttempts = 0
    gapPending = false

    // Add to pending batch (will be flushed every BATCH_INTERVAL ms).
    // The whole entry is pushed, so entry.fromPrevious passes
    // through untouched to formatLog. Previous-dump multiplicity is preserved
    // on the initial stream; replay suppression starts only after reconnect.
    pendingLogs.push(entry)

    // Schedule flush if not already scheduled
    if (!flushTimeout) {
      flushTimeout = setTimeout(flushLogs, BATCH_INTERVAL)
    }
  }

  function onStreamEnd(gen: number, reason: 'error' | 'closed' = 'error'): void {
    if (disposed || gen !== subscriptionGen || status.value === 'paused' || failed.value) return
    if (lastPodRequest && !retryablePodClose && completedPodContainer && reason === 'closed') return
    const request = lastPodRequest ?? lastControllerRequest
    if (!request || request.follow === false || (request.timeoutSeconds ?? 0) > 0) {
      status.value = 'idle'
      return
    }
    if (retryTimer) return

    stoppedAt ??= Date.now()
    status.value = 'reconnecting'
    error.value ??= 'Log stream ended; reconnecting…'
    const baseDelay = Math.min(1000 * 2 ** Math.min(retryAttempts, 5), 30_000)
    retryAttempts++
    const delay = Math.min(30_000, baseDelay + Math.floor(Math.random() * baseDelay * 0.2))
    retryTimer = setTimeout(() => {
      retryTimer = null
      if (disposed || gen !== subscriptionGen || status.value === 'paused') return
      prepareReplayBoundary()
      unsubscribe?.()
      unsubscribe = null
      subscriptionGen++
      failed.value = false
      retryablePodClose = false
      completedPodContainer = false
      startStream(subscriptionGen, true)
    }, delay)
  }

  function startStream(gen: number, retry: boolean): void {
    const sinceTime = retry ? retrySinceTime() : undefined
    const onEntry = (entry: LogEntry) => {
      if (!disposed && gen === subscriptionGen && status.value !== 'paused') onLogEntry(entry)
    }
    const onEnd = (reason: 'error' | 'closed') => onStreamEnd(gen, reason)
    try {
      if (lastPodRequest) {
        const request = retry && sinceTime ? retryRequest(lastPodRequest, sinceTime) : lastPodRequest
        unsubscribe = client.watchPodLogs?.(request, onEntry, onEnd) ?? null
      } else if (lastControllerRequest) {
        const request = retry && sinceTime ? retryRequest(lastControllerRequest, sinceTime) : lastControllerRequest
        unsubscribe = client.watchControllerLogs?.(request, onEntry, onEnd) ?? null
      }
      if (!unsubscribe) {
        failed.value = true
        status.value = 'error'
        error.value = 'Log streaming is unavailable'
      }
    } catch (cause) {
      error.value = cause instanceof Error ? cause.message : String(cause)
      onStreamEnd(gen)
    }
  }

  function resetBuffers(preserveCursor = false): void {
    rawBuffer = []
    filteredBuffer = []
    logs.value = []
    gapPending = false
    if (!preserveCursor) {
      highWatermarks.clear()
      replayBoundaries = null
      retryCursorTime = undefined
      stoppedAt = null
    }
    replayKey.value++
  }

  function subscribePod(request: PodLogsRequest) {
    suspended = false
    cancelRetry()
    subscriptionGen++
    if (unsubscribe) unsubscribe()
    unsubscribe = null
    cancelFlush()  // Clear pending batch on new subscription
    resetBuffers()
    retryAttempts = 0
    failed.value = false
    retryablePodClose = false
    completedPodContainer = false
    status.value = 'streaming'
    error.value = null
    lastPodRequest = { ...request }
    lastControllerRequest = null
    startStream(subscriptionGen, false)
  }

  function subscribeController(request: ControllerLogsRequest) {
    suspended = false
    cancelRetry()
    subscriptionGen++
    if (unsubscribe) unsubscribe()
    unsubscribe = null
    cancelFlush()  // Clear pending batch on new subscription
    resetBuffers()
    retryAttempts = 0
    failed.value = false
    retryablePodClose = false
    completedPodContainer = false
    status.value = 'streaming'
    error.value = null
    lastControllerRequest = { ...request }
    lastPodRequest = null
    startStream(subscriptionGen, false)
  }

  function clear() {
    cancelFlush()
    resetBuffers(true)
  }

  function halt() {
    cancelRetry()
    // An outage under way keeps its earlier stop.
    stoppedAt ??= Date.now()
    subscriptionGen++
    if (unsubscribe) {
      unsubscribe()
      unsubscribe = null
    }
    flushLogs()  // Flush remaining logs before stopping
    status.value = 'paused'
  }

  /** User pause. Resuming it is an explicit user action (resume()). */
  function stop() {
    suspended = false
    halt()
  }

  function resume() {
    if (lastPodRequest) subscribePod(lastPodRequest)
    else if (lastControllerRequest) subscribeController(lastControllerRequest)
  }

  /**
   * System pause for a view that is hidden but kept alive (KeepAlive tab
   * switch). Only a live stream is suspended: a user pause, a finished or
   * fatally failed stream, and an idle view are left as they are. A controller
   * stream shows one pod's CLOSED as 'error' while its other pods keep
   * streaming, so 'error' without a fatal close still has a live subscription
   * to close: that status is set only while the stream continues, and its end
   * moves the view on to 'reconnecting' or 'idle' (onStreamEnd).
   */
  function suspend() {
    const live = status.value === 'streaming' || status.value === 'reconnecting' ||
      (status.value === 'error' && !failed.value)
    if (!live) return
    halt()
    suspended = true
  }

  /**
   * Continue a suspended stream from the last received line. The buffer is
   * kept and lines replayed by the reopened stream are dropped (softResume),
   * so the view shows what arrived while hidden instead of a fresh tail.
   */
  function resumeSuspended() {
    if (!suspended) return
    suspended = false
    softResume()
  }

  // Layer 4 of the subscription lifecycle: on App Nap / clock-skew the Wails backend
  // reaper may have already cancelled our subscription — force-resubscribe to
  // the last request so the stream is freshly established post-hibernation.
  const lifecycle = useSubscriptionLifecycle()
  const stopSkewListener = lifecycle.onClockSkew(() => {
    console.log('[useResourceLogs] clock skew detected — forcing resubscribe')
    if (status.value === 'paused') return
    if (lastPodRequest) subscribePod(lastPodRequest)
    else if (lastControllerRequest) subscribeController(lastControllerRequest)
  })

  // The session's groups changed: the open stream still runs
  // under the old ones, so reopen it like after clock skew. A user pause and a
  // suspended (hidden) view stay as they are; resuming opens a fresh stream.
  const stopIdentityListener = onIdentityChange(() => {
    if (status.value === 'paused') return
    console.log('[useResourceLogs] session groups changed — reopening the stream')
    if (lastPodRequest) subscribePod(lastPodRequest)
    else if (lastControllerRequest) subscribeController(lastControllerRequest)
  })

  onUnmounted(() => {
    disposed = true
    subscriptionGen++
    cancelRetry()
    flushLogs()    // Flush remaining logs before unmount
    cancelFlush()  // Clear pending batch timer
    stopSkewListener()
    stopIdentityListener()
    if (unsubscribe) {
      unsubscribe()
      unsubscribe = null
    }
  })

  return {
    logs,              // Displayed view (raw OR filtered, depending on filter state)
    replayKey,         // Bumps on structural rebuilds -- consumers must clear+replay
    status,
    error,
    failed,            // Ended for good: the panel offers Retry (resume)
    filter,
    useFilterRegex,
    filterValid,
    setFilter,
    formatLogsForCopy,
    softResume,
    subscribePod,
    subscribeController,
    setMaxLines,
    clear,
    stop,
    resume,
    suspend,
    resumeSuspended,
  }
}
