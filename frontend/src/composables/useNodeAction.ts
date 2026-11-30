/**
 * useNodeAction - Composable for node operations (Cordon, Uncordon, Drain)
 *
 * Provides:
 * - cordon() / uncordon() - bulk operations returning JobSummary
 * - executeDrain() - single-node drain with progress tracking
 * - cancel() - abort ongoing drain
 * - Reactive progress and error state
 *
 * Uses Scout API streaming for real-time progress updates.
 */
import { ref, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useNotifications } from '@/composables/useNotifications'
import type { ResourceRef } from '@/composables/keyboard/types'
import type {
  NodeActionType,
  NodeActionUpdate,
  NodeStatusUpdate,
  JobSummary,
  DrainOptions,
} from '@/services/adapters/types'

// ─────────────────────────────────────────────────────────────────────────────
// UI State Types (calculated from API updates)
// ─────────────────────────────────────────────────────────────────────────────

export type DrainStatus =
  | 'pending'
  | 'draining'
  | 'cancelling'
  | 'completed'
  | 'error'

export interface DrainProgress {
  status: DrainStatus
  podsToEvict: number
  podsEvicted: number
  remainingPods: string[] // from API: pod_names
  evictedPods: string[] // calculated locally via diff
  errorMessage?: string
}

// ─────────────────────────────────────────────────────────────────────────────
// Composable Interface
// ─────────────────────────────────────────────────────────────────────────────

/** Callback for bulk operation progress updates */
export type BulkProgressCallback = (
  nodeName: string,
  status: 'in_progress' | 'done' | 'error',
  message?: string
) => void

interface UseNodeActionReturn {
  // Cordon/Uncordon (bulk)
  cordon: (nodes: ResourceRef[], onProgress?: BulkProgressCallback) => Promise<JobSummary>
  uncordon: (nodes: ResourceRef[], onProgress?: BulkProgressCallback) => Promise<JobSummary>

  // Drain (single node)
  executeDrain: (node: ResourceRef, options: DrainOptions) => void
  cancel: () => void
  canCancel: Ref<boolean>

  // Shared state
  progress: Ref<DrainProgress | null>
  isExecuting: Ref<boolean>
  error: Ref<string | null>
}

