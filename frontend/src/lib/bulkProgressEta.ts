/**
 * bulkProgressEta - the "about N left" of the bulk progress dialog: how long
 * the rest of an operation should take at the pace it has kept so far.
 */

/** Below this much elapsed time a pace says little (the first requests ride the burst) */
const MIN_ELAPSED_MS = 3000
/** Below this many finished rows a pace says little */
const MIN_FINISHED = 5

/**
 * The time the rest of an operation should take at its pace so far, or null
 * while there is too little to go on or nothing is left.
 */
export function estimateRemainingMs(
  startedAt: number,
  now: number,
  finished: number,
  total: number
): number | null {
  const elapsed = now - startedAt
  const remaining = total - finished
  if (remaining <= 0 || finished < MIN_FINISHED || elapsed < MIN_ELAPSED_MS) return null
  return (elapsed / finished) * remaining
}

/** "about 40 s left", "about 3 min left" */
export function formatRemaining(ms: number): string {
  const seconds = Math.max(1, Math.round(ms / 1000))
  if (seconds < 60) return `about ${seconds} s left`
  return `about ${Math.round(seconds / 60)} min left`
}
