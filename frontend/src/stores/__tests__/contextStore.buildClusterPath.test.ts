/**
 * contextStore.buildClusterPath tests
 *
 * Tests the buildClusterPath helper function that constructs
 * navigation paths for cluster switching. Tests encoding of
 * special characters (ARN cluster names) and normal names.
 */

import { describe, test, expect, vi } from 'vitest'
import { buildClusterPath } from '../contextStore'

// Mock scoutClient to prevent real client instantiation
vi.mock('@/services/scoutClient', () => ({
  createScoutClient: () => ({
    watchResources: vi.fn(() => vi.fn()),
  }),
  isWailsMode: false,
}))

// Mock clusterCache to prevent complex store dependencies
vi.mock('@/stores/clusterCache', () => ({
  useClusterCacheStore: () => ({
    setActiveCluster: vi.fn(),
    getSlotIfExists: vi.fn(() => null),
    getResourceSlot: vi.fn(() => ({})),
    setSlotSubscription: vi.fn(),
    cancelBulkSync: vi.fn(),
    activeClusterId: null,
    cacheVersion: 0,
  }),
}))

// Mock resourceEventHandlers
vi.mock('@/config/resourceEventHandlers', () => ({
  handleGenericCellsEvent: vi.fn(),
}))

describe('buildClusterPath', () => {
  test('builds path with normal cluster name', () => {
    const result = buildClusterPath('my-cluster', 'pods')
    expect(result).toBe('/c/my-cluster/pods')
  })

  test('uses default resource type when not provided', () => {
    const result = buildClusterPath('my-cluster')
    expect(result).toBe('/c/my-cluster/reports/cluster-dashboard')
  })

  test('encodes special characters in cluster name (ARN format)', () => {
    const result = buildClusterPath('arn:aws:eks:eu-west-1:123456789:cluster/my-app', 'pods')
    expect(result).toBe('/c/arn%3Aaws%3Aeks%3Aeu-west-1%3A123456789%3Acluster%2Fmy-app/pods')
  })

  test('leaves normal names unchanged (no special chars to encode)', () => {
    const result = buildClusterPath('simple-cluster-name', 'deployments')
    expect(result).toBe('/c/simple-cluster-name/deployments')
  })

  test('encodes percent sign in cluster name (prevents double-encoding)', () => {
    // A raw % in the cluster name becomes %25 after encoding
    const result = buildClusterPath('cluster%name', 'pods')
    expect(result).toBe('/c/cluster%25name/pods')
  })

  test('preserves dots and hyphens in cluster name (not encoded by encodeURIComponent)', () => {
    const result = buildClusterPath('my.cluster-name.example.com', 'pods')
    expect(result).toBe('/c/my.cluster-name.example.com/pods')
  })

  test('encodes spaces in cluster name', () => {
    const result = buildClusterPath('my cluster', 'pods')
    expect(result).toBe('/c/my%20cluster/pods')
  })

  test('uses default resource type when empty string is provided', () => {
    const result = buildClusterPath('my-cluster', '')
    expect(result).toBe('/c/my-cluster/reports/cluster-dashboard')
  })
})
