// useResourceLogs.ts - Composable for log streaming.
//
// Provides reactive log buffer with:
// - subscribePod() / subscribeController() for starting streams
// - stop() / resume() for the user's pause; suspend() / resumeSuspended() for
//   a system pause (hidden KeepAlive tab) that continues where it left off
// - failed: the stream ended for good; resume() is the user's retry
// - a reopened stream (an outage, a hidden tab, a sleep) continues from the
//   last line (lib/logReplay.ts), but never before the selected time range and
//   with no more lines than the buffer holds: what it skips is marked by a gap
//   line
// - lines that come in a burst when a stream opens are shown in the order of
//   their time (lib/logBuffer.ts), live ones in the order they arrive
// - Buffer limit (maxLines) to prevent memory leaks; a higher one reads the log
//   again when older lines may exist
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

import { ref, toRaw, onUnmounted } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useSubscriptionLifecycle } from '@/composables/useSubscriptionLifecycle'
import { onIdentityChange } from '@/composables/useIdentityChange'
import { compareTimestamps, createLogReplay } from '@/lib/logReplay'
import { createCatchUp, sortByTime } from '@/lib/logBuffer'
import { createLogReload } from '@/lib/logReload'
import { stripAnsi } from '@/lib/parseAnsi'
import { formatLogTimestamp } from '@/lib/format-utils'
import type { LogEntry, PodLogsRequest, ControllerLogsRequest, PodLifecycleInfo } from '@/services/adapters/types'

export interface UseResourceLogsOptions {
  maxLines?: number  // Buffer limit (default: 1000)
  onPodChange?: (info: PodLifecycleInfo) => void  // Callback for POD_ADDED/POD_REMOVED
}

/** How long after a wake a refused credential is retried (refusalsRetryUntil). */
const WAKE_REFUSAL_RETRY_MS = 60_000

/** How much this browser's clock and a node's may differ unnoticed. */
const CLOCK_DIFFERENCE_MS = 60_000

