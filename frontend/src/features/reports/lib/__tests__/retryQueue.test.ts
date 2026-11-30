/**
 * retryQueue.test.ts — Unit tests for createRetryQueue factory.
 *
 * Tests cover:
 * - enqueue: schedules setTimeout with RETRY_INITIAL_DELAY_MS
 * - executeRetry: calls pollFn for each failed node
 * - onResults callback: called with success results + still-failed
 * - backoff: second retry uses calculateBackoff(attempt=2) => 6000ms
 * - cancel: clears pending timer + resets isRetrying/retryingNodes/attemptMap
 * - dispose: same as cancel (full cleanup)
 * - enqueue after cancel: fresh retry starts at RETRY_INITIAL_DELAY_MS (counters reset)
 * - enqueue with empty array: no-op
 * - isRetrying/retryingNodes: reactive state transitions
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { createRetryQueue, type RetryQueueOptions } from '../retryQueue'
import type { NodeStatsResponse } from '@/services/adapters/types'

// ──────────────────────────────────────────
// Helpers
// ──────────────────────────────────────────

/** Build a minimal NodeStatsResponse for testing. */
function makeNodeStats(nodeName: string): NodeStatsResponse {
  return {
    nodeName,
    cpu: { usageNanoCores: 500_000_000 },
    memory: { workingSetBytes: 512 * 1024 * 1024 },
    fs: { capacityBytes: 10 * 1024 * 1024 * 1024, usedBytes: 2 * 1024 * 1024 * 1024 },
    pods: [],
  } as unknown as NodeStatsResponse
}

function createMockQueue(overrides?: Partial<RetryQueueOptions>) {
  const pollFn = vi.fn<(nodeName: string, signal: AbortSignal) => Promise<NodeStatsResponse>>()
  const onResults = vi.fn()

  const queue = createRetryQueue({
    pollFn: overrides?.pollFn ?? pollFn,
    onResults: overrides?.onResults ?? onResults,
  })

  return { queue, pollFn, onResults }
}

// ──────────────────────────────────────────
// Tests
// ──────────────────────────────────────────

