/**
 * useRouteContext tests - Composable tests with mocked vue-router
 *
 * Tests cover:
 * - Cluster ID extraction and URI decoding (ARN cluster names)
 * - Namespace from query params
 * - Resource type from meta vs params
 * - Detail view detection
 * - Resource name extraction
 * - Label and icon from route meta
 * - Encode/decode roundtrip safety
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { useRouteContext } from '../useRouteContext'

// Mock vue-router
const mockRoute = {
  params: {} as Record<string, string>,
  query: {} as Record<string, string>,
  meta: {} as Record<string, unknown>,
}

vi.mock('vue-router', () => ({
  useRoute: () => mockRoute,
}))

describe('useRouteContext', () => {
  beforeEach(() => {
    // Reset mock route before each test
    mockRoute.params = {}
    mockRoute.query = {}
    mockRoute.meta = {}
  })

  describe('clusterId', () => {
    test('returns undefined when no cluster param', () => {
      const { clusterId } = useRouteContext()
      expect(clusterId.value).toBeUndefined()
    })

    test('returns cluster from params', () => {
      mockRoute.params = { cluster: 'my-cluster' }
      const { clusterId } = useRouteContext()
      expect(clusterId.value).toBe('my-cluster')
    })

    test('returns undefined for empty cluster param', () => {
      mockRoute.params = { cluster: '' }
      const { clusterId } = useRouteContext()
      expect(clusterId.value).toBeUndefined()
    })

    test('decodes URI-encoded cluster param (ARN with slashes and colons)', () => {
      mockRoute.params = { cluster: 'arn%3Aaws%3Aeks%3Aeu-west-1%3A123456789%3Acluster%2Fmy-app' }
      const { clusterId } = useRouteContext()
      expect(clusterId.value).toBe('arn:aws:eks:eu-west-1:123456789:cluster/my-app')
    })

    test('passes through normal cluster names unchanged', () => {
      mockRoute.params = { cluster: 'my-simple-cluster' }
      const { clusterId } = useRouteContext()
      expect(clusterId.value).toBe('my-simple-cluster')
    })

    test('decodes %25 back to percent sign (double-encoding scenario)', () => {
      // If a cluster name containing a literal % was encoded, it becomes %25 in the URL.
      // decodeURIComponent correctly restores it to %.
      mockRoute.params = { cluster: 'cluster%2520name' }
      const { clusterId } = useRouteContext()
      // %25 decodes to %, then %20 remains as literal text (single-pass decode)
      expect(clusterId.value).toBe('cluster%20name')
    })

    test('decodes spaces encoded as %20', () => {
      mockRoute.params = { cluster: 'my%20cluster' }
      const { clusterId } = useRouteContext()
      expect(clusterId.value).toBe('my cluster')
    })

    test('preserves dots and hyphens (not encoded)', () => {
      mockRoute.params = { cluster: 'my.cluster-name.example.com' }
      const { clusterId } = useRouteContext()
      expect(clusterId.value).toBe('my.cluster-name.example.com')
    })
  })

  describe('namespace', () => {
    test('returns null when no ns query (All namespaces mode)', () => {
      const { namespace } = useRouteContext()
      expect(namespace.value).toBeNull()
    })

    test('returns namespace from query', () => {
      mockRoute.query = { ns: 'kube-system' }
      const { namespace } = useRouteContext()
      expect(namespace.value).toBe('kube-system')
    })

    test('returns null for empty ns query', () => {
      mockRoute.query = { ns: '' }
      const { namespace } = useRouteContext()
      expect(namespace.value).toBeNull()
    })
  })

  describe('resourceType', () => {
    test('returns undefined when no resourceType', () => {
      const { resourceType } = useRouteContext()
      expect(resourceType.value).toBeUndefined()
    })

    test('returns resourceType from meta (explicit routes)', () => {
      mockRoute.meta = { resourceType: 'pods' }
      const { resourceType } = useRouteContext()
      expect(resourceType.value).toBe('pods')
    })

    test('returns resourceType from params (catch-all routes)', () => {
      mockRoute.params = { resourceType: 'deployments' }
      const { resourceType } = useRouteContext()
      expect(resourceType.value).toBe('deployments')
    })

    test('prefers meta over params', () => {
      mockRoute.meta = { resourceType: 'from-meta' }
      mockRoute.params = { resourceType: 'from-params' }
      const { resourceType } = useRouteContext()
      expect(resourceType.value).toBe('from-meta')
    })

    test('returns undefined for empty resourceType param', () => {
      mockRoute.params = { resourceType: '' }
      const { resourceType } = useRouteContext()
      expect(resourceType.value).toBeUndefined()
    })
  })

  describe('isDetailView', () => {
    test('returns false by default', () => {
      const { isDetailView } = useRouteContext()
      expect(isDetailView.value).toBe(false)
    })

    test('returns true when meta.isDetail is true', () => {
      mockRoute.meta = { isDetail: true }
      const { isDetailView } = useRouteContext()
      expect(isDetailView.value).toBe(true)
    })
  })

  describe('resourceName', () => {
    test('returns undefined when no name param', () => {
      const { resourceName } = useRouteContext()
      expect(resourceName.value).toBeUndefined()
    })

    test('returns name from params', () => {
      mockRoute.params = { name: 'nginx-deployment' }
      const { resourceName } = useRouteContext()
      expect(resourceName.value).toBe('nginx-deployment')
    })

    test('returns undefined for empty name param', () => {
      mockRoute.params = { name: '' }
      const { resourceName } = useRouteContext()
      expect(resourceName.value).toBeUndefined()
    })
  })

  describe('label and icon', () => {
    test('returns label from route meta', () => {
      mockRoute.meta = { label: 'Pods' }
      const { label } = useRouteContext()
      expect(label.value).toBe('Pods')
    })

    test('returns undefined when label is not a string', () => {
      mockRoute.meta = { label: 42 }
      const { label } = useRouteContext()
      expect(label.value).toBeUndefined()
    })

    test('returns icon from route meta', () => {
      mockRoute.meta = { icon: 'box' }
      const { icon } = useRouteContext()
      expect(icon.value).toBe('box')
    })

    test('returns undefined when icon is not a string', () => {
      mockRoute.meta = { icon: true }
      const { icon } = useRouteContext()
      expect(icon.value).toBeUndefined()
    })

    test('returns undefined for label when meta is empty', () => {
      const { label } = useRouteContext()
      expect(label.value).toBeUndefined()
    })

    test('returns undefined for icon when meta is empty', () => {
      const { icon } = useRouteContext()
      expect(icon.value).toBeUndefined()
    })
  })

  describe('full route context', () => {
    test('extracts all values from a detail view route', () => {
      mockRoute.params = {
        cluster: 'prod-cluster',
        name: 'my-pod',
      }
      mockRoute.query = { ns: 'default' }
      mockRoute.meta = {
        resourceType: 'pods',
        isDetail: true,
        label: 'Pods',
        icon: 'box',
      }

      const ctx = useRouteContext()

      expect(ctx.clusterId.value).toBe('prod-cluster')
      expect(ctx.namespace.value).toBe('default')
      expect(ctx.resourceType.value).toBe('pods')
      expect(ctx.isDetailView.value).toBe(true)
      expect(ctx.resourceName.value).toBe('my-pod')
      expect(ctx.label.value).toBe('Pods')
      expect(ctx.icon.value).toBe('box')
    })

    test('extracts all values from an ARN cluster detail view route', () => {
      mockRoute.params = {
        cluster: 'arn%3Aaws%3Aeks%3Aeu-west-1%3A123456789%3Acluster%2Fmy-app',
        name: 'nginx-pod',
      }
      mockRoute.query = { ns: 'production' }
      mockRoute.meta = {
        resourceType: 'pods',
        isDetail: true,
        label: 'Pods',
        icon: 'box',
      }

      const ctx = useRouteContext()

      expect(ctx.clusterId.value).toBe('arn:aws:eks:eu-west-1:123456789:cluster/my-app')
      expect(ctx.namespace.value).toBe('production')
      expect(ctx.resourceType.value).toBe('pods')
      expect(ctx.isDetailView.value).toBe(true)
      expect(ctx.resourceName.value).toBe('nginx-pod')
    })
  })

  describe('encode/decode roundtrip', () => {
    test('decoding an encoded normal name is identity', () => {
      const original = 'my-cluster'
      mockRoute.params = { cluster: encodeURIComponent(original) }
      const { clusterId } = useRouteContext()
      expect(clusterId.value).toBe(original)
    })

    test('decoding an encoded ARN is identity', () => {
      const original = 'arn:aws:eks:eu-west-1:123456789:cluster/my-app'
      mockRoute.params = { cluster: encodeURIComponent(original) }
      const { clusterId } = useRouteContext()
      expect(clusterId.value).toBe(original)
    })

    test('decoding an encoded name with percent sign is identity', () => {
      const original = 'cluster%name'
      mockRoute.params = { cluster: encodeURIComponent(original) }
      const { clusterId } = useRouteContext()
      expect(clusterId.value).toBe(original)
    })
  })
})
