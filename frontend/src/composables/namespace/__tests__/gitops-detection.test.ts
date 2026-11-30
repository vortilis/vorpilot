/**
 * Tests for GitOps detection from workload labels.
 *
 * Tests cover:
 * - ArgoCD detection from argocd.argoproj.io/instance label
 * - Flux Kustomization detection from kustomize.toolkit.fluxcd.io/name label
 * - Flux HelmRelease detection from helm.toolkit.fluxcd.io/name label
 * - hasActiveGitOps logic (auto-sync, suspended state)
 * - RBAC fallback when list fails
 * - Resume mode (GitOps detection skipped)
 */
import {
  mockListResources,
  mockGetManifest,
  mockApplyManifest,
  mockExecuteBulkAction,
  resetMocks,
  mockAllListResources,
} from './helpers'

import { vi } from 'vitest'

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    listResources: mockListResources,
    getManifest: mockGetManifest,
    applyManifest: mockApplyManifest,
    executeBulkAction: mockExecuteBulkAction,
  }),
}))

import { describe, test, expect, beforeEach } from 'vitest'
import { useNamespaceAction } from '../index'
import { ANN_ORIGINAL_REPLICAS } from '@/constants/annotations'

describe('GitOps detection', () => {
  beforeEach(() => {
    resetMocks()
  })

  describe('detectGitOpsFromLabels', () => {
    test('detects ArgoCD from workload labels', async () => {
      // Mock 8 workload calls
      mockAllListResources(
        [
          {
            metadata: {
              name: 'web',
              labels: { 'argocd.argoproj.io/instance': 'staging-app' },
            },
            spec: { replicas: 2 },
          },
        ],
        [],
        [],
        [],
        [],
        [],
        []
      )
      // Mock ArgoCD Applications list (called after workloads when GitOps labels detected)
      mockListResources.mockResolvedValueOnce({
        items: [
          {
            metadata: { name: 'staging-app', namespace: 'argocd' },
            spec: {
              destination: { namespace: 'my-namespace' },
              syncPolicy: { automated: { prune: true } },
            },
          },
        ],
      })

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      expect(result.gitops).toBeDefined()
      expect(result.gitops.argocdApps).toHaveLength(1)
      expect(result.gitops.argocdApps[0].name).toBe('staging-app')
      expect(result.gitops.argocdApps[0].autoSyncEnabled).toBe(true)
      expect(result.gitops.hasActiveGitOps).toBe(true)
    })

    test('detects Flux Kustomization from workload labels', async () => {
      mockAllListResources(
        [
          {
            metadata: {
              name: 'api',
              labels: { 'kustomize.toolkit.fluxcd.io/name': 'staging-kustomization' },
            },
            spec: { replicas: 1 },
          },
        ],
        [],
        [],
        [],
        [],
        [],
        []
      )
      // Mock Flux Kustomizations list
      mockListResources.mockResolvedValueOnce({
        items: [
          {
            metadata: { name: 'staging-kustomization', namespace: 'flux-system' },
            spec: {
              targetNamespace: 'my-namespace',
              interval: '10m',
              suspend: false,
            },
          },
        ],
      })

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      expect(result.gitops).toBeDefined()
      expect(result.gitops.fluxKustomizations).toHaveLength(1)
      expect(result.gitops.fluxKustomizations[0].name).toBe('staging-kustomization')
      expect(result.gitops.fluxKustomizations[0].interval).toBe('10m')
      expect(result.gitops.hasActiveGitOps).toBe(true)
    })

    test('detects Flux HelmRelease from workload labels', async () => {
      mockAllListResources(
        [
          {
            metadata: {
              name: 'frontend',
              labels: { 'helm.toolkit.fluxcd.io/name': 'frontend-release' },
            },
            spec: { replicas: 1 },
          },
        ],
        [],
        [],
        [],
        [],
        [],
        []
      )
      // Mock Flux HelmReleases list
      mockListResources.mockResolvedValueOnce({
        items: [
          {
            metadata: { name: 'frontend-release', namespace: 'my-namespace' },
            spec: { suspend: false },
          },
        ],
      })

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      expect(result.gitops).toBeDefined()
      expect(result.gitops.fluxHelmReleases).toHaveLength(1)
      expect(result.gitops.fluxHelmReleases[0].name).toBe('frontend-release')
      expect(result.gitops.hasActiveGitOps).toBe(true)
    })

    test('returns empty gitops when no labels detected', async () => {
      mockAllListResources(
        [{ metadata: { name: 'web' }, spec: { replicas: 2 } }],
        [],
        [],
        [],
        [],
        [],
        []
      )

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      expect(result.gitops.hasActiveGitOps).toBe(false)
      expect(result.gitops.argocdApps).toHaveLength(0)
      expect(result.gitops.fluxKustomizations).toHaveLength(0)
      expect(result.gitops.fluxHelmReleases).toHaveLength(0)
    })

    test('hasActiveGitOps false when ArgoCD manual sync', async () => {
      mockAllListResources(
        [
          {
            metadata: {
              name: 'web',
              labels: { 'argocd.argoproj.io/instance': 'staging-app' },
            },
            spec: { replicas: 2 },
          },
        ],
        [],
        [],
        [],
        [],
        [],
        []
      )
      // ArgoCD app without automated sync
      mockListResources.mockResolvedValueOnce({
        items: [
          {
            metadata: { name: 'staging-app', namespace: 'argocd' },
            spec: {
              destination: { namespace: 'my-namespace' },
              syncPolicy: {}, // no automated
            },
          },
        ],
      })

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      expect(result.gitops.argocdApps).toHaveLength(1)
      expect(result.gitops.argocdApps[0].autoSyncEnabled).toBe(false)
      expect(result.gitops.hasActiveGitOps).toBe(false)
    })

    test('hasActiveGitOps false when Flux Kustomization suspended', async () => {
      mockAllListResources(
        [
          {
            metadata: {
              name: 'api',
              labels: { 'kustomize.toolkit.fluxcd.io/name': 'staging-ks' },
            },
            spec: { replicas: 1 },
          },
        ],
        [],
        [],
        [],
        [],
        [],
        []
      )
      mockListResources.mockResolvedValueOnce({
        items: [
          {
            metadata: { name: 'staging-ks', namespace: 'flux-system' },
            spec: {
              targetNamespace: 'my-namespace',
              interval: '10m',
              suspend: true, // suspended
            },
          },
        ],
      })

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      expect(result.gitops.fluxKustomizations[0].suspended).toBe(true)
      expect(result.gitops.hasActiveGitOps).toBe(false)
    })
  })

  describe('RBAC fallback', () => {
    test('falls back to getManifest when list fails', async () => {
      mockAllListResources(
        [
          {
            metadata: {
              name: 'web',
              labels: { 'argocd.argoproj.io/instance': 'staging-app' },
            },
            spec: { replicas: 2 },
          },
        ],
        [],
        [],
        [],
        [],
        [],
        []
      )
      // Mock ArgoCD list FAILURE (RBAC)
      mockListResources.mockRejectedValueOnce(new Error('Forbidden'))
      // Mock fallback getManifest for specific app
      mockGetManifest.mockResolvedValueOnce({
        manifest: JSON.stringify({
          metadata: { name: 'staging-app', namespace: 'argocd' },
          spec: {
            destination: { namespace: 'my-namespace' },
            syncPolicy: { automated: { prune: true } },
          },
        }),
      })

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      // Should still detect the app via fallback
      expect(result.gitops.argocdApps).toHaveLength(1)
      expect(result.gitops.argocdApps[0].name).toBe('staging-app')
      // No detection issues if fallback succeeded
      expect(result.gitopsDetectionIssues).toHaveLength(0)
    })

    test('reports detection issues when fallback also fails', async () => {
      mockAllListResources(
        [
          {
            metadata: {
              name: 'web',
              labels: { 'argocd.argoproj.io/instance': 'staging-app' },
            },
            spec: { replicas: 2 },
          },
        ],
        [],
        [],
        [],
        [],
        [],
        []
      )
      // Mock ArgoCD list FAILURE
      mockListResources.mockRejectedValueOnce(new Error('Forbidden'))
      // Mock fallback getManifest FAILURE
      mockGetManifest.mockRejectedValueOnce(new Error('Not Found'))

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      // Should have detection issue
      expect(result.gitopsDetectionIssues).toHaveLength(1)
      expect(result.gitopsDetectionIssues[0].tool).toBe('argocd')
      expect(result.gitopsDetectionIssues[0].unverifiedApps).toContain('staging-app')
    })
  })

  describe('resume mode', () => {
    test('skips GitOps detection in resume mode', async () => {
      mockAllListResources(
        [
          {
            metadata: {
              name: 'web',
              labels: { 'argocd.argoproj.io/instance': 'staging-app' },
              annotations: { [ANN_ORIGINAL_REPLICAS]: '1' },
            },
            spec: { replicas: 0 },
          },
        ],
        [],
        [],
        [],
        [],
        [],
        []
      )
      // Should NOT call additional listResources for GitOps CRDs in resume mode

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace', true)

      // GitOps detection skipped
      expect(result.gitops.hasActiveGitOps).toBe(false)
      expect(result.gitops.argocdApps).toHaveLength(0)
      // Only the 7 listResources calls of the namespace's kinds, no GitOps CRD calls
      expect(mockListResources).toHaveBeenCalledTimes(7)
    })
  })
})
