/**
 * resourceActions-workload.ts — Workload resource actions.
 *
 * Actions: restart, portForward
 * restart uses streaming API with bulk progress and notifications.
 * portForward shows a custom dialog (execution handled by ActionDialogs.vue).
 */
import { ConnectError, Code } from '@connectrpc/connect'
import type { ActionContext, ActionResult, ResourceRef } from './resourceActions-types'
import type { useWorkloadAction, WorkloadUpdateHandler } from '@/composables/useWorkloadAction'
import type { JobSummary } from '@/services/adapters/types'
import { runWithBulkProgress, workloadProgressUpdater } from '@/composables/bulkProgressRun'
import { isDesktopMode } from '@/composables/usePlatform'
import { contextOfPlatform, restartCommands } from '@/lib/kubectlEquivalent'

// =============================================================================
// Helpers
// =============================================================================

/** gRPC-Go's own text, as the Wails bridge passes it: the code and the message. */
const GRPC_GO_ERROR = /rpc error: code = ([A-Za-z]+) desc = ([\s\S]*)/

/**
 * Parse gRPC/API error message into user-friendly format.
 * Input: "[permission_denied] User lacks permission", "ConnectError: [internal] ..."
 * or "rpc error: code = PermissionDenied desc = User lacks permission"
 * Output: "Permission denied: User lacks permission"
 */
function formatErrorMessage(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err)

  // The gRPC-Go form first: its message may hold brackets of its own.
  const grpcGo = raw.match(GRPC_GO_ERROR)
  const match = grpcGo ? [raw, pascalToSnake(grpcGo[1]), grpcGo[2]] : raw.match(/\[([^\]]+)\]\s*(.*)/)
  if (match) {
    const [, code, message] = match
    const codeMap: Record<string, string> = {
      permission_denied: 'Permission denied',
      not_found: 'Not found',
      internal: 'Server error',
      unavailable: 'Service unavailable',
      unauthenticated: 'Authentication required',
      invalid_argument: 'Invalid request',
      failed_precondition: 'Precondition failed',
      aborted: 'Resource changed on server',
    }
    const friendlyCode = codeMap[code.toLowerCase()] || code
    return message ? `${friendlyCode}: ${message}` : friendlyCode
  }

  return raw
}

// =============================================================================
// Shared dual-transport gRPC error classifier
//
// Edit→UPDATE and merge-patch both need to route a gRPC
// `Aborted` (stale resourceVersion / field-ownership conflict) to the conflict
// dialog and every other code to a toast. The code arrives in TWO shapes
// depending on transport:
//   - gRPC-Web (Connect-ES): a structured `ConnectError.code` (numeric enum).
//   - Wails bridge: the raw gRPC-Go `err.Error()` string. Two observed string
//     forms are covered: the Connect-style "[aborted] message" bracket form and
//     the gRPC-Go "rpc error: code = Aborted desc = ..." form.
// This is the one residual runtime fact; the dual-transport assertions in
// resourceActions-workload.test.ts are the gate that it is correct.
// =============================================================================

export type GrpcErrorClass = {
  /** normalized lowercase code token, e.g. 'aborted', 'not_found' */
  code: string
  /** user-friendly message (reuses the existing codeMap) */
  friendlyMessage: string
  /** true iff this is a field-ownership / stale-RV conflict (gRPC Aborted) → conflict dialog */
  isConflict: boolean
}

/**
 * Extract the gRPC code from EITHER a structured ConnectError (gRPC-Web transport)
 * OR a stringified Wails error (dual-transport). Returns a normalized
 * snake_case lowercase token (e.g. 'aborted', 'not_found') or null.
 */
function extractGrpcCode(err: unknown): string | null {
  // gRPC-Web: structured code. Code[err.code] reverse-maps to PascalCase ('Aborted'),
  // which we normalize to the snake_case token Connect uses in its string form.
  if (err instanceof ConnectError) {
    const name = Code[err.code]
    return name ? pascalToSnake(name) : null
  }
  const raw = err instanceof Error ? err.message : String(err)
  // Wails form A: gRPC-Go "rpc error: code = Aborted desc = ...". First: its
  // message may hold brackets of its own.
  const grpcGo = raw.match(GRPC_GO_ERROR)
  if (grpcGo) return pascalToSnake(grpcGo[1])
  // Wails form B: Connect-style "[aborted] message".
  const bracket = raw.match(/\[([a-z_]+)\]/i)
  if (bracket) return bracket[1].toLowerCase()
  return null
}

/** 'PermissionDenied' / 'permissionDenied' → 'permission_denied'. */
function pascalToSnake(s: string): string {
  return s.replace(/([a-z0-9])([A-Z])/g, '$1_$2').toLowerCase()
}

/**
 * Classify a thrown gRPC error for transport-agnostic routing. `isConflict` is
 * true exactly for the `aborted` code (stale resourceVersion / SSA field-owner
 * conflict) — callers reuse the existing conflict dialog; all other codes toast.
 */
