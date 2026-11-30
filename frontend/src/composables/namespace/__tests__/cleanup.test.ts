/**
 * Tests for Jobs and Orphan Pods cleanup.
 *
 * Tests cover:
 * - collectResources filtering for jobs and orphan pods
 * - Suspend with cleanup (DELETE jobs and pods)
 * - Force cleanup with gracePeriodSeconds: 0
 * - Error handling for cleanup operations
 */
import {
  mockListResources,
  mockGetManifest,
  mockApplyManifest,
  mockExecuteBulkAction,
  mockPatchResource,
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
    patchResource: mockPatchResource,
  }),
}))

import { describe, test, expect, beforeEach } from 'vitest'
import { useNamespaceAction } from '../index'
import { addAnnotations, removeAnnotations } from '../annotations'
import { ANN_ORIGINAL_REPLICAS } from '@/constants/annotations'

type BulkRequest = { resources: Array<{ namespace: string; name: string }> }

/** Bulk deletes succeed: an update per resource, then the summary (as Scout streams them) */
function deletesSucceed() {
  mockExecuteBulkAction.mockImplementation((request: BulkRequest, callback: (update: object) => void) => {
    for (const r of request.resources) {
      callback({ resourceName: r.name, resourceNamespace: r.namespace, success: true, message: '', completed: false })
    }
    callback({ resourceName: '', resourceNamespace: '', success: true, message: '', completed: true })
    return () => {}
  })
}

