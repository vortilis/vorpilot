/**
 * retryQueue.ts — Retry queue with exponential backoff for failed node stats polling.
 *
 * Provides createRetryQueue() factory that schedules retries for nodes that failed
 * during the main polling cycle. Uses per-node attempt tracking and a single
 * setTimeout per retry round. Safe to cancel/dispose at any time.
 *
 * Backoff formula: initialDelay * multiplier^(attempt - 1), capped at maxDelay.
 * Matches clustersStore.ts calculateBackoff pattern.
 *
 * cancel() performs full reset (timer + reactive state + attempt counters).
 * Each main polling cycle starts a fresh retry sequence.
 */
import { ref, readonly, type Ref } from 'vue'
import {
  RETRY_INITIAL_DELAY_MS, RETRY_MULTIPLIER, RETRY_MAX_DELAY_MS, RETRY_MAX_CONCURRENT,
} from './healthTypes'
import { pollWithConcurrencyLimit } from './healthAggregation'
import type { NodeStatsResponse } from '@/services/adapters/types'

export interface RetryQueueOptions {
  /** Poll function — same signature as main polling fn */
  pollFn: (nodeName: string, signal: AbortSignal) => Promise<NodeStatsResponse>
  /** Called with successful results after each retry round */
  onResults: (results: NodeStatsResponse[], stillFailed: string[]) => void
}

export interface RetryQueue {
  /** Enqueue failed nodes for retry. Cancels any pending retry first. */
  enqueue(failedNodes: string[]): void
  /**
   * Cancel pending retry timer + reset all state.
   * Prevents new retry batches from starting; in-flight gRPC calls
   * complete normally (individual GetNodeStats calls are fast, <2s).
   * Resets attemptMap — next enqueue starts fresh retry sequence.
   */
  cancel(): void
  /** Full cleanup: cancel + reset all state. Call in stopPolling/onUnmounted. */
  dispose(): void
  /** Currently retrying node names (readonly reactive ref) */
  readonly retryingNodes: Readonly<Ref<readonly string[]>>
  /** true when retry is scheduled or in progress */
  readonly isRetrying: Readonly<Ref<boolean>>
}

export function createRetryQueue(options: RetryQueueOptions): RetryQueue {
  const { pollFn, onResults } = options

  // Per-node attempt counter — tracks retries within current retry sequence.
  // Reset on cancel() — each main polling cycle starts fresh.
  const attemptMap = new Map<string, number>()

  const retryingNodes = ref<string[]>([])
  const isRetrying = ref(false)

  let retryTimer: ReturnType<typeof setTimeout> | null = null
  let retryAbortController: AbortController | null = null

  function calculateBackoff(attempt: number): number {
    const delay = RETRY_INITIAL_DELAY_MS * Math.pow(RETRY_MULTIPLIER, attempt - 1)
    return Math.min(delay, RETRY_MAX_DELAY_MS)
  }

  function cancelTimer(): void {
    if (retryTimer !== null) {
      clearTimeout(retryTimer)
      retryTimer = null
    }
    retryAbortController?.abort()
    retryAbortController = null
  }

  /** Reset all reactive and internal state to initial values. */
  function resetState(): void {
    attemptMap.clear()
    retryingNodes.value = []
    isRetrying.value = false
  }

  async function executeRetry(nodes: string[]): Promise<void> {
    if (nodes.length === 0) return

    retryAbortController = new AbortController()
    const signal = retryAbortController.signal

    isRetrying.value = true
    retryingNodes.value = [...nodes]

    const { results, failed } = await pollWithConcurrencyLimit<NodeStatsResponse>(
      nodes,
      pollFn,
      { maxConcurrent: RETRY_MAX_CONCURRENT, signal }
    )

    if (signal.aborted) {
      // cancel() was called mid-flight — state already reset by cancel(), just return
      return
    }

    const successResults = results
      .filter((r): r is PromiseFulfilledResult<NodeStatsResponse> => r.status === 'fulfilled')
      .map(r => r.value)

    // Update attempt counters: success → remove, fail → increment
    for (const nodeName of nodes) {
      if (failed.includes(nodeName)) {
        attemptMap.set(nodeName, (attemptMap.get(nodeName) ?? 0) + 1)
      } else {
        attemptMap.delete(nodeName)
      }
    }

    onResults(successResults, failed)

    // Schedule next round for still-failed nodes
    if (failed.length > 0) {
      const maxAttempt = Math.max(...failed.map(n => attemptMap.get(n) ?? 1))
      const delay = calculateBackoff(maxAttempt)

      retryingNodes.value = [...failed]
      retryTimer = setTimeout(() => executeRetry(failed), delay)
    } else {
      retryingNodes.value = []
      isRetrying.value = false
    }
  }

  function enqueue(failedNodes: string[]): void {
    if (failedNodes.length === 0) return

    cancelTimer()

    // Fresh retry sequence — initialize all nodes at attempt 1
    attemptMap.clear()
    for (const node of failedNodes) {
      attemptMap.set(node, 1)
    }

    isRetrying.value = true
    retryingNodes.value = [...failedNodes]

    retryTimer = setTimeout(() => executeRetry(failedNodes), RETRY_INITIAL_DELAY_MS)
  }

  function cancel(): void {
    cancelTimer()
    resetState()
  }

  function dispose(): void {
    cancelTimer()
    resetState()
  }

  return {
    enqueue,
    cancel,
    dispose,
    retryingNodes: readonly(retryingNodes),
    isRetrying: readonly(isRetrying),
  }
}
