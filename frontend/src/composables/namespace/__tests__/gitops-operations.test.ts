/**
 * Tests for GitOps disable/restore — merge-patch flow.
 *
 * disableArgoCD/disableFlux/restoreGitOps now mutate via PatchResource
 * (RFC-7386 merge-patch) instead of Get→Modify→full-manifest SSA. disableArgoCD
 * keeps its FRESH getManifest as the save-for-restore read of the current
 * syncPolicy, then nulls spec.syncPolicy.automated via a minimal patch.
 */
import {
  mockListResources,
  mockGetManifest,
  mockApplyManifest,
  mockExecuteBulkAction,
  mockPatchResource,
  resetMocks,
} from './helpers'

import { vi } from 'vitest'

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    listResources: mockListResources,
    getManifest: mockGetManifest,
    applyManifest: mockApplyManifest,
    executeBulkAction: mockExecuteBulkAction,
    patchResource: mockPatchResource,
  }),
}))

import { describe, test, expect, beforeEach } from 'vitest'
import { useNamespaceAction } from '../index'
import { mergeGitOpsRecords } from '../gitops-operations'
import {
  ANN_GITOPS_SUSPENDED,
  ANN_ARGOCD_APPS,
  ANN_FLUX_KUSTOMIZATIONS,
} from '@/constants/annotations'

type PatchCall = { resourceType: string; namespace: string; name: string; patch: string }
function patchCalls(resourceType?: string): PatchCall[] {
  return mockPatchResource.mock.calls
    .map((c) => c[0] as PatchCall)
    .filter((c) => !resourceType || c.resourceType === resourceType)
}

