/**
 * podStatusCompute.ts — Pod UI status computation from structuredData.
 *
 * Pure function that derives a human-readable UI status and semantic color
 * from Kubernetes pod structured data received via Scout subscriptions.
 * Called once per ADDED/MODIFIED event in handleGenericCellsEvent().
 *
 * Algorithm: three-group priority check (pod-level → container-level → phase fallback).
 * Multi-container: worst status wins (lowest priority number).
 */

import type {
  StructuredData,
  ContainerStatusInfo,
  PodUIStatus,
  PodUIColor,
} from '@/services/adapters/types-core'

// =============================================================================
// Public API
// =============================================================================

export interface PodUIStatusResult {
  uiStatus: PodUIStatus
  uiColor: PodUIColor
}

/** Status → color mapping (exported for future UI rendering) */
export const POD_STATUS_COLOR_MAP: Record<PodUIStatus, PodUIColor> = {
  Terminating: 'info',
  Evicted: 'error',
  NodeShutdown: 'muted',
  Unknown: 'muted',
  CrashLoopBackOff: 'error',
  OOMKilled: 'error',
  ImageError: 'error',
  ConfigError: 'error',
  StartError: 'error',
  Error: 'error',
  Failed: 'error',
  NotReady: 'warning',
  Initializing: 'info',
  Starting: 'info',
  Pending: 'warning',
  Completed: 'muted',
  Running: 'success',
}

/**
 * Compute pod UI status from structuredData.
 * @param structuredData - Pod structured data from Scout (may be undefined)
 * @param now - Current time (optional, for testability without fake timers)
 */
export function computePodUIStatus(
  structuredData: StructuredData | undefined,
  now?: Date,
): PodUIStatusResult {
  if (!structuredData) {
    return result('Unknown')
  }

  const status = structuredData.status
  const phase = status?.phase
  const reason = status?.reason

  // =========================================================================
  // Group 1: Pod-level overrides (checked first)
  // =========================================================================

  // #1 Terminating — deletionTimestamp is set
  if (structuredData.deletionTimestamp) {
    return result('Terminating')
  }

  // #2 Evicted — pod-level reason
  if (reason && EVICTED_REASONS.includes(reason)) {
    return result('Evicted')
  }

  // #3 NodeShutdown — pod-level reason
  if (reason && NODE_SHUTDOWN_REASONS.includes(reason)) {
    return result('NodeShutdown')
  }

  // #4 Unknown — phase is Unknown
  if (phase === 'Unknown') {
    return result('Unknown')
  }

  // Failed with specific pod-level reason
  if (phase === 'Failed' && reason && FAILED_REASONS.includes(reason)) {
    return result('Failed')
  }

  // =========================================================================
  // Group 2: Container-level (iterate all init + main containers)
  // =========================================================================

  const currentNow = now ?? new Date()
  const allContainers: ContainerStatusInfo[] = [
    ...(status?.initContainerStatuses ?? []),
    ...(status?.containerStatuses ?? []),
  ]

  let worstResult: ContainerDetectResult | null = null

  for (const container of allContainers) {
    const detected = detectContainerStatus(container, phase, currentNow)
    if (detected) {
      if (!worstResult || detected.priority < worstResult.priority) {
        worstResult = detected
      }
    }
  }

  if (worstResult) {
    return { uiStatus: worstResult.uiStatus, uiColor: worstResult.uiColor }
  }

  // =========================================================================
  // Group 3: Phase-based fallbacks
  // =========================================================================

  // Initializing — Initialized condition is False
  const conditions = status?.conditions
  if (conditions) {
    const initialized = conditions.find((c) => c.type === 'Initialized')
    if (initialized && initialized.status === 'False') {
      return result('Initializing')
    }
  }

  // Pending
  if (phase === 'Pending') {
    return result('Pending')
  }

  // Completed
  if (phase === 'Succeeded') {
    return result('Completed')
  }

  // Failed (fallback) without specific reason
  if (phase === 'Failed') {
    return result('Failed')
  }

  // Running — all containers ready
  if (phase === 'Running') {
    return result('Running')
  }

  // Default
  return result('Unknown')
}

// =============================================================================
// Internal helpers
// =============================================================================

/** Shorthand for building a result from status */
function result(uiStatus: PodUIStatus): PodUIStatusResult {
  return { uiStatus, uiColor: POD_STATUS_COLOR_MAP[uiStatus] }
}

// =============================================================================
// Container-level detection
// =============================================================================

interface ContainerDetectResult {
  uiStatus: PodUIStatus
  uiColor: PodUIColor
  priority: number
}

