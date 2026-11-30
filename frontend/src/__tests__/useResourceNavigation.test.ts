/**
 * useResourceNavigation.test.ts - Unit tests for navigation composable.
 *
 * Tests navigateTo() with mocked useRoute/useRouter.
 * Verifies correct Kind->resourceType mapping, namespace handling, cluster param.
 */
import { describe, test, expect, vi } from 'vitest'

// Mock vue-router before importing the composable
const mockPush = vi.fn()
const mockReplace = vi.fn()
vi.mock('vue-router', () => ({
  useRoute: () => ({
    params: { cluster: 'test-cluster' },
  }),
  useRouter: () => ({
    push: mockPush,
    replace: mockReplace,
  }),
}))

import { useResourceNavigation } from '@/composables/useResourceNavigation'

describe('useResourceNavigation', () => {
  test('navigateTo with namespaced resource', () => {
    const { navigateTo } = useResourceNavigation()
    navigateTo({ kind: 'ConfigMap', name: 'my-cm', namespace: 'default' })

    expect(mockPush).toHaveBeenCalledWith({
      name: 'resource-detail',
      params: {
        cluster: 'test-cluster',
        resourceType: 'configmaps',
        name: 'my-cm',
      },
      query: { ns: 'default' },
    })
  })

  test('navigateTo with cluster-scoped resource (no namespace)', () => {
    mockPush.mockClear()
    const { navigateTo } = useResourceNavigation()
    navigateTo({ kind: 'Node', name: 'worker-1' })

    expect(mockPush).toHaveBeenCalledWith({
      name: 'resource-detail',
      params: {
        cluster: 'test-cluster',
        resourceType: 'nodes',
        name: 'worker-1',
      },
      query: undefined,
    })
  })

  test('navigateTo maps PersistentVolumeClaim to correct resourceType', () => {
    mockPush.mockClear()
    const { navigateTo } = useResourceNavigation()
    navigateTo({ kind: 'PersistentVolumeClaim', name: 'pvc-1', namespace: 'ns' })

    expect(mockPush).toHaveBeenCalledWith(
      expect.objectContaining({
        params: expect.objectContaining({
          resourceType: 'persistentvolumeclaims',
        }),
        query: { ns: 'ns' },
      }),
    )
  })

  test('navigateTo reads cluster from route params', () => {
    mockPush.mockClear()
    const { navigateTo } = useResourceNavigation()
    navigateTo({ kind: 'Pod', name: 'test-pod', namespace: 'default' })

    expect(mockPush).toHaveBeenCalledWith(
      expect.objectContaining({
        params: expect.objectContaining({
          cluster: 'test-cluster',
        }),
      }),
    )
  })

  describe('navigateToByKindKey', () => {
    test('routes core resource with kindKey (pods)', () => {
      mockPush.mockClear()
      const { navigateToByKindKey } = useResourceNavigation()
      navigateToByKindKey('pods', 'nginx', { namespace: 'default' })

      expect(mockPush).toHaveBeenCalledWith({
        name: 'resource-detail',
        params: {
          cluster: 'test-cluster',
          resourceType: 'pods',
          name: 'nginx',
        },
        query: { ns: 'default' },
      })
    })

    test('routes CRD with dotted kindKey (cert-manager.io.certificates) — CRD-correct', () => {
      mockPush.mockClear()
      const { navigateToByKindKey } = useResourceNavigation()
      navigateToByKindKey(
        'cert-manager.io.certificates',
        'my-cert',
        { namespace: 'default' },
      )

      expect(mockPush).toHaveBeenCalledWith(
        expect.objectContaining({
          params: expect.objectContaining({
            // CRITICAL: resourceType MUST be the dotted kindKey, NOT 'certificates'
            // (which is what kindToResourceType('Certificate') would produce).
            resourceType: 'cert-manager.io.certificates',
            name: 'my-cert',
          }),
          query: { ns: 'default' },
        }),
      )
    })

    test('omits query when no namespace provided (cluster-scoped)', () => {
      mockPush.mockClear()
      const { navigateToByKindKey } = useResourceNavigation()
      navigateToByKindKey('nodes', 'worker-1')

      expect(mockPush).toHaveBeenCalledWith({
        name: 'resource-detail',
        params: {
          cluster: 'test-cluster',
          resourceType: 'nodes',
          name: 'worker-1',
        },
        query: undefined,
      })
    })

    test('uses opts.cluster override when provided', () => {
      mockPush.mockClear()
      const { navigateToByKindKey } = useResourceNavigation()
      navigateToByKindKey('pods', 'nginx', { namespace: 'default', cluster: 'prod' })

      expect(mockPush).toHaveBeenCalledWith(
        expect.objectContaining({
          params: expect.objectContaining({ cluster: 'prod' }),
        }),
      )
    })

    test('uses router.push (not replace) — history stack preservation', () => {
      // Verifies the contract that supports Esc → router.back() behavior.
      // Genuinely guards against a refactor that ADDS router.replace: asserts
      // both that push was called AND that replace was NOT.
      mockPush.mockClear()
      mockReplace.mockClear()
      const { navigateToByKindKey } = useResourceNavigation()
      navigateToByKindKey('services', 'my-svc', { namespace: 'default' })

      expect(mockPush).toHaveBeenCalledTimes(1)
      expect(mockReplace).not.toHaveBeenCalled()
    })
  })
})
