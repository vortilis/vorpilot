/**
 * bulkGroups - what useWorkloadAction and useBulkAction share: running the
 * groups of one bulk operation (Scout takes one namespace and one kind per
 * request) a few at a time, stopping on an AbortSignal, and merging their
 * summaries.
 */
import { runWithConcurrency } from '@/lib/runWithConcurrency'
import type { JobSummary } from '@/services/adapters/types'

/**
 * How many groups of one bulk operation run at once. Each group is its own
 * Scout stream with its own request budget, so a selection across a hundred
 * namespaces must not open a hundred of them.
 */
export const MAX_PARALLEL_GROUPS = 3

/** The error a cancelled bulk operation rejects with */
export function bulkAbortError(): Error {
  const err = new Error('Bulk operation cancelled')
  err.name = 'AbortError'
  return err
}

/** Whether err is the rejection of a cancelled bulk operation */
export function isBulkAbort(err: unknown): boolean {
  return err instanceof Error && err.name === 'AbortError'
}

/** Merge the summaries of an operation's groups into one */
export function mergeSummaries(summaries: JobSummary[]): JobSummary {
  const merged: JobSummary = {
    totalTargets: 0,
    successful: 0,
    failed: 0,
    failedTargets: [],
    startedAt: new Date(),
    completedAt: new Date(),
  }
  for (const s of summaries) {
    merged.totalTargets += s.totalTargets
    merged.successful += s.successful
    merged.failed += s.failed
    merged.failedTargets.push(...(s.failedTargets || []))
    // Earliest start and latest completion
    if (s.startedAt < merged.startedAt) merged.startedAt = s.startedAt
    if (s.completedAt > merged.completedAt) merged.completedAt = s.completedAt
  }
  return merged
}

/**
 * Run every group, at most MAX_PARALLEL_GROUPS at once, and merge their
 * summaries. A group that fails does not stop the others: the operation
 * rejects with the first failure once every group has ended, so the caller's
 * progress shows what the other groups did. Once signal aborts no further
 * group starts and the operation rejects with bulkAbortError.
 */
export async function runBulkGroups<G>(
  groups: readonly G[],
  run: (group: G) => Promise<JobSummary>,
  signal?: AbortSignal
): Promise<JobSummary> {
  const results = await runWithConcurrency(
    groups,
    (group) => (signal?.aborted ? Promise.reject(bulkAbortError()) : run(group)),
    MAX_PARALLEL_GROUPS
  )
  if (signal?.aborted) throw bulkAbortError()
  const summaries: JobSummary[] = []
  for (const result of results) {
    if (result.status === 'rejected') throw result.reason
    summaries.push(result.value)
  }
  return mergeSummaries(summaries)
}

/**
 * Settle a group's promise on signal: the adapters drop the callbacks of an
 * aborted stream, so without this the group would never end. Returns the
 * listener's removal, to call once the group settled on its own.
 */
export function rejectOnAbort(signal: AbortSignal | undefined, reject: (err: Error) => void): () => void {
  if (!signal) return () => {}
  if (signal.aborted) {
    // An abort that came first fires no event: settle now (the adapters send nothing)
    reject(bulkAbortError())
    return () => {}
  }
  const onAbort = () => reject(bulkAbortError())
  signal.addEventListener('abort', onAbort, { once: true })
  return () => signal.removeEventListener('abort', onAbort)
}
