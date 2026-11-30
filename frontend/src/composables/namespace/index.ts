/**
 * Namespace suspend/resume — Barrel exports
 *
 * Re-exports all public API from namespace sub-modules.
 * Import from '@/composables/namespace' for all namespace operations.
 */

// ─────────────────────────────────────────────────────────────────────────────
// Main composable
// ─────────────────────────────────────────────────────────────────────────────

export { useNamespaceAction } from './useNamespaceAction'

// ─────────────────────────────────────────────────────────────────────────────
// Sub-module exports (for testing/advanced use)
// ─────────────────────────────────────────────────────────────────────────────

// Collection
export { collectResources, getSuspendedStats } from './collect'

// Annotations
export { addAnnotations, removeAnnotations } from './annotations'

// GitOps Detection
export { detectGitOpsFromLabels, fetchGitOpsDetails } from './gitops-detection'

// GitOps Operations
export { disableArgoCD, disableFlux, restoreGitOps, isGitOpsSuspended } from './gitops-operations'

// ─────────────────────────────────────────────────────────────────────────────
// Types
// ─────────────────────────────────────────────────────────────────────────────

export type {
  SuspendStats,
  GitOpsInfo,
  GitOpsDetectionResult,
  GitOpsChoice,
  CleanupItem,
  SuspendOptions,
  WorkloadItem,
  CollectResult,
  SuspendResult,
  SuspendUpdate,
} from './types'

// ─────────────────────────────────────────────────────────────────────────────
// Helpers & Constants
// ─────────────────────────────────────────────────────────────────────────────

export { emptyStats, emptyGitOpsInfo } from './types'