export function useNodeAction(): UseNodeActionReturn {
  const client = useScoutClient()
  const { success, error: showError } = useNotifications()

  const progress = ref<DrainProgress | null>(null)
  const isExecuting = ref(false)
  const error = ref<string | null>(null)
  const canCancel = ref(false)

  let abortController: AbortController | null = null

  // ─────────────────────────────────────────────────────────────────────────
  // Cordon / Uncordon (bulk operations)
  // ─────────────────────────────────────────────────────────────────────────

  async function cordon(
    nodes: ResourceRef[],
    onProgress?: BulkProgressCallback
  ): Promise<JobSummary> {
    console.log('[useNodeAction] cordon called with nodes:', nodes)
    return executeNodeAction(nodes, 'CORDON', onProgress)
  }

  async function uncordon(
    nodes: ResourceRef[],
    onProgress?: BulkProgressCallback
  ): Promise<JobSummary> {
    return executeNodeAction(nodes, 'UNCORDON', onProgress)
  }

  /**
   * Execute CORDON/UNCORDON.
   * Returns Promise that resolves with JobSummary when stream completes.
   */
  async function executeNodeAction(
    nodes: ResourceRef[],
    action: NodeActionType,
    onProgress?: BulkProgressCallback
  ): Promise<JobSummary> {
    if (!nodes.length) {
      throw new Error('No nodes selected')
    }

    if (!client.executeNodeAction) {
      throw new Error('Node actions not supported by current adapter')
    }

    isExecuting.value = true
    error.value = null

    return new Promise((resolve, reject) => {
      let summary: JobSummary | null = null

      client.executeNodeAction!(
        {
          clusterId: nodes[0].clusterId,
          action,
          names: nodes.map((n) => n.name),
        },
        (update: NodeActionUpdate) => {
          if (update.case === 'summary') {
            summary = update.value
          } else if (update.case === 'nodeStatus' && onProgress) {
            // Report progress for bulk operations
            const status = update.value
            const progressStatus =
              status.status === 'SUCCESS'
                ? 'done'
                : status.status === 'FAILED'
                  ? 'error'
                  : 'in_progress'
            onProgress(status.nodeName, progressStatus, status.errorMessage)
          }
        },
        undefined, // no abort signal for quick operations
        () => {
          // onComplete
          isExecuting.value = false
          if (summary) {
            if (summary.failed > 0) {
              showError(
                `${action.toLowerCase()} failed`,
                `Failed: ${summary.failedTargets.join(', ')}`
              )
            } else {
              success(
                `${action.toLowerCase()} completed`,
                `${summary.totalTargets} node(s)`
              )
            }
            resolve(summary)
          } else {
            reject(new Error('No summary received'))
          }
        },
        (err: Error) => {
          // onError
          isExecuting.value = false
          error.value = err.message
          showError(`${action.toLowerCase()} failed`, err.message)
          reject(err)
        }
      )
    })
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Drain (single node with progress)
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Execute drain on a single node.
   * Updates progress ref reactively. Does not return a Promise.
   */
  function executeDrain(node: ResourceRef, options: DrainOptions): void {
    if (!client.executeNodeAction) {
      showError('Drain failed', 'Node actions not supported by current adapter')
      return
    }

    isExecuting.value = true
    abortController = new AbortController()
    canCancel.value = true

    // Initialize progress
    progress.value = {
      status: 'pending',
      podsToEvict: 0,
      podsEvicted: 0,
      remainingPods: [],
      evictedPods: [],
    }

    client.executeNodeAction(
      {
        clusterId: node.clusterId,
        action: 'DRAIN',
        names: [node.name],
        drainOptions: options,
      },
      (update: NodeActionUpdate) => handleDrainUpdate(update),
      abortController.signal,
      () => {
        // onComplete
        isExecuting.value = false
        canCancel.value = false
        abortController = null
      },
      (err: Error) => {
        // onError
        isExecuting.value = false
        canCancel.value = false
        error.value = err.message
        abortController = null

        if (progress.value) {
          progress.value.status = 'error'
          progress.value.errorMessage = err.message
        }
      }
    )
  }

  /**
   * Handle discriminated union: nodeStatus or summary
   */
  function handleDrainUpdate(update: NodeActionUpdate): void {
    if (update.case === 'nodeStatus') {
      // Skip updates after drain completed to preserve final state
      if (progress.value?.status === 'completed' || progress.value?.status === 'error') {
        return
      }
      handleNodeStatusUpdate(update.value)
    } else if (update.case === 'summary') {
      // JobSummary received - drain complete
      const summary = update.value
      if (progress.value) {
        if (summary.failed > 0) {
          progress.value.status = 'error'
          showError('Drain failed', summary.failedTargets.join(', '))
        } else {
          progress.value.status = 'completed'
          // Ensure final counts show all pods evicted
          progress.value.podsEvicted = progress.value.podsToEvict
          success('Drain completed', 'All pods evicted successfully')
        }
      }
    }
  }

  /**
   * Calculate evicted pods by diffing remaining arrays.
   * API provides pod_names = remaining pods, not evicted.
   */
  function handleNodeStatusUpdate(update: NodeStatusUpdate): void {
    if (!progress.value) return

    const previousRemaining = new Set(progress.value.remainingPods)
    const currentRemaining = new Set(update.podNames ?? [])

    // Pods removed from remaining = evicted
    const newlyEvicted = [...previousRemaining].filter(
      (p) => !currentRemaining.has(p)
    )
    progress.value.evictedPods.push(...newlyEvicted)

    // Keep maximum podsToEvict (don't let it reset to 0 on completion)
    if (update.podsToEvict > progress.value.podsToEvict) {
      progress.value.podsToEvict = update.podsToEvict
    }

    // Update evicted count (always increasing)
    if (update.podsEvicted > progress.value.podsEvicted) {
      progress.value.podsEvicted = update.podsEvicted
    }

    progress.value.remainingPods = update.podNames ?? []

    // Status mapping: API Status -> UI DrainStatus
    const statusMap: Record<string, DrainStatus> = {
      PENDING: 'pending',
      IN_PROGRESS: 'draining',
      SUCCESS: 'completed',
      FAILED: 'error',
    }
    progress.value.status = statusMap[update.status] || 'pending'

    if (update.status === 'FAILED') {
      progress.value.errorMessage = update.errorMessage
    }
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Cancel
  // ─────────────────────────────────────────────────────────────────────────

  function cancel(): void {
    if (abortController && progress.value) {
      progress.value.status = 'cancelling'
      abortController.abort()
    }
  }

  return {
    cordon,
    uncordon,
    executeDrain,
    cancel,
    canCancel,
    progress,
    isExecuting,
    error,
  }
}