describe('GitOps disable/restore (merge-patch)', () => {
  beforeEach(() => {
    resetMocks()
  })

  describe('disableArgoCD', () => {
    test('reads syncPolicy fresh then patches {spec:{syncPolicy:{automated:null}}}', async () => {
      // ONE fresh getManifest of the Application (save-for-restore read).
      mockGetManifest.mockResolvedValueOnce({
        manifest: JSON.stringify({
          apiVersion: 'argoproj.io/v1alpha1',
          kind: 'Application',
          metadata: { name: 'staging-app', namespace: 'argocd' },
          spec: { syncPolicy: { automated: { prune: true, selfHeal: true } } },
        }),
      })

      const { disableArgoCD } = useNamespaceAction()
      const result = await disableArgoCD('cluster-1', 'staging', [
        {
          name: 'staging-app',
          namespace: 'argocd',
          autoSyncEnabled: true,
          syncPolicy: { automated: { prune: true } },
        },
      ])

      expect(result.disabled).toEqual(['staging-app'])
      expect(result.errors).toEqual([])

      // Fresh read happened before the patch.
      expect(mockGetManifest).toHaveBeenCalled()
      const appPatch = patchCalls('applications')[0]
      expect(appPatch.namespace).toBe('argocd')
      expect(JSON.parse(appPatch.patch).spec.syncPolicy.automated).toBeNull()
    })

    test('skips apps without auto-sync', async () => {
      const { disableArgoCD } = useNamespaceAction()
      const result = await disableArgoCD('cluster-1', 'staging', [
        { name: 'manual-app', namespace: 'argocd', autoSyncEnabled: false, syncPolicy: {} },
      ])

      expect(result.disabled).toEqual([])
      expect(result.errors).toEqual([])
      expect(mockGetManifest).not.toHaveBeenCalled()
      expect(mockPatchResource).not.toHaveBeenCalled()
    })

    test('saves disabled apps to namespace annotation (merge-patch)', async () => {
      mockGetManifest.mockResolvedValueOnce({
        manifest: JSON.stringify({
          apiVersion: 'argoproj.io/v1alpha1',
          kind: 'Application',
          metadata: { name: 'staging-app', namespace: 'argocd' },
          spec: { syncPolicy: { automated: { prune: true } } },
        }),
      })

      const { disableArgoCD } = useNamespaceAction()
      await disableArgoCD('cluster-1', 'staging', [
        { name: 'staging-app', namespace: 'argocd', autoSyncEnabled: true },
      ])

      const nsPatch = patchCalls('namespaces').find((c) => {
        const ann = (JSON.parse(c.patch).metadata?.annotations ?? {}) as Record<string, string>
        return ann[ANN_GITOPS_SUSPENDED] !== undefined
      })
      expect(nsPatch).toBeDefined()
      const ann = JSON.parse(nsPatch!.patch).metadata.annotations as Record<string, string>
      expect(ann[ANN_ARGOCD_APPS]).toBeDefined()
    })
  })

  describe('disableFlux', () => {
    test('patches Kustomization with minimal {spec:{suspend:true}} (no Kustomization read)', async () => {
      const { disableFlux } = useNamespaceAction()
      const result = await disableFlux(
        'cluster-1',
        'staging',
        [{ name: 'staging-k', namespace: 'flux-system', interval: '10m', suspended: false }],
        []
      )

      expect(result.disabled.kustomizations).toEqual(['staging-k'])
      expect(result.errors).toEqual([])

      const kPatch = patchCalls('kustomizations')[0]
      expect(kPatch.namespace).toBe('flux-system')
      const sent = JSON.parse(kPatch.patch)
      expect(sent.spec.suspend).toBe(true)
      expect(Object.keys(sent.spec)).toEqual(['suspend']) // minimal
    })

    test('skips already suspended Kustomizations', async () => {
      const { disableFlux } = useNamespaceAction()
      const result = await disableFlux(
        'cluster-1',
        'staging',
        [{ name: 'suspended-k', namespace: 'flux-system', interval: '10m', suspended: true }],
        []
      )

      // Was already suspended → not newly suspended, no Kustomization patch.
      expect(result.disabled.kustomizations).toEqual([])
      expect(patchCalls('kustomizations')).toHaveLength(0)
    })

    test('handles HelmReleases', async () => {
      const { disableFlux } = useNamespaceAction()
      const result = await disableFlux('cluster-1', 'staging', [], [
        { name: 'my-release', namespace: 'staging', suspended: false },
      ])

      expect(result.disabled.helmReleases).toEqual(['my-release'])
      expect(result.errors).toEqual([])
      expect(JSON.parse(patchCalls('helmreleases')[0].patch).spec.suspend).toBe(true)
    })

    test('a second Suspend keeps what the first saved (it found them already suspended)', async () => {
      // The first run suspended staging-k; the namespace keeps its record.
      const first = [{ name: 'staging-k', namespace: 'flux-system', wasAlreadySuspended: false }]
      mockGetManifest.mockResolvedValueOnce({
        manifest: JSON.stringify({
          metadata: { name: 'staging', annotations: { [ANN_FLUX_KUSTOMIZATIONS]: JSON.stringify(first) } },
        }),
      })

      const { disableFlux } = useNamespaceAction()
      await disableFlux(
        'cluster-1',
        'staging',
        [
          { name: 'staging-k', namespace: 'flux-system', interval: '10m', suspended: true },
          { name: 'other-k', namespace: 'flux-system', interval: '10m', suspended: false },
        ],
        []
      )

      const nsPatch = patchCalls('namespaces').at(-1)!
      const saved = JSON.parse(
        (JSON.parse(nsPatch.patch).metadata.annotations as Record<string, string>)[ANN_FLUX_KUSTOMIZATIONS]
      )
      // staging-k is restored on Resume (its first record wins), other-k joins.
      expect(saved).toEqual([
        { name: 'staging-k', namespace: 'flux-system', wasAlreadySuspended: false },
        { name: 'other-k', namespace: 'flux-system', wasAlreadySuspended: false },
      ])
    })
  })

  describe('mergeGitOpsRecords', () => {
    test('saved records win, new ones join, unreadable saved ones are dropped', () => {
      const fresh = [
        { name: 'a', namespace: 'argocd', v: 2 },
        { name: 'b', namespace: 'argocd', v: 2 },
      ]
      expect(mergeGitOpsRecords(JSON.stringify([{ name: 'a', namespace: 'argocd', v: 1 }]), fresh)).toEqual([
        { name: 'a', namespace: 'argocd', v: 1 },
        { name: 'b', namespace: 'argocd', v: 2 },
      ])
      expect(mergeGitOpsRecords(undefined, fresh)).toEqual(fresh)
      expect(mergeGitOpsRecords('{not json', fresh)).toEqual(fresh)
    })
  })

  describe('restoreGitOps', () => {
    test('restores ArgoCD syncPolicy from namespace annotation via patch', async () => {
      const savedApps = [
        { name: 'staging-app', namespace: 'argocd', originalSyncPolicy: { automated: { prune: true } } },
      ]
      // Only ONE getManifest: the namespace (to read annotations). Per-app restore is a patch.
      mockGetManifest.mockResolvedValueOnce({
        manifest: JSON.stringify({
          metadata: {
            name: 'staging',
            annotations: {
              [ANN_GITOPS_SUSPENDED]: 'true',
              [ANN_ARGOCD_APPS]: JSON.stringify(savedApps),
            },
          },
        }),
      })

      const { restoreGitOps } = useNamespaceAction()
      await restoreGitOps('cluster-1', 'staging')

      const appPatch = patchCalls('applications')[0]
      expect(appPatch).toBeDefined()
      expect(JSON.parse(appPatch.patch).spec.syncPolicy).toEqual({ automated: { prune: true } })
    })

    test('does nothing if gitops-suspended annotation is not true', async () => {
      mockGetManifest.mockResolvedValueOnce({
        manifest: JSON.stringify({ metadata: { name: 'staging', annotations: {} } }),
      })

      const { restoreGitOps } = useNamespaceAction()
      await restoreGitOps('cluster-1', 'staging')

      expect(mockPatchResource).not.toHaveBeenCalled()
    })

    test('restores Flux Kustomization (unsuspends) via {spec:{suspend:false}}', async () => {
      const savedKustomizations = [
        { name: 'staging-k', namespace: 'flux-system', wasAlreadySuspended: false },
      ]
      mockGetManifest.mockResolvedValueOnce({
        manifest: JSON.stringify({
          metadata: {
            name: 'staging',
            annotations: {
              [ANN_GITOPS_SUSPENDED]: 'true',
              [ANN_FLUX_KUSTOMIZATIONS]: JSON.stringify(savedKustomizations),
            },
          },
        }),
      })

      const { restoreGitOps } = useNamespaceAction()
      await restoreGitOps('cluster-1', 'staging')

      const kPatch = patchCalls('kustomizations')[0]
      expect(kPatch).toBeDefined()
      expect(JSON.parse(kPatch.patch).spec.suspend).toBe(false)
    })

    test('does not unsuspend if wasAlreadySuspended', async () => {
      const savedKustomizations = [
        { name: 'already-suspended-k', namespace: 'flux-system', wasAlreadySuspended: true },
      ]
      mockGetManifest.mockResolvedValueOnce({
        manifest: JSON.stringify({
          metadata: {
            name: 'staging',
            annotations: {
              [ANN_GITOPS_SUSPENDED]: 'true',
              [ANN_FLUX_KUSTOMIZATIONS]: JSON.stringify(savedKustomizations),
            },
          },
        }),
      })

      const { restoreGitOps } = useNamespaceAction()
      await restoreGitOps('cluster-1', 'staging')

      expect(patchCalls('kustomizations')).toHaveLength(0)
    })

    test('removes gitops annotations from namespace via merge-patch null-delete', async () => {
      mockGetManifest.mockResolvedValueOnce({
        manifest: JSON.stringify({
          apiVersion: 'v1',
          kind: 'Namespace',
          metadata: {
            name: 'staging',
            annotations: { [ANN_GITOPS_SUSPENDED]: 'true', 'other-annotation': 'keep-me' },
          },
        }),
      })

      const { restoreGitOps } = useNamespaceAction()
      await restoreGitOps('cluster-1', 'staging')

      // removeAnnotations is a blind merge-patch nulling only the gitops keys.
      const nsPatch = patchCalls('namespaces').at(-1)!
      const ann = JSON.parse(nsPatch.patch).metadata.annotations as Record<string, string | null>
      expect(ann[ANN_GITOPS_SUSPENDED]).toBeNull()
      // The merge-patch never touches unrelated keys (RFC-7386).
      expect('other-annotation' in ann).toBe(false)
    })
  })

  describe('isGitOpsSuspended', () => {
    test('returns true when annotation exists', async () => {
      mockGetManifest.mockResolvedValueOnce({
        manifest: JSON.stringify({ metadata: { annotations: { [ANN_GITOPS_SUSPENDED]: 'true' } } }),
      })
      const { isGitOpsSuspended } = useNamespaceAction()
      expect(await isGitOpsSuspended('cluster-1', 'staging')).toBe(true)
    })

    test('returns false when annotation missing', async () => {
      mockGetManifest.mockResolvedValueOnce({
        manifest: JSON.stringify({ metadata: { annotations: {} } }),
      })
      const { isGitOpsSuspended } = useNamespaceAction()
      expect(await isGitOpsSuspended('cluster-1', 'staging')).toBe(false)
    })

    test('returns false when annotation is not "true"', async () => {
      mockGetManifest.mockResolvedValueOnce({
        manifest: JSON.stringify({
          metadata: { annotations: { [ANN_GITOPS_SUSPENDED]: 'false' } },
        }),
      })
      const { isGitOpsSuspended } = useNamespaceAction()
      expect(await isGitOpsSuspended('cluster-1', 'staging')).toBe(false)
    })

    test('returns false on error', async () => {
      mockGetManifest.mockRejectedValueOnce(new Error('Not found'))
      const { isGitOpsSuspended } = useNamespaceAction()
      expect(await isGitOpsSuspended('cluster-1', 'staging')).toBe(false)
    })
  })
})
