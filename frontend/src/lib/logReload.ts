// logReload.ts - Which shown lines go when a log is read again from its tail.
//
// The lines that come are the same ones again, with older ones before them. But
// not everything shown comes: the node may have rotated the log, a pod of the
// controller may be gone, the time range has moved on. So a shown line goes only
// when its own source (a container of a pod) has sent its time again.
import type { LogEntry } from '@/services/adapters/types'
import { compareTimestamps } from '@/lib/logReplay'

interface Covered {
  /** The first line of the current run: everything from here on comes again. */
  from?: string
  /**
   * The previous run, which comes before it whole or as a tail. Between the two
   * there may be lines the node no longer has.
   */
  previous?: { from: string; to: string }
}

/** podName: the pod of entries that do not name one (a single-pod stream). */
export function createLogReload(shown: LogEntry[], podName: string) {
  const old = new WeakSet(shown)
  // Only the sources of shown lines are followed, so the map does not grow with
  // the pods a controller gets later.
  const sources = new Map<string, Covered>()
  for (const entry of shown) if (!isOwnGap(entry)) sources.set(sourceOf(entry), {})
  const joined = new Set<string>() // sources whose current run has begun to come
  let earliest: string | undefined

  /** The view's own gap line belongs to no source. */
  function isOwnGap(entry: LogEntry): boolean {
    return entry.gap === true && !entry.podName
  }

  function sourceOf(entry: LogEntry): string {
    return `${entry.podName || podName}\u0000${entry.containerName ?? ''}`
  }

  function isReplaced(entry: LogEntry): boolean {
    const { timestamp } = entry
    if (!old.has(entry) || !timestamp) return false
    const reached = (time?: string) => time !== undefined && compareTimestamps(timestamp, time) >= 0
    if (isOwnGap(entry)) return reached(earliest)
    const { from, previous } = sources.get(sourceOf(entry))!
    return reached(from) || (reached(previous?.from) && compareTimestamps(timestamp, previous!.to) <= 0)
  }

  return {
    /** Takes note of the lines that have come. True when they replace others than before. */
    note(arrived: LogEntry[]): boolean {
      let changed = false
      for (const { timestamp, ...entry } of arrived) {
        const covered = entry.gap || !timestamp ? undefined : sources.get(sourceOf(entry))
        if (!covered || !timestamp || covered.from) continue
        if (entry.fromPrevious) covered.previous = { from: covered.previous?.from ?? timestamp, to: timestamp }
        else covered.from = timestamp
        if (!earliest || compareTimestamps(timestamp, earliest) < 0) earliest = timestamp
        changed = true
      }
      return changed
    },
    /** The lines that stay. */
    keep: (entries: LogEntry[]) => entries.filter(entry => !isReplaced(entry)),
    /**
     * Of the lines that have come, the first ones of sources whose shown lines
     * all end before them: what was written in between is not known.
     */
    afterGap(arrived: LogEntry[], before: LogEntry[]): LogEntry[] {
      return arrived.filter(entry => {
        const source = sourceOf(entry)
        if (entry.gap || entry.fromPrevious || !sources.get(source)?.from || joined.has(source)) return false
        joined.add(source)
        const own = before.filter(line => old.has(line) && !isOwnGap(line) && sourceOf(line) === source)
        return own.length > 0 && !own.some(isReplaced)
      })
    },
  }
}
