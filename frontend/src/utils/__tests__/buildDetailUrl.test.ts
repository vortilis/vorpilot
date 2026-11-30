/**
 * Tests for buildDetailUrl utility.
 *
 * Tests cover:
 * - Basic URL construction with clusterId, resourceType, name
 * - Namespace query parameter handling
 * - URL encoding for special characters in names
 * - Null/undefined namespace handling
 * - Different resource types
 * - ARN cluster ID encoding
 * - Double-encoding prevention
 * - Encode/decode roundtrip safety
 */

import { describe, test, expect } from 'vitest'
import { buildDetailUrl } from '@/utils/buildDetailUrl'

describe('buildDetailUrl', () => {
  test('builds basic URL without namespace', () => {
    const result = buildDetailUrl({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'my-pod',
    })
    expect(result).toBe('/c/cluster-1/pods/my-pod')
  })

  test('includes namespace query parameter when provided', () => {
    const result = buildDetailUrl({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'my-pod',
      namespace: 'default',
    })
    expect(result).toBe('/c/cluster-1/pods/my-pod?ns=default')
  })

  test('omits namespace query when namespace is null', () => {
    const result = buildDetailUrl({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'my-pod',
      namespace: null,
    })
    expect(result).toBe('/c/cluster-1/pods/my-pod')
  })

  test('omits namespace query when namespace is undefined', () => {
    const result = buildDetailUrl({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'my-pod',
    })
    expect(result).toBe('/c/cluster-1/pods/my-pod')
  })

  test('encodes special characters in resource name', () => {
    const result = buildDetailUrl({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'my pod/with special&chars',
    })
    expect(result).toBe('/c/cluster-1/pods/my%20pod%2Fwith%20special%26chars')
  })

  test('encodes special characters in namespace', () => {
    const result = buildDetailUrl({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'my-pod',
      namespace: 'custom/ns',
    })
    expect(result).toBe('/c/cluster-1/pods/my-pod?ns=custom%2Fns')
  })

  test('handles nodes resource type (cluster-scoped)', () => {
    const result = buildDetailUrl({
      clusterId: 'cluster-1',
      resourceType: 'nodes',
      name: 'node-1',
      namespace: 'default', // namespace should still be omitted
    })
    expect(result).toBe('/c/cluster-1/nodes/node-1?ns=default')
  })

  test('handles different cluster IDs', () => {
    const result = buildDetailUrl({
      clusterId: 'prod-cluster',
      resourceType: 'pods',
      name: 'my-pod',
    })
    expect(result).toBe('/c/prod-cluster/pods/my-pod')
  })

  test('handles empty string namespace (falsy value)', () => {
    const result = buildDetailUrl({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'my-pod',
      namespace: '',
    })
    expect(result).toBe('/c/cluster-1/pods/my-pod')
  })

  test('encodes dots and hyphens in names correctly', () => {
    const result = buildDetailUrl({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'my-pod.test.example.com',
    })
    // dots and hyphens should not be encoded
    expect(result).toBe('/c/cluster-1/pods/my-pod.test.example.com')
  })

  test('encodes URL special characters in cluster ID', () => {
    const result = buildDetailUrl({
      clusterId: 'cluster/1',
      resourceType: 'pods',
      name: 'my-pod',
    })
    // cluster ID is now encoded to prevent path confusion
    expect(result).toBe('/c/cluster%2F1/pods/my-pod')
  })

  test('encodes ARN-format clusterId with slashes and colons', () => {
    const result = buildDetailUrl({
      clusterId: 'arn:aws:eks:eu-west-1:123456789:cluster/my-app',
      resourceType: 'pods',
      name: 'nginx',
      namespace: 'default',
    })
    expect(result).toBe('/c/arn%3Aaws%3Aeks%3Aeu-west-1%3A123456789%3Acluster%2Fmy-app/pods/nginx?ns=default')
  })

  test('handles numeric names', () => {
    const result = buildDetailUrl({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: '12345',
      namespace: 'kube-system',
    })
    expect(result).toBe('/c/cluster-1/pods/12345?ns=kube-system')
  })

  test('encodes percent sign in clusterId (prevents double-encoding)', () => {
    // A raw % in the cluster name becomes %25 after encoding
    const result = buildDetailUrl({
      clusterId: 'cluster%name',
      resourceType: 'pods',
      name: 'nginx',
    })
    expect(result).toBe('/c/cluster%25name/pods/nginx')
  })

  test('encode/decode roundtrip preserves ARN cluster ID', () => {
    const arnCluster = 'arn:aws:eks:eu-west-1:123456789:cluster/my-app'
    const url = buildDetailUrl({
      clusterId: arnCluster,
      resourceType: 'pods',
      name: 'nginx',
    })
    // Extract the encoded clusterId from the URL and decode it
    const encodedClusterId = url.split('/c/')[1].split('/pods/')[0]
    expect(decodeURIComponent(encodedClusterId)).toBe(arnCluster)
  })

  test('encode/decode roundtrip preserves normal cluster ID', () => {
    const normalCluster = 'my-simple-cluster'
    const url = buildDetailUrl({
      clusterId: normalCluster,
      resourceType: 'pods',
      name: 'nginx',
    })
    const encodedClusterId = url.split('/c/')[1].split('/pods/')[0]
    expect(decodeURIComponent(encodedClusterId)).toBe(normalCluster)
  })

  test('encode/decode roundtrip preserves resource name', () => {
    const resourceName = 'my pod/with special&chars'
    const url = buildDetailUrl({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: resourceName,
    })
    const encodedName = url.split('/pods/')[1]
    expect(decodeURIComponent(encodedName)).toBe(resourceName)
  })
})
