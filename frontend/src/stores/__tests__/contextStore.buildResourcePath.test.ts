/**
 * contextStore.buildResourcePath tests
 *
 * Tests the buildResourcePath helper function that constructs
 * navigation paths for resource actions (logs, yaml, exec, describe, etc).
 * Tests encoding of clusterId and name, suffix, namespace, and extraQuery.
 */

import { describe, test, expect } from 'vitest'
import { buildResourcePath } from '../contextStore'

describe('buildResourcePath', () => {
  test('builds basic path with clusterId and name encoded', () => {
    const result = buildResourcePath({
      clusterId: 'my-cluster',
      resourceType: 'pods',
      name: 'nginx',
    })
    expect(result).toBe('/c/my-cluster/pods/nginx')
  })

  test('encodes clusterId and name with special characters', () => {
    const result = buildResourcePath({
      clusterId: 'arn:aws:eks:eu-west-1:123456789:cluster/my-app',
      resourceType: 'pods',
      name: 'my pod/special',
    })
    expect(result).toBe(
      '/c/arn%3Aaws%3Aeks%3Aeu-west-1%3A123456789%3Acluster%2Fmy-app/pods/my%20pod%2Fspecial',
    )
  })

  test('appends suffix for sub-views (logs, yaml, exec)', () => {
    const result = buildResourcePath({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'nginx',
      suffix: 'logs',
    })
    expect(result).toBe('/c/cluster-1/pods/nginx/logs')
  })

  test('appends namespace as query param', () => {
    const result = buildResourcePath({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'nginx',
      namespace: 'default',
    })
    expect(result).toBe('/c/cluster-1/pods/nginx?ns=default')
  })

  test('combines suffix, namespace, and extraQuery', () => {
    const result = buildResourcePath({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'nginx',
      namespace: 'default',
      suffix: 'yaml',
      extraQuery: 'mode=edit',
    })
    expect(result).toBe('/c/cluster-1/pods/nginx/yaml?ns=default&mode=edit')
  })

  test('full ARN scenario with suffix and namespace', () => {
    const result = buildResourcePath({
      clusterId: 'arn:aws:eks:eu-west-1:123456789:cluster/my-app',
      resourceType: 'deployments',
      name: 'my-deploy',
      namespace: 'production',
      suffix: 'logs',
    })
    expect(result).toBe(
      '/c/arn%3Aaws%3Aeks%3Aeu-west-1%3A123456789%3Acluster%2Fmy-app/deployments/my-deploy/logs?ns=production',
    )
  })

  test('omits namespace when null', () => {
    const result = buildResourcePath({
      clusterId: 'cluster-1',
      resourceType: 'nodes',
      name: 'node-1',
      namespace: null,
    })
    expect(result).toBe('/c/cluster-1/nodes/node-1')
  })

  test('handles extraQuery without namespace', () => {
    const result = buildResourcePath({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'nginx',
      extraQuery: 'container=sidecar',
    })
    expect(result).toBe('/c/cluster-1/pods/nginx?container=sidecar')
  })

  test('encodes namespace with special characters', () => {
    const result = buildResourcePath({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'nginx',
      namespace: 'team/frontend',
    })
    expect(result).toBe('/c/cluster-1/pods/nginx?ns=team%2Ffrontend')
  })

  test('omits namespace when empty string', () => {
    const result = buildResourcePath({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'nginx',
      namespace: '',
    })
    expect(result).toBe('/c/cluster-1/pods/nginx')
  })

  test('omits namespace when undefined', () => {
    const result = buildResourcePath({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'nginx',
      namespace: undefined,
    })
    expect(result).toBe('/c/cluster-1/pods/nginx')
  })

  test('handles suffix without namespace or extraQuery', () => {
    const result = buildResourcePath({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'nginx',
      suffix: 'describe',
    })
    expect(result).toBe('/c/cluster-1/pods/nginx/describe')
  })

  test('encodes percent sign in clusterId (prevents double-encoding on subsequent passes)', () => {
    // If someone passes a raw cluster name with a literal % character,
    // encodeURIComponent correctly encodes it as %25
    const result = buildResourcePath({
      clusterId: 'cluster%name',
      resourceType: 'pods',
      name: 'nginx',
    })
    expect(result).toBe('/c/cluster%25name/pods/nginx')
  })
})