/** Lines this much older than the last shown one are worth drawing the view anew. */
const MERGE_BEHIND_MS = 2_000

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
  /** The buffer is full, whatever the filter: the log may have older lines. */
  const olderMayExist = ref(false)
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
   *   - setMaxLines (the oldest lines dropped)
   *   - mergePending (late or reloaded lines put among the shown ones)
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
  // clears it (continuedRequest).
  let stoppedAt: number | null = null
  // Until then (Date.now()) a refused credential is retried like an outage, not
  // final: right after sleep the token may not be renewed yet, or the VPN not up.
  let refusalsRetryUntil = 0
  let refusalRetries = 0
  let disposed = false
  // True only while a live stream is stopped by suspend(). A user pause never
  // sets it, so resumeSuspended() cannot override the user's choice.
  let suspended = false

  // The stream has ended and nothing more can come: every container of the pod
  // has finished, or the request was one-shot.
  let streamEnded = false

  // Where every source was read to. Clear hides the lines and keeps this.
  const replay = createLogReplay(
    () => lastPodRequest?.podName ?? '',
    () => Math.max(64, Math.min(2048, maxLines * 2)),
  )
  const catchUp = createCatchUp()
  // The burst being held back has history of a container: what of it is older
  // than the shown lines goes among them.
  let mergeCatchUp = false
  let newestAt = -Infinity // the time of the newest line that has arrived
  // The line that says a reopened stream did not continue where the last one
  // stopped: at most one for a reopen.
  let reopenGap: LogEntry | null = null
  // After reload(): which of the lines shown before it the new ones replace.
  let reloaded: ReturnType<typeof createLogReload> | null = null
  let clearedUntil: string | null = null // the time up to which its lines are not shown (clear)

  /**
   * The request a reopened stream sends: from the cursor, but never before the
   * request's time range (sinceSeconds), and no more lines than the view holds.
   * A cursor older than the range sends the range itself, which the cluster
   * measures on its own clock (what is shown already is dropped); a sinceTime
   * from this browser's clock would lose lines to a clock ahead of the
   * cluster's.
   *
   * The cursor is the oldest source's, so a quiet container can put it before
   * the range while the stream never stopped: only a stream that stopped
   * delivering before the range began (stoppedAt) skipped lines, and only
   * then is one gap line written, at the range's start — after every line
   * shown, since all of them came before the stop. A retry that fails again
   * adds no second one.
   */
  function continuedRequest<T extends PodLogsRequest | ControllerLogsRequest>(request: T): T {
    reopenGap = null
    const sinceTime = replay.cursor()
    const range = request.sinceSeconds ?? 0
    const rangeStart = Date.now() - range * 1000
    if (!sinceTime || range <= 0 || Date.parse(sinceTime) >= rangeStart) {
      replay.reopen()
      return sinceTime
        ? { ...request, sinceTime, sinceSeconds: undefined, tailLines: maxLines }
        : { ...request, tailLines: maxLines }
    }
    replay.reopen(rangeStart + CLOCK_DIFFERENCE_MS)
    if (stoppedAt !== null && stoppedAt < rangeStart && !gapPending) {
      gapPending = true
      pendingLogs.push(gapLine(
        `lines older than the selected ${rangeLabel(range)} range were skipped`, new Date(rangeStart).toISOString()))
      flushLogs()
    }
    return { ...request, sinceTime: undefined, tailLines: maxLines }
  }

  function rangeLabel(seconds: number): string {
    return seconds % 3600 === 0 ? `${seconds / 3600}h` : `${Math.round(seconds / 60)}m`
  }

  function gapLine(message: string, timestamp?: string, podName?: string, containerName?: string): LogEntry {
    return { timestamp, podName, containerName, gap: true, message: `··· ${message} ···` }
  }

  /** `next` is the first line a source has after the gap: the gap goes before it. */
  function addReopenGap(next: LogEntry): void {
    if (reopenGap) {
      const place = pendingLogs.indexOf(reopenGap)
      if (place < 0 || compareTimestamps(next.timestamp!, reopenGap.timestamp!) >= 0) return
      pendingLogs.splice(place, 1)
    }
    reopenGap = gapLine('some lines may be missing here', next.timestamp)
    pendingLogs.push(reopenGap)
  }

  /** A gap line stays visible whatever the filter: it explains what is missing. */
  function matchesFilter(entry: LogEntry, re: RegExp): boolean {
    return entry.gap === true || re.test(entry.message)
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
    if (flushTimeout) clearTimeout(flushTimeout)
    flushTimeout = null
    if (pendingLogs.length === 0) return
    let replaced = false
    if (reloaded?.note(pendingLogs)) {
      for (const next of reloaded.afterGap(pendingLogs, rawBuffer)) {
        pendingLogs.splice(pendingLogs.indexOf(next), 0,
          gapLine('some lines may be missing here', next.timestamp, next.podName, next.containerName))
      }
      const { length } = rawBuffer
      rawBuffer = reloaded.keep(rawBuffer)
      filteredBuffer = reloaded.keep(filteredBuffer)
      replaced = rawBuffer.length < length
    }
    if (catchUp.isOpen()) {
      pendingLogs = sortByTime(pendingLogs)
      const late = replaced || (mergeCatchUp && isOlderThanShown(pendingLogs[0]))
      // The history of a large controller takes longer than one window: the
      // next lines are held back and put in order as well.
      const more = mergeCatchUp && catchUp.isFull(Date.now()) && pendingLogs.some(replay.isHistory) &&
        (late || pendingLogs.length >= maxLines / 2)
      catchUp.end()
      if (more) catchUp.begin()
      mergeCatchUp = more
      if (late) return mergePending()
    }
    if (replaced) return mergePending()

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
    noteFull()
  }

  function noteFull(): void {
    olderMayExist.value = rawBuffer.length >= maxLines
  }

  function isOlderThanShown(entry: LogEntry): boolean {
    const last = rawBuffer[rawBuffer.length - 1]
    return !!entry.timestamp && !!last?.timestamp &&
      Date.parse(entry.timestamp) < Date.parse(last.timestamp) - MERGE_BEHIND_MS
  }

  /**
   * Puts the pending lines among the shown ones by time and draws the view anew
   * if that changes it. Appended, the late history of one container would stand
   * below newer lines and push them out of the buffer.
   */
  function mergePending(): void {
    const re = compiledFilter
    const before = logs.value
    rawBuffer = sortByTime(rawBuffer.concat(pendingLogs)).slice(-maxLines)
    if (re) {
      const matched = pendingLogs.filter(entry => matchesFilter(entry, re))
      filteredBuffer = sortByTime(filteredBuffer.concat(matched)).slice(-maxLines)
    }
    pendingLogs = []
    noteFull()
    const after = re ? filteredBuffer : rawBuffer
    logs.value = after
    if (after.length !== before.length || after.some((entry, i) => entry !== toRaw(before[i]))) replayKey.value++
  }

  /**
   * Shows the pending lines soon. While the stream catches up they wait for a
   * pause, to be sorted together; live ones are batched as they come. A hidden
   * browser tab runs its timers rarely, so both limits are kept here as well.
   */
  function scheduleFlush() {
    if (catchUp.isOpen()) {
      const delay = catchUp.delay(Date.now())
      if (delay === 0) return flushLogs()
      if (flushTimeout) clearTimeout(flushTimeout)
      flushTimeout = setTimeout(flushLogs, delay)
      return
    }
    if (pendingLogs.length >= maxLines) return flushLogs()
    flushTimeout ??= setTimeout(flushLogs, BATCH_INTERVAL)
  }

  function cancelFlush() {
    if (flushTimeout) {
      clearTimeout(flushTimeout)
      flushTimeout = null
    }
    pendingLogs = []
  }

  /**
   * Fewer lines: the oldest go. More: when the buffer was full there may be
   * older lines, and the stream is opened anew to get them. What is shown stays
   * until they are here.
   */
  function setMaxLines(limit: number) {
    if (limit === maxLines) return
    // An answer to the change before this one may still be on its way.
    const wasFull = olderMayExist.value || isReloading()
    const before = logs.value.length
    maxLines = limit
    if (rawBuffer.length > maxLines) rawBuffer = rawBuffer.slice(-maxLines)
    if (filteredBuffer.length > maxLines) filteredBuffer = filteredBuffer.slice(-maxLines)
    logs.value = compiledFilter ? filteredBuffer : rawBuffer
    if (logs.value.length < before) replayKey.value++
    // Until the new lines are here the footer tells of the old, full buffer.
    if (wasFull && rawBuffer.length < maxLines) reload()
    else noteFull()
  }

  const isReloading = () => reloaded !== null && catchUp.isOpen()

  /** Reads the log again from its tail. The lines shown stay until theirs come. */
  function reload() {
    if (!lastPodRequest && !lastControllerRequest) return
    suspended = false
    closeStream()
    cancelFlush()
    replay.clear()
    gapPending = false
    stoppedAt = null
    clearedUntil = null
    resetStreamState()
    reloaded = createLogReload([...rawBuffer, ...filteredBuffer], lastPodRequest?.podName ?? '')
    startStream(subscriptionGen, false)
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
   */
  function softResume() {
    if (status.value === 'paused') continueStream()
  }

  /** Reopens the stream at the last line shown; what is shown stays. */
  function continueStream() {
    closeStream()
    resetStreamState()
    if (lastPodRequest || lastControllerRequest) startStream(subscriptionGen, true)
  }

  function closeStream() {
    cancelRetry()
    subscriptionGen++
    unsubscribe?.()
    unsubscribe = null
  }

  function resetStreamState() {
    retryAttempts = 0
    failed.value = false
    retryablePodClose = false
    completedPodContainer = false
    streamEnded = false
    status.value = 'streaming'
    error.value = null
  }

  // Internal: handle incoming log entry
  function onLogEntry(entry: LogEntry) {
    // Handle special events
    if (entry.eventType === 'RECONNECTED') {
      replay.reopenSource(entry)
      catchUp.begin()
      error.value = null
      status.value = 'streaming'
      retryAttempts = 0
      stoppedAt = null
      return
    }

    if (entry.eventType === 'CLOSED' && entry.errorCode === 'CONTAINER_TERMINATED') {
      // A cleanly terminated container is NOT an error — its log legitimately
      // ends (Job done, pod Failed/Succeeded, crashed-and-exited). The others
      // of the pod or the controller go on; when this was the last one, the
      // stream ends right after it (onStreamEnd).
      if (lastPodRequest) completedPodContainer = true
      if (!retryablePodClose && !failed.value) error.value = null
      return
    }

    if (entry.eventType === 'ERROR' || entry.eventType === 'CLOSED') {
      flushLogs() // before the status change, see onStreamEnd

      if (Date.now() < refusalsRetryUntil && isFollowing() &&
        (entry.errorCode === 'AUTHENTICATION_FAILED' || entry.errorCode === 'PERMISSION_DENIED')) {
        // Close it now: until the retry the refused stream could still deliver
        // (other containers of the pod) and overwrite the state shown.
        cancelRetry()
        const gen = ++subscriptionGen
        unsubscribe?.()
        unsubscribe = null
        error.value = entry.errorMessage ?? 'Stream closed'
        // A count of its own: lines of the other pods clear retryAttempts, and
        // one refused pod would then reopen the stream every second.
        retryAttempts = refusalRetries++
        onStreamEnd(gen)
        return
      }

      if (entry.eventType === 'CLOSED') {
        const code = entry.errorCode
        if (code === 'AUTHENTICATION_FAILED' || code === 'PERMISSION_DENIED' ||
          (lastPodRequest && (code === 'POD_NOT_FOUND' || code === 'POD_DELETED' || code === 'CONTAINER_NOT_FOUND'))) {
          failed.value = true
        } else if (lastPodRequest) {
          retryablePodClose = true
        }
        // A genuine failure close (pod deleted mid-stream, timeout, auth…).
        error.value = entry.errorMessage ?? 'Stream closed'
        status.value = 'error'
      } else {
        // ERROR (transient/permanent): surface the message but do not flip the
        // panel status — only CLOSED is terminal (matches prior behaviour).
        error.value = entry.errorMessage ?? 'Stream error'
        // CLUSTER_UNAVAILABLE from the transport is Scout refusing the
        // cluster itself (hidden or gone) — retrying cannot help.
        if (entry.errorCode === 'AUTHENTICATION_FAILED' || entry.errorCode === 'PERMISSION_DENIED' ||
          entry.errorCode === 'INVALID_REQUEST' ||
          (entry.errorCode === 'CLUSTER_UNAVAILABLE' && entry.transportError) ||
          ((entry.errorCode === 'POD_NOT_FOUND' || entry.errorCode === 'CONTAINER_NOT_FOUND') &&
            (lastPodRequest !== null || entry.transportError))) {
          failed.value = true
          status.value = 'error'
        }
      }
      return
    }

    // The stream delivers again (continuedRequest).
    stoppedAt = null
    if (status.value === 'reconnecting') {
      // Even a deduplicated replay proves the replacement stream is delivering.
      status.value = 'streaming'
      error.value = null
      retryAttempts = 0
    }

    if (entry.eventType === 'POD_ADDED' || entry.eventType === 'POD_REMOVED') {
      if (entry.eventType === 'POD_ADDED') catchUp.begin()
      else if (entry.podLifecycle?.podName) replay.dropPod(entry.podLifecycle.podName)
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

    if (entry.eventType === 'GAP') {
      // Scout says where lines are missing. It is no line of the container's:
      // it moves no cursor.
      pendingLogs.push(gapLine(entry.message, entry.timestamp, entry.podName, entry.containerName))
      scheduleFlush()
      return
    }

    if (replay.isRepeated(entry)) return
    if (replay.startsAfterGap(entry)) addReopenGap(entry)
    const writtenAt = Date.parse(entry.timestamp ?? '')
    if (replay.isFirstOfSource(entry) || (writtenAt < newestAt - MERGE_BEHIND_MS && replay.isHistory(entry))) {
      // A slow node, or a large controller: its history comes when the others
      // are live already, and in pieces, with pauses longer than a catch-up.
      catchUp.begin()
      mergeCatchUp = true
    }
    if (writtenAt > newestAt) newestAt = writtenAt
    replay.record(entry)
    retryAttempts = 0
    gapPending = false
    if (clearedUntil && entry.timestamp && compareTimestamps(entry.timestamp, clearedUntil) <= 0) return

    // The whole entry is pushed, so entry.fromPrevious passes
    // through untouched to formatLog. Previous-dump multiplicity is preserved
    // on the initial stream; replay suppression starts only after reconnect.
    pendingLogs.push(entry)
    scheduleFlush()
  }

  /** The request streams until it is stopped: its end is an outage to retry. */
  function isFollowing(): boolean {
    const request = lastPodRequest ?? lastControllerRequest
    return !!request && request.follow !== false && (request.timeoutSeconds ?? 0) <= 0
  }

  function onStreamEnd(gen: number, reason: 'error' | 'closed' = 'error'): void {
    if (disposed || gen !== subscriptionGen || status.value === 'paused' || failed.value) return
    const finished = lastPodRequest && !retryablePodClose && completedPodContainer && reason === 'closed'
    if (finished || !isFollowing()) {
      // Buffered lines go BEFORE the status change. A terminated pod delivers
      // all its logs in one burst immediately followed by its end; if logs.value
      // is still empty when the status flips, <LogsTerminal> unmounts (LogsPanel
      // v-if) and "No logs" shows for a moment. With logs.length>0 the terminal
      // stays mounted and its delta-watcher writes the lines.
      flushLogs()
      streamEnded = true
      status.value = 'idle'
      return
    }
    if (retryTimer) return

    flushLogs()
    stoppedAt ??= Date.now() - lifecycle.overdueMs()
    status.value = 'reconnecting'
    error.value ??= 'Log stream ended; reconnecting…'
    const baseDelay = Math.min(1000 * 2 ** Math.min(retryAttempts, 5), 30_000)
    retryAttempts++
    const delay = Math.min(30_000, baseDelay + Math.floor(Math.random() * baseDelay * 0.2))
    retryTimer = setTimeout(() => {
      retryTimer = null
      if (disposed || gen !== subscriptionGen || status.value === 'paused') return
      unsubscribe?.()
      unsubscribe = null
      subscriptionGen++
      failed.value = false
      retryablePodClose = false
      completedPodContainer = false
      startStream(subscriptionGen, true)
    }, delay)
  }

  /**
   * Opens the stream: from the last line shown (retry), or from the beginning.
   * Every open asks for the last maxLines lines of each container: the view
   * holds no more, and any of them may turn out to be the newest ones.
   */
  function startStream(gen: number, retry: boolean): void {
    const next = <T extends PodLogsRequest | ControllerLogsRequest>(request: T): T =>
      retry ? continuedRequest(request) : { ...request, tailLines: maxLines }
    const onEntry = (entry: LogEntry) => {
      if (!disposed && gen === subscriptionGen && status.value !== 'paused') onLogEntry(entry)
    }
    const onEnd = (reason: 'error' | 'closed') => onStreamEnd(gen, reason)
    try {
      const podRequest = lastPodRequest && next(lastPodRequest)
      const controllerRequest = lastControllerRequest && next(lastControllerRequest)
      catchUp.begin()
      if (podRequest) {
        unsubscribe = client.watchPodLogs?.(podRequest, onEntry, onEnd) ?? null
      } else if (controllerRequest) {
        unsubscribe = client.watchControllerLogs?.(controllerRequest, onEntry, onEnd) ?? null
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
    olderMayExist.value = false
    gapPending = false
    reloaded = null
    if (!preserveCursor) {
      clearedUntil = null
      newestAt = -Infinity
      replay.clear()
      stoppedAt = null
    }
    replayKey.value++
  }

  function subscribePod(request: PodLogsRequest) {
    subscribeAnew({ ...request }, null)
  }

  function subscribeController(request: ControllerLogsRequest) {
    subscribeAnew(null, { ...request })
  }

  function subscribeAnew(podRequest: PodLogsRequest | null, controllerRequest: ControllerLogsRequest | null) {
    suspended = false
    closeStream()
    cancelFlush()  // Clear pending batch on new subscription
    resetBuffers()
    resetStreamState()
    refusalsRetryUntil = 0
    lastPodRequest = podRequest
    lastControllerRequest = controllerRequest
    startStream(subscriptionGen, false)
  }

  function clear() {
    // A reload under way would bring the cleared lines back.
    if (isReloading()) clearedUntil = sortByTime(rawBuffer.concat(pendingLogs)).at(-1)?.timestamp ?? null
    cancelFlush()
    resetBuffers(true)
  }

  function halt() {
    // An outage under way keeps its earlier stop.
    stoppedAt ??= Date.now() - lifecycle.overdueMs()
    closeStream()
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
   * fatally failed stream, and an idle view are left as they are. The status
   * alone does not tell: a controller stream shows one pod's CLOSED as 'error'
   * while its other pods keep streaming.
   */
  function suspend() {
    if (status.value === 'paused' || failed.value || !hasStream()) return
    halt()
    suspended = true
  }

  /** There is a stream, or a failed one, and more lines may still come. */
  function hasStream(): boolean {
    return (lastPodRequest !== null || lastControllerRequest !== null) && !streamEnded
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

  // Layer 4 of the subscription lifecycle: after sleep or App Nap the stream may
  // be dead without a word (its connection, or the Wails backend's reaper). It
  // is reopened at the last line, and what was read before the sleep stays. A
  // failed stream gets another chance: the sleep may have been the reason.
  const lifecycle = useSubscriptionLifecycle()
  const stopSkewListener = lifecycle.onClockSkew((sleptMs) => {
    if (status.value !== 'paused' && hasStream()) {
      console.log('[useResourceLogs] clock skew detected — reopening the stream at the last line')
      flushLogs()
      stoppedAt ??= Date.now() - sleptMs
      continueStream()
    }
    // For a paused view too: a hidden tab may be shown, and its stream
    // reopened, within the minute.
    refusalsRetryUntil = Date.now() + WAKE_REFUSAL_RETRY_MS
    refusalRetries = 0
  })

  // The session's groups changed: the open stream still runs under the old
  // ones. It is opened anew and the view cleared: the new groups may not be
  // allowed to see what is shown. A user pause and a
  // suspended (hidden) view stay as they are; resuming opens a fresh stream.
  const stopIdentityListener = onIdentityChange(() => {
    if (status.value === 'paused') return
    console.log('[useResourceLogs] session groups changed — reopening the stream')
    if (lastPodRequest) subscribePod(lastPodRequest)
    else if (lastControllerRequest) subscribeController(lastControllerRequest)
  })

  onUnmounted(() => {
    disposed = true
    closeStream()
    flushLogs()    // Flush remaining logs before unmount
    stopSkewListener()
    stopIdentityListener()
  })

  return {
    logs,              // Displayed view (raw OR filtered, depending on filter state)
    olderMayExist,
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
