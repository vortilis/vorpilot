// logReplay.ts - Where each source of a log view was read to.
//
// A reopened log stream starts a little before the last line shown, so it
// repeats some of them. This keeps the last line of every source (a container
// of a pod) and answers three questions about a reopened stream:
//   - cursor(): from what time to ask
//   - isRepeated(entry): was this line shown already
//   - startsAfterGap(entry): the first new line of a source came, but its last
//     shown line did not come back before it, so something between them is missing
//
// Lines are compared by time and text. Whether a line came from the previous run
// of a container is not compared: a line read live comes back marked so once
// the container has restarted.
//
// Used by useResourceLogs. Plain state, no reactivity.
import type { LogEntry } from '@/services/adapters/types'

/**
 * How many different lines of one moment to remember. Some runtimes give a whole
 * burst of lines one time; a smaller number would show the rest of it twice.
 */
const SAME_TIME_LIMIT = 10_000

/** How long after a source's first line its history may still be arriving. */
const HISTORY_LIMIT_MS = 30_000

interface Boundary {
  timestamp: string
  countsAtTimestamp: Map<string, number>
}

interface ReplayBoundary extends Boundary {
  // The first new line of this source still has to be checked for a gap.
  check: boolean
}

export function compareTimestamps(left: string, right: string): number {
  const leftMs = Date.parse(left)
  const rightMs = Date.parse(right)
  if (!Number.isFinite(leftMs) || !Number.isFinite(rightMs)) return left.localeCompare(right)
  if (leftMs !== rightMs) return leftMs - rightMs
  return nanoseconds(left) - nanoseconds(right)
}

function nanoseconds(value: string): number {
  return Number((/\.(\d+)/.exec(value)?.[1] ?? '').padEnd(9, '0').slice(0, 9))
}

/**
 * podName: the pod of entries that do not name one (a single-pod stream).
 * sourceLimit: how many sources to remember; the longest silent ones go first.
 */
export function createLogReplay(podName: () => string, sourceLimit: () => number) {
  const shown = new Map<string, Boundary>()
  let reopened: Map<string, ReplayBoundary> | null = null
  // Sources with a new line since the stream was opened, and when the first came.
  const heard = new Map<string, number>()

  function sourceKey(entry: LogEntry): string {
    return `${entry.podName ?? podName()}\u0000${entry.containerName ?? ''}\u0000${entry.stream ?? ''}`
  }

  const clone = (boundary: Boundary, check: boolean): ReplayBoundary => ({
    timestamp: boundary.timestamp,
    countsAtTimestamp: new Map(boundary.countsAtTimestamp),
    check,
  })

  /**
   * The whole stream is about to be reopened. checkFrom: sources last heard
   * before it are not checked for a gap — the time range skips them anyway.
   */
  function reopen(checkFrom = -Infinity): void {
    heard.clear()
    reopened = new Map([...shown].map(([key, boundary]) =>
      [key, clone(boundary, Date.parse(boundary.timestamp) >= checkFrom)]))
  }

  /**
   * Scout reopened one container itself (RECONNECTED). With `resumed` it goes on
   * after the last line it sent, says on its own what is missing (GAP), and
   * nothing is to be dropped, whatever the time of the next line. Without it the
   * container's lines may come again; a check of our own reopen that is still
   * due stays due.
   */
  function reopenSource(entry: LogEntry): void {
    const source = sourceKey(entry)
    const boundary = shown.get(source)
    // Our own reopen may still be repeating lines: resumed is about what this
    // stream has sent, so that search goes on.
    if (entry.resumed || !boundary) return
    reopened ??= new Map()
    reopened.set(source, clone(boundary, reopened.get(source)?.check ?? false))
  }

  /** Older than the last line shown before the reopen, or that line itself. */
  function isRepeated(entry: LogEntry): boolean {
    if (!entry.timestamp || !reopened) return false
    const boundary = reopened.get(sourceKey(entry))
    if (!boundary) return false
    const order = compareTimestamps(entry.timestamp, boundary.timestamp)
    if (order < 0) return true
    if (order > 0) return false
    // The moment of the last shown line came back: nothing before it is missing.
    boundary.check = false
    const remaining = boundary.countsAtTimestamp.get(entry.message) ?? 0
    if (remaining === 0) return false
    boundary.countsAtTimestamp.set(entry.message, remaining - 1)
    return true
  }

  /**
   * For an entry that is not repeated, before record(). True once per source.
   * The repeated lines come first, so a newer line ends the search for them:
   * the next one can be a little older than it (stdout and stderr are stamped
   * apart), or much older after a node's clock was set back.
   */
  function startsAfterGap(entry: LogEntry): boolean {
    if (!entry.timestamp || !reopened) return false
    const source = sourceKey(entry)
    const boundary = reopened.get(source)
    if (!boundary || compareTimestamps(entry.timestamp, boundary.timestamp) <= 0) return false
    reopened.delete(source)
    return boundary.check
  }

  /** The first new line of its source since the stream was opened. */
  function isFirstOfSource(entry: LogEntry): boolean {
    const source = sourceKey(entry)
    if (heard.has(source)) return false
    heard.set(source, Date.now())
    return true
  }

  /**
   * Written before its source answered, so it belongs to the history the stream
   * began with, however long that takes to arrive. The clocks of a node and of
   * this browser differ, so after HISTORY_LIMIT_MS everything is a live line.
   */
  function isHistory(entry: LogEntry): boolean {
    const since = heard.get(sourceKey(entry))
    return since !== undefined && Date.now() - since < HISTORY_LIMIT_MS && Date.parse(entry.timestamp ?? '') < since
  }

  function record(entry: LogEntry): void {
    if (!entry.timestamp) return
    const source = sourceKey(entry)
    let boundary = shown.get(source)
    const order = boundary ? compareTimestamps(entry.timestamp, boundary.timestamp) : 1
    if (!boundary || order > 0) {
      boundary = { timestamp: entry.timestamp, countsAtTimestamp: new Map() }
    }
    if (order >= 0) {
      const counts = boundary.countsAtTimestamp
      counts.set(entry.message, (counts.get(entry.message) ?? 0) + 1)
      if (counts.size > SAME_TIME_LIMIT) counts.delete(counts.keys().next().value!)
    }
    shown.delete(source) // the most recently heard source is the last one
    shown.set(source, boundary)
    // Bounded for long-lived controller streams with many short-lived pods.
    while (shown.size > sourceLimit()) {
      const evicted = shown.keys().next().value!
      shown.delete(evicted)
      reopened?.delete(evicted)
      heard.delete(evicted)
    }
  }

  /**
   * The time a reopened stream has to start at: just before the last line of
   * the source heard longest ago. Undefined when nothing was shown yet.
   */
  function cursor(): string | undefined {
    const times = [...shown.values()].map(boundary => Date.parse(boundary.timestamp))
    const earliest = times.length ? Math.min(...times) : NaN
    return Number.isFinite(earliest) ? new Date(Math.max(0, earliest - 1)).toISOString() : undefined
  }

  /** A pod is gone: another one of the same name starts from its first line. */
  function dropPod(name: string): void {
    const prefix = `${name}\u0000`
    for (const sources of [shown, reopened, heard]) {
      for (const source of [...(sources?.keys() ?? [])]) {
        if (source.startsWith(prefix)) sources!.delete(source)
      }
    }
  }

  function clear(): void {
    shown.clear()
    heard.clear()
    reopened = null
  }

  return { reopen, reopenSource, isRepeated, startsAfterGap, isFirstOfSource, isHistory, record, cursor, dropPod, clear }
}