export function classifyGrpcError(err: unknown): GrpcErrorClass {
  const code = extractGrpcCode(err) ?? 'unknown'
  return {
    code,
    friendlyMessage: formatErrorMessage(err), // reuse existing code→friendly mapping
    isConflict: code === 'aborted',
  }
}

// =============================================================================
// Context
// =============================================================================

interface WorkloadContext extends ActionContext {
  workloadAction: ReturnType<typeof useWorkloadAction>
}

// =============================================================================
// Factory
// =============================================================================

/**
 * Create workload actions bound to the given context.
 */
export function createWorkloadActions(ctx: WorkloadContext) {
  const { dialogStore, notifications, workloadAction, toKeyboardRef } = ctx

  /**
   * Restart deployments/daemonsets/statefulsets (rollout restart)
   * Shows confirmation dialog before executing.
   * For 2+ workloads, shows bulk progress dialog.
   */
  async function restart(resources: ResourceRef[]): Promise<ActionResult> {
    const confirmResult = await dialogStore.confirm({
      title: resources.length > 1 ? 'Restart workloads?' : 'Restart workload?',
      message: 'This will trigger a rolling restart.',
      resourceNames: resources.map((r) => r.name),
      confirmLabel: 'Restart',
      kubectlCommands: restartCommands(resources, contextOfPlatform(isDesktopMode())),
    })

    if (confirmResult !== 'confirm') {
      return { success: false, cancelled: true }
    }

    // Capture error messages from streaming updates (before potential gRPC error)
    const failedWorkloads: Array<{ name: string; error: string }> = []
    // The workloads the stream reported restarted: the success notice names
    // only them, not every one selected
    const restarted: string[] = []

    try {
      const refs = resources.map(toKeyboardRef)
      // 2+ workloads run under the bulk progress dialog, with its Cancel.
      const showBulkProgress = resources.length > 1
      const toProgress = workloadProgressUpdater(dialogStore)
      const onUpdate: WorkloadUpdateHandler = (update, target) => {
        if (update.case !== 'workloadStatus') return
        const status = update.value
        // Capture failures for better error reporting
        if (status.status === 'FAILED' && status.errorMessage) {
          failedWorkloads.push({ name: status.workloadName, error: status.errorMessage })
        }
        if (status.status === 'SUCCESS') restarted.push(status.workloadName)
        if (showBulkProgress) toProgress(update, target)
      }

      let summary: JobSummary
      if (showBulkProgress) {
        const run = await runWithBulkProgress(dialogStore, 'Restarting Workloads', refs, (signal) =>
          workloadAction.executeRestart(refs, onUpdate, signal))
        // A cancelled run is told by the dialog, which stays with its result.
        if (run.kind === 'cancelled') return { success: false, cancelled: true }
        if (run.kind === 'failed') throw run.error
        summary = run.value
      } else {
        summary = await workloadAction.executeRestart(refs, onUpdate)
      }

      // Notify success
      if (summary.successful > 0) {
        notifications.addNotification({
          id: crypto.randomUUID(),
          type: 'success',
          title:
            summary.successful === 1
              ? 'Workload restarted'
              : `${summary.successful} workload(s) restarted`,
          message: restarted.join(', '),
          createdAt: Date.now(),
          dismissed: false,
        })
      }

      // Notify failures, each with its reason when the stream gave one
      if (summary.failed > 0) {
        const failedMessage =
          failedWorkloads.length > 0
            ? failedWorkloads.map((f) => `${f.name}: ${f.error}`).join('; ')
            : summary.failedTargets.length > 0
              ? summary.failedTargets.join(', ')
              : `${summary.failed} operation(s) failed`
        notifications.addNotification({
          id: crypto.randomUUID(),
          type: 'error',
          title: `${summary.failed} restart(s) failed`,
          message: failedMessage,
          createdAt: Date.now(),
          dismissed: false,
        })
      }

      return { success: summary.failed === 0 }
    } catch (err) {
      // Use captured error messages if available, otherwise parse gRPC error
      const message = failedWorkloads.length > 0
        ? failedWorkloads.map(f => `${f.name}: ${f.error}`).join('; ')
        : formatErrorMessage(err)
      notifications.addNotification({
        id: crypto.randomUUID(),
        type: 'error',
        title: 'Restart failed',
        message,
        createdAt: Date.now(),
        dismissed: false,
      })
      return { success: false, message }
    }
  }

  /**
   * Open port-forward dialog
   * Shows PortForwardDialog to select port and create session.
   * Execution handled by ActionDialogs.vue via portForwardStore.
   */
  async function portForward(resource: ResourceRef): Promise<ActionResult> {
    const keyboardRef = toKeyboardRef(resource)

    const result = await dialogStore.showCustomDialog<{ targetPort: number; localPort: number }>(
      'action.portForward',
      { resource: keyboardRef }
    )

    if (!result) {
      return { success: false, cancelled: true }
    }

    return { success: true, async: true }
  }

  return {
    restart,
    portForward,
  }
}
