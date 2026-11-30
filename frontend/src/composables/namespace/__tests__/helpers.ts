/**
 * Shared test utilities for namespace composable tests.
 *
 * Provides mock functions, fixtures, and helpers used across
 * all namespace test files.
 */
import { vi } from 'vitest'

// ─────────────────────────────────────────────────────────────────────────────
// Mock functions (shared across all tests)
// ─────────────────────────────────────────────────────────────────────────────

export const mockListResources = vi.fn()
export const mockGetManifest = vi.fn()
export const mockApplyManifest = vi.fn()
export const mockExecuteBulkAction = vi.fn()
// Family-2 ops patch via PatchResource. Default resolves OK so
// suspend/resume/annotation flows succeed unless a test overrides it.
export const mockPatchResource = vi.fn()

// ─────────────────────────────────────────────────────────────────────────────
// Stats helper
// ─────────────────────────────────────────────────────────────────────────────

/** Helper: create full SuspendStats with defaults */
export const stats = (
  deployments = 0,
  statefulsets = 0,
  cronjobs = 0,
  daemonsets = 0,
  replicasets = 0,
  jobs = 0,
  orphanPods = 0,
  failed = 0
) => ({
  deployments,
  statefulsets,
  cronjobs,
  daemonsets,
  replicasets,
  jobs,
  orphanPods,
  failed,
})

// ─────────────────────────────────────────────────────────────────────────────
// Mock the 7 listResources calls of collectResources (deploy, sts, cj, ds, rs, jobs, pods)
// ─────────────────────────────────────────────────────────────────────────────

/** Helper: mock the 7 listResources calls of collectResources (deploy, sts, cj, ds, rs, jobs, pods) */
export const mockAllListResources = (
  deployments: unknown[] = [],
  statefulsets: unknown[] = [],
  cronjobs: unknown[] = [],
  daemonsets: unknown[] = [],
  replicasets: unknown[] = [],
  jobs: unknown[] = [],
  pods: unknown[] = []
) => {
  mockListResources
    .mockResolvedValueOnce({ items: deployments })
    .mockResolvedValueOnce({ items: statefulsets })
    .mockResolvedValueOnce({ items: cronjobs })
    .mockResolvedValueOnce({ items: daemonsets })
    .mockResolvedValueOnce({ items: replicasets })
    .mockResolvedValueOnce({ items: jobs })
    .mockResolvedValueOnce({ items: pods })
}

// ─────────────────────────────────────────────────────────────────────────────
// Namespace mock helper
// ─────────────────────────────────────────────────────────────────────────────

/** Helper: create namespace JSON manifest */
export const mockNamespace = (name: string, annotations: Record<string, string> = {}) =>
  JSON.stringify({
    apiVersion: 'v1',
    kind: 'Namespace',
    metadata: { name, annotations },
  })

// ─────────────────────────────────────────────────────────────────────────────
// Reset all mocks (call in beforeEach)
// ─────────────────────────────────────────────────────────────────────────────

/** Reset all mocks - call in beforeEach */
export const resetMocks = () => {
  vi.clearAllMocks()
  // PatchResource returns {object,resourceVersion} on success. Default it so
  // patch-based suspend/resume/annotation flows resolve unless a test overrides.
  mockPatchResource.mockResolvedValue({ object: {}, resourceVersion: '1' })
}