/**
 * Detect container-level status for a single container.
 * Returns null if no container-level status matches (falls through to Group 3).
 * Priority numbers match analysis table identifiers — lower = worse = wins.
 */
function detectContainerStatus(
  container: ContainerStatusInfo,
  phase: string | undefined,
  now: Date,
): ContainerDetectResult | null {
  const { state, lastState } = container
  const waitingReason = state?.waiting?.reason
  const terminatedReason = state?.terminated?.reason
  const terminatedExitCode = state?.terminated?.exitCode

  // #5 CrashLoopBackOff (waiting, lastState is NOT OOMKilled)
  if (
    waitingReason === 'CrashLoopBackOff' &&
    lastState?.terminated?.reason !== 'OOMKilled'
  ) {
    return { uiStatus: 'CrashLoopBackOff', uiColor: 'error', priority: 5 }
  }

  // #6 OOMKilled — terminated reason OR CrashLoop + lastState OOM
  if (terminatedReason === 'OOMKilled') {
    return { uiStatus: 'OOMKilled', uiColor: 'error', priority: 6 }
  }
  if (
    waitingReason === 'CrashLoopBackOff' &&
    lastState?.terminated?.reason === 'OOMKilled'
  ) {
    return { uiStatus: 'OOMKilled', uiColor: 'error', priority: 6 }
  }

  // #7 ImageError
  if (waitingReason && IMAGE_ERROR_REASONS.includes(waitingReason)) {
    return { uiStatus: 'ImageError', uiColor: 'error', priority: 7 }
  }

  // #8 ConfigError
  if (waitingReason && CONFIG_ERROR_REASONS.includes(waitingReason)) {
    return { uiStatus: 'ConfigError', uiColor: 'error', priority: 8 }
  }

  // #9 StartError
  if (waitingReason && START_ERROR_REASONS.includes(waitingReason)) {
    return { uiStatus: 'StartError', uiColor: 'error', priority: 9 }
  }

  // Error — terminated with reason=Error OR exitCode != 0
  if (state?.terminated) {
    if (terminatedReason === 'Error' || (terminatedExitCode != null && terminatedExitCode !== 0)) {
      return { uiStatus: 'Error', uiColor: 'error', priority: 10 }
    }
  }

  // NotReady — phase Running, container not ready, running > 30s
  if (phase === 'Running' && !container.ready && state?.running) {
    const startedAt = state.running.startedAt
    if (startedAt) {
      const elapsed = now.getTime() - new Date(startedAt).getTime()
      if (elapsed > STARTING_THRESHOLD_MS) {
        return { uiStatus: 'NotReady', uiColor: 'warning', priority: 12 }
      }
    }
  }

  // Starting — ContainerCreating/PodInitializing, or running ≤ 30s and not ready
  if (waitingReason && STARTING_REASONS.includes(waitingReason)) {
    return { uiStatus: 'Starting', uiColor: 'info', priority: 14 }
  }
  if (phase === 'Running' && !container.ready && state?.running) {
    const startedAt = state.running.startedAt
    if (startedAt) {
      const elapsed = now.getTime() - new Date(startedAt).getTime()
      if (elapsed <= STARTING_THRESHOLD_MS) {
        return { uiStatus: 'Starting', uiColor: 'info', priority: 14 }
      }
    }
  }

  return null
}

// =============================================================================
// Constants
// =============================================================================

/** Starting vs NotReady threshold: 30 seconds */
const STARTING_THRESHOLD_MS = 30_000

/** Pod-level reasons for Evicted status */
const EVICTED_REASONS = ['Evicted', 'Preempting', 'TerminatingByKubelet']

/** Pod-level reasons for NodeShutdown status */
const NODE_SHUTDOWN_REASONS = ['Shutdown', 'NodeAffinity']

/** Container waiting reasons for ImageError status */
const IMAGE_ERROR_REASONS = [
  'ImagePullBackOff',
  'ErrImagePull',
  'ErrImageNeverPull',
  'InvalidImageName',
  'RegistryUnavailable',
]

/** Container waiting reasons for ConfigError status */
const CONFIG_ERROR_REASONS = [
  'CreateContainerConfigError',
  'CreateContainerError',
]

/** Container waiting reasons for StartError status */
const START_ERROR_REASONS = ['RunContainerError', 'PostStartHookError']

/** Container waiting reasons for Starting status */
const STARTING_REASONS = ['ContainerCreating', 'PodInitializing']

/** Pod-level reasons for Failed status (Group 1, before container checks) */
const FAILED_REASONS = [
  'BackoffLimitExceeded',
  'DeadlineExceeded',
  'UnexpectedAdmissionError',
]