describe('Jobs and Orphan Pods', () => {
  beforeEach(() => {
    resetMocks()
  })

  describe('collectResources', () => {
    test('includes running jobs (active > 0)', async () => {
      mockAllListResources(
        [],
        [],
        [],
        [],
        [],
        [
          { metadata: { name: 'job-running', namespace: 'my-namespace' }, status: { active: 1 } },
          { metadata: { name: 'job-done', namespace: 'my-namespace' }, status: { succeeded: 1 } },
        ],
        []
      )

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      expect(result.stats.jobs).toBe(1)
      expect(result.cleanupItems).toHaveLength(1)
      expect(result.cleanupItems[0]._type).toBe('jobs')
      expect(result.cleanupItems[0].metadata.name).toBe('job-running')
    })

    test('includes jobs without status (not yet started)', async () => {
      mockAllListResources(
        [],
        [],
        [],
        [],
        [],
        [
          { metadata: { name: 'job-new', namespace: 'my-namespace' }, status: {} },
        ],
        []
      )

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      // Job with empty status is considered running (not completed)
      expect(result.stats.jobs).toBe(1)
    })

    test('excludes completed jobs (succeeded > 0)', async () => {
      mockAllListResources(
        [],
        [],
        [],
        [],
        [],
        [
          { metadata: { name: 'job-done', namespace: 'my-namespace' }, status: { succeeded: 1 } },
        ],
        []
      )

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      expect(result.stats.jobs).toBe(0)
      expect(result.cleanupItems).toHaveLength(0)
    })

    test('excludes failed jobs (failed > 0)', async () => {
      mockAllListResources(
        [],
        [],
        [],
        [],
        [],
        [
          { metadata: { name: 'job-failed', namespace: 'my-namespace' }, status: { failed: 1 } },
        ],
        []
      )

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      expect(result.stats.jobs).toBe(0)
    })

    test('includes orphan pods (no ownerReferences)', async () => {
      mockAllListResources(
        [],
        [],
        [],
        [],
        [],
        [],
        [
          { metadata: { name: 'pod-orphan', namespace: 'my-namespace' } },
          {
            metadata: {
              name: 'pod-owned',
              namespace: 'my-namespace',
              ownerReferences: [{ kind: 'ReplicaSet', name: 'rs' }],
            },
          },
        ]
      )

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      expect(result.stats.orphanPods).toBe(1)
      expect(result.cleanupItems).toHaveLength(1)
      expect(result.cleanupItems[0]._type).toBe('pods')
      expect(result.cleanupItems[0].metadata.name).toBe('pod-orphan')
    })

    test('includes pods with empty ownerReferences array', async () => {
      mockAllListResources(
        [],
        [],
        [],
        [],
        [],
        [],
        [{ metadata: { name: 'pod-orphan', namespace: 'my-namespace', ownerReferences: [] } }]
      )

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      expect(result.stats.orphanPods).toBe(1)
    })

    test('jobs and orphan pods NOT included in resume mode', async () => {
      mockAllListResources(
        [
          {
            metadata: { name: 'deploy-suspended', annotations: { [ANN_ORIGINAL_REPLICAS]: '2' } },
            spec: { replicas: 0 },
          },
        ],
        [],
        [],
        [],
        [],
        [{ metadata: { name: 'job-running', namespace: 'my-namespace' }, status: { active: 1 } }],
        [{ metadata: { name: 'pod-orphan', namespace: 'my-namespace' } }]
      )

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace', true)

      // Jobs and pods should be excluded in resume mode
      expect(result.stats.jobs).toBe(0)
      expect(result.stats.orphanPods).toBe(0)
      expect(result.cleanupItems).toHaveLength(0)
      // But deployment should be included
      expect(result.stats.deployments).toBe(1)
    })

    test('cleanup items included in names array', async () => {
      mockAllListResources(
        [{ metadata: { name: 'deploy-1' }, spec: { replicas: 1 } }],
        [],
        [],
        [],
        [],
        [{ metadata: { name: 'job-1', namespace: 'my-namespace' }, status: { active: 1 } }],
        [{ metadata: { name: 'pod-1', namespace: 'my-namespace' } }]
      )

      const { collectResources } = useNamespaceAction()
      const result = await collectResources('cluster-1', 'my-namespace')

      expect(result.names).toContain('deployment/deploy-1')
      expect(result.names).toContain('job/job-1')
      expect(result.names).toContain('pod/pod-1')
    })
  })

  describe('suspend with cleanup', () => {
    test('deletes jobs via executeBulkAction', async () => {
      // Mock namespace annotation
      mockApplyManifest.mockResolvedValue({ success: true })
      mockGetManifest.mockResolvedValue({
        manifest: JSON.stringify({
          apiVersion: 'v1',
          kind: 'Namespace',
          metadata: { name: 'my-namespace' },
        }),
      })

      deletesSucceed()

      const cleanupItems = [
        { _type: 'jobs' as const, metadata: { name: 'job-1', namespace: 'my-namespace' } },
      ]

      const { suspend } = useNamespaceAction()
      const onProgress = vi.fn()
      const result = await suspend('cluster-1', 'my-namespace', [], cleanupItems, onProgress)

      expect(result.success).toBe(true)
      expect(result.stats.jobs).toBe(1)

      // Verify executeBulkAction called with DELETE
      expect(mockExecuteBulkAction).toHaveBeenCalledWith(
        expect.objectContaining({
          actionType: 'DELETE',
          resources: [{ namespace: 'my-namespace', resourceType: 'jobs', name: 'job-1' }],
        }),
        expect.any(Function)
      )
    })

    test('deletes orphan pods via executeBulkAction', async () => {
      mockApplyManifest.mockResolvedValue({ success: true })
      mockGetManifest.mockResolvedValue({
        manifest: JSON.stringify({
          apiVersion: 'v1',
          kind: 'Namespace',
          metadata: { name: 'my-namespace' },
        }),
      })

      deletesSucceed()

      const cleanupItems = [
        { _type: 'pods' as const, metadata: { name: 'pod-1', namespace: 'my-namespace' } },
      ]

      const { suspend } = useNamespaceAction()
      const result = await suspend('cluster-1', 'my-namespace', [], cleanupItems, vi.fn())

      expect(result.success).toBe(true)
      expect(result.stats.orphanPods).toBe(1)

      expect(mockExecuteBulkAction).toHaveBeenCalledWith(
        expect.objectContaining({
          actionType: 'DELETE',
          resources: [{ namespace: 'my-namespace', resourceType: 'pods', name: 'pod-1' }],
        }),
        expect.any(Function)
      )
    })

    test('reports cleanup errors', async () => {
      mockApplyManifest.mockResolvedValue({ success: true })
      mockGetManifest.mockResolvedValue({
        manifest: JSON.stringify({
          apiVersion: 'v1',
          kind: 'Namespace',
          metadata: { name: 'my-namespace' },
        }),
      })

      // The job's delete fails; the stream still ends with its summary
      mockExecuteBulkAction.mockImplementation((request: BulkRequest, callback: (update: object) => void) => {
        for (const r of request.resources) {
          callback({ resourceName: r.name, resourceNamespace: r.namespace, success: false, message: 'Delete failed', completed: false })
        }
        callback({ resourceName: '', resourceNamespace: '', success: false, message: '', completed: true })
        return () => {}
      })

      const cleanupItems = [
        { _type: 'jobs' as const, metadata: { name: 'job-1', namespace: 'my-namespace' } },
      ]

      const { suspend } = useNamespaceAction()
      const onProgress = vi.fn()
      const result = await suspend('cluster-1', 'my-namespace', [], cleanupItems, onProgress)

      // Operation continues, but errors are collected
      expect(result.errors).toHaveLength(1)
      expect(result.errors[0].resource).toBe('job/job-1')

      // Progress callback reports error
      expect(onProgress).toHaveBeenCalledWith(
        expect.objectContaining({ resourceName: 'job/job-1', status: 'error' })
      )
    })

    test('force cleanup deletes all remaining pods with grace=0', async () => {
      mockApplyManifest.mockResolvedValue({ success: true })
      mockGetManifest.mockResolvedValue({
        manifest: JSON.stringify({
          apiVersion: 'v1',
          kind: 'Namespace',
          metadata: { name: 'my-namespace' },
        }),
      })

      // Mock listResources for force cleanup pod list
      mockListResources.mockResolvedValue({
        items: [
          { metadata: { name: 'pod-1', namespace: 'my-namespace' } },
          { metadata: { name: 'pod-2', namespace: 'my-namespace' } },
        ],
      })

      deletesSucceed()

      const { suspend } = useNamespaceAction()
      const onProgress = vi.fn()
      await suspend('cluster-1', 'my-namespace', [], [], onProgress, { forceCleanup: true })

      // One bulk delete of every pod, grace 0 and force
      const forceCalls = mockExecuteBulkAction.mock.calls.filter(
        (call) => call[0].deleteParams?.gracePeriodSeconds === 0
      )
      expect(forceCalls).toHaveLength(1)
      expect(forceCalls[0][0].deleteParams.force).toBe(true)
      expect(forceCalls[0][0].resources.map((r: { name: string }) => r.name)).toEqual(['pod-1', 'pod-2'])

      // Progress should include force cleanup step (not individual pods)
      expect(onProgress).toHaveBeenCalledWith(
        expect.objectContaining({ resourceName: '(force cleanup)', status: 'in_progress' })
      )
      expect(onProgress).toHaveBeenCalledWith(
        expect.objectContaining({ resourceName: '(force cleanup)', status: 'success' })
      )
    })
  })

  describe('annotation merge-patch', () => {
    test('addAnnotations sends {metadata:{annotations:{k:v}}} (no retry loop)', async () => {
      await addAnnotations('c', 'n', 'deployments', 'd', { foo: 'bar' })
      // No SSA applyManifest path anymore.
      expect(mockApplyManifest).not.toHaveBeenCalled()
      const sent = JSON.parse(mockPatchResource.mock.calls.at(-1)![0].patch)
      expect(sent).toEqual({ metadata: { annotations: { foo: 'bar' } } })
      expect(mockPatchResource.mock.calls.at(-1)![0].patchType).toBe('MERGE')
    })

    test('removeAnnotations sends {metadata:{annotations:{k:null}}}', async () => {
      await removeAnnotations('c', 'n', 'deployments', 'd', ['foo'])
      const sent = JSON.parse(mockPatchResource.mock.calls.at(-1)![0].patch)
      expect(sent.metadata.annotations.foo).toBeNull() // RFC-7386 delete
    })
  })
})
