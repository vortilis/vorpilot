// logBuffer.ts - The order of log lines while a stream catches up.
//
// Every container of a stream sends its last lines at once when the stream is
// opened, one container after another. In the order they arrive, the lines of a
// quiet container end up above thousands of older ones of a noisy container,
// and fall out of the buffer first. createCatchUp says how long the arriving
// lines are held back, sortByTime puts them in order before they are shown.
//
// Live lines are never held back or moved: a node with a slow clock would
// otherwise rewrite the screen all the time.
import type { LogEntry } from '@/services/adapters/types'

/** A pause in the arriving lines that ends the catch-up. */
export const CATCH_UP_PAUSE_MS = 300
/** The longest a line is held back: a container that never pauses. */
export const CATCH_UP_LIMIT_MS = 2000

/**
 * Sorts entries by their time; entries of the same time, and entries without
 * one, keep their place after the entry before them.
 */
export function sortByTime(entries: LogEntry[]): LogEntry[] {
  let previous = { ms: -Infinity, nanos: 0 }
  const keyed = entries.map(entry => {
    const ms = Date.parse(entry.timestamp ?? '')
    if (Number.isFinite(ms)) {
      const fraction = /\.\d{3}(\d+)/.exec(entry.timestamp!)?.[1] ?? ''
      previous = { ms, nanos: Number(fraction.padEnd(6, '0').slice(0, 6)) }
    }
    return { entry, ...previous }
  })
  keyed.sort((a, b) => (a.ms === b.ms ? a.nanos - b.nanos : a.ms - b.ms))
  return keyed.map(({ entry }) => entry)
}

/** The time window in which arriving lines are held back and sorted. */
export function createCatchUp() {
  let open = false
  let firstAt: number | null = null

  return {
    /** A stream was opened, or a container or a pod joined it. */
    begin(): void {
      if (!open) firstAt = null
      open = true
    },
    end(): void {
      open = false
    },
    isOpen: () => open,
    /** The window ends at its limit, not at a pause: more lines are coming. */
    isFull: (now: number) => open && firstAt !== null && now - firstAt >= CATCH_UP_LIMIT_MS,
    /** How long to wait for more lines after one that has just arrived. */
    delay(now: number): number {
      firstAt ??= now
      return Math.max(0, Math.min(CATCH_UP_PAUSE_MS, firstAt + CATCH_UP_LIMIT_MS - now))
    },
  }
}