describe('createRetryQueue', () => {
  beforeEach(() => { vi.useFakeTimers() })
  afterEach(() => { vi.useRealTimers() })

  // ── initial state ───────────────────────

  test('starts with isRetrying=false and empty retryingNodes', () => {
    const { queue } = createMockQueue()
    expect(queue.isRetrying.value).toBe(false)
    expect(queue.retryingNodes.value).toEqual([])
  })

  // ── enqueue ─────────────────────────────

  test('enqueue with empty array is a no-op', () => {
    const { queue, pollFn } = createMockQueue()
    queue.enqueue([])
    expect(queue.isRetrying.value).toBe(false)
    vi.advanceTimersByTime(5000)
    expect(pollFn).not.toHaveBeenCalled()
  })

  test('enqueue sets isRetrying=true and retryingNodes immediately', () => {
    const { queue } = createMockQueue()
    queue.enqueue(['node-1', 'node-2'])
    expect(queue.isRetrying.value).toBe(true)
    expect(queue.retryingNodes.value).toEqual(['node-1', 'node-2'])
  })

  test('enqueue schedules retry after RETRY_INITIAL_DELAY_MS (3000ms)', async () => {
    const { queue, pollFn } = createMockQueue()
    pollFn.mockResolvedValue(makeNodeStats('node-1'))

    queue.enqueue(['node-1'])

    // Not called yet (timer pending)
    expect(pollFn).not.toHaveBeenCalled()

    // Advance exactly 3000ms
    vi.advanceTimersByTime(3000)
    await vi.runAllTimersAsync()

    expect(pollFn).toHaveBeenCalledWith('node-1', expect.any(AbortSignal))
  })

  test('onResults called with successes and still-failed', async () => {
    const { queue, pollFn, onResults } = createMockQueue()

    pollFn.mockImplementation((nodeName: string) => {
      if (nodeName === 'node-1') return Promise.resolve(makeNodeStats('node-1'))
      return Promise.reject(new Error('timeout'))
    })

    queue.enqueue(['node-1', 'node-2'])
    await vi.advanceTimersByTimeAsync(3000)

    expect(onResults).toHaveBeenCalledTimes(1)
    const [successResults, stillFailed] = onResults.mock.calls[0]
    expect(successResults).toHaveLength(1)
    expect(successResults[0].nodeName).toBe('node-1')
    expect(stillFailed).toEqual(['node-2'])
  })

  test('all nodes succeed — isRetrying becomes false', async () => {
    const { queue, pollFn } = createMockQueue()
    pollFn.mockImplementation((nodeName: string) => Promise.resolve(makeNodeStats(nodeName)))

    queue.enqueue(['node-1'])
    await vi.advanceTimersByTimeAsync(3000)

    expect(queue.isRetrying.value).toBe(false)
    expect(queue.retryingNodes.value).toEqual([])
  })

  // ── backoff ─────────────────────────────

  test('failed nodes get backoff on second attempt (6000ms)', async () => {
    const { queue, pollFn, onResults } = createMockQueue()

    // All retries fail
    pollFn.mockRejectedValue(new Error('timeout'))

    queue.enqueue(['node-1'])

    // First retry at 3000ms
    await vi.advanceTimersByTimeAsync(3000)
    expect(onResults).toHaveBeenCalledTimes(1)

    // Second retry should be at 3000 + 6000 = 9000ms total
    await vi.advanceTimersByTimeAsync(5999)
    expect(onResults).toHaveBeenCalledTimes(1) // not yet

    await vi.advanceTimersByTimeAsync(1)
    expect(onResults).toHaveBeenCalledTimes(2) // now at 6000ms after first
  })

  test('backoff caps at RETRY_MAX_DELAY_MS (60000ms)', async () => {
    const { queue, pollFn, onResults } = createMockQueue()
    pollFn.mockRejectedValue(new Error('timeout'))

    queue.enqueue(['node-1'])

    // First retry at 3s
    await vi.advanceTimersByTimeAsync(3000)
    expect(onResults).toHaveBeenCalledTimes(1) // attempt 1 → backoff 6s

    // Second retry at +6s
    await vi.advanceTimersByTimeAsync(6000)
    expect(onResults).toHaveBeenCalledTimes(2) // attempt 2 → backoff 12s

    // Third retry at +12s
    await vi.advanceTimersByTimeAsync(12000)
    expect(onResults).toHaveBeenCalledTimes(3) // attempt 3 → backoff 24s

    // Fourth retry at +24s
    await vi.advanceTimersByTimeAsync(24000)
    expect(onResults).toHaveBeenCalledTimes(4) // attempt 4 → backoff 48s → capped at 60s

    // Fifth retry at +48s (uncapped, still under 60s)
    await vi.advanceTimersByTimeAsync(48000)
    expect(onResults).toHaveBeenCalledTimes(5) // attempt 5 → backoff 96s → capped at 60s

    // Sixth retry at +60s (capped)
    await vi.advanceTimersByTimeAsync(60000)
    expect(onResults).toHaveBeenCalledTimes(6)
  })

  // ── cancel ──────────────────────────────

  test('cancel() clears pending timer and resets all state', () => {
    const { queue, pollFn } = createMockQueue()
    queue.enqueue(['node-1'])
    expect(queue.isRetrying.value).toBe(true)

    queue.cancel()
    expect(queue.isRetrying.value).toBe(false)
    expect(queue.retryingNodes.value).toEqual([])

    // Advance past timer — pollFn should NOT be called
    vi.advanceTimersByTime(5000)
    expect(pollFn).not.toHaveBeenCalled()
  })

  test('cancel() aborts in-flight requests', async () => {
    const { queue, pollFn } = createMockQueue()

    let capturedSignal: AbortSignal | null = null
    pollFn.mockImplementation((_nodeName: string, signal: AbortSignal) => {
      capturedSignal = signal
      return new Promise(() => {}) // never resolves
    })

    queue.enqueue(['node-1'])
    await vi.advanceTimersByTimeAsync(3000)

    expect(capturedSignal).not.toBeNull()
    expect(capturedSignal!.aborted).toBe(false)

    queue.cancel()
    expect(capturedSignal!.aborted).toBe(true)
    expect(queue.isRetrying.value).toBe(false)
  })

  // ── enqueue after cancel ────────────────

  test('enqueue after cancel starts fresh retry sequence (3s, not backoff)', async () => {
    const { queue, pollFn, onResults } = createMockQueue()
    pollFn.mockRejectedValue(new Error('timeout'))

    // First sequence: enqueue → retry at 3s → fail → next would be at 6s
    queue.enqueue(['node-1'])
    await vi.advanceTimersByTimeAsync(3000)
    expect(onResults).toHaveBeenCalledTimes(1)

    // Cancel resets attemptMap
    queue.cancel()

    // Re-enqueue same node — should use initial delay (3s), not backoff (6s)
    queue.enqueue(['node-1'])
    await vi.advanceTimersByTimeAsync(3000)
    expect(onResults).toHaveBeenCalledTimes(2) // called at 3s, not 6s
  })

  // ── dispose ─────────────────────────────

  test('dispose() resets all state (same as cancel)', () => {
    const { queue, pollFn } = createMockQueue()
    queue.enqueue(['node-1'])

    queue.dispose()
    expect(queue.isRetrying.value).toBe(false)
    expect(queue.retryingNodes.value).toEqual([])

    vi.advanceTimersByTime(5000)
    expect(pollFn).not.toHaveBeenCalled()
  })

  // ── partial recovery ────────────────────

  test('partial recovery: only still-failed nodes are retried in next round', async () => {
    const { queue, pollFn, onResults } = createMockQueue()

    let retryCount = 0
    pollFn.mockImplementation((nodeName: string) => {
      retryCount++
      // node-1 succeeds on first retry, node-2 always fails
      if (nodeName === 'node-1') return Promise.resolve(makeNodeStats('node-1'))
      return Promise.reject(new Error('timeout'))
    })

    queue.enqueue(['node-1', 'node-2'])

    // First retry at 3s
    await vi.advanceTimersByTimeAsync(3000)
    expect(onResults).toHaveBeenCalledTimes(1)
    const [, stillFailed] = onResults.mock.calls[0]
    expect(stillFailed).toEqual(['node-2'])

    // retryingNodes should only show node-2
    expect(queue.retryingNodes.value).toEqual(['node-2'])

    // Second retry — only node-2 polled
    retryCount = 0
    await vi.advanceTimersByTimeAsync(6000)
    expect(retryCount).toBe(1) // only node-2
  })

  // ── multiple enqueue calls ──────────────

  test('second enqueue cancels first pending retry', async () => {
    const { queue, pollFn } = createMockQueue()
    pollFn.mockResolvedValue(makeNodeStats('node-x'))

    queue.enqueue(['node-1'])
    // Before first timer fires, enqueue different nodes
    queue.enqueue(['node-2'])

    await vi.advanceTimersByTimeAsync(3000)

    // Should only have polled node-2, not node-1
    const calledNodes = pollFn.mock.calls.map(c => c[0])
    expect(calledNodes).toContain('node-2')
    expect(calledNodes).not.toContain('node-1')
  })
})
