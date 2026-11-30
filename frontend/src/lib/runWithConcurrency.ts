/**
 * runWithConcurrency — bounded Promise.allSettled.
 *
 * Runs `fn(item)` for each item with at most `limit` calls in-flight at any moment.
 * Result order matches input order. Failures do NOT short-circuit (each entry is a
 * settled result that the caller inspects).
 *
 * Used by useNamespaceAllResources to fan out per-Kind listResources calls without
 * saturating the connection on large clusters (60+ namespaced Kinds).
 */
export function runWithConcurrency<T, R>(
  items: readonly T[],
  fn: (item: T, index: number) => Promise<R>,
  limit: number,
): Promise<PromiseSettledResult<R>[]> {
  // Synchronous validation so callers (and tests) see a thrown error instead
  // of a rejected promise.
  if (limit <= 0) throw new Error('runWithConcurrency: limit must be > 0')
  return runInner(items, fn, limit)
}

async function runInner<T, R>(
  items: readonly T[],
  fn: (item: T, index: number) => Promise<R>,
  limit: number,
): Promise<PromiseSettledResult<R>[]> {
  const results: PromiseSettledResult<R>[] = new Array(items.length)
  let cursor = 0

  async function worker(): Promise<void> {
    while (true) {
      const i = cursor++
      if (i >= items.length) return
      try {
        const value = await fn(items[i], i)
        results[i] = { status: 'fulfilled', value }
      } catch (reason) {
        results[i] = { status: 'rejected', reason }
      }
    }
  }

  const workerCount = Math.min(limit, items.length)
  await Promise.all(Array.from({ length: workerCount }, () => worker()))
  return results
}
