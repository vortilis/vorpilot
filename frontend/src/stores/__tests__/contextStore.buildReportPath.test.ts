/**
 * contextStore.buildReportPath tests
 *
 * Tests the buildReportPath helper function that constructs
 * navigation paths for report pages. Tests with explicit clusterId,
 * fallback to contextStore.cluster, null cluster handling, and the current
 * namespace a namespaced report opens at.
 */

import { describe, test, expect, beforeEach, vi } from 'vitest'
import { buildReportPath } from '../contextStore'
import { useContextStore } from '../contextStore'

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

// Stub the cluster-subscription gate (allow-all) so contextStore doesn't pull in
// the real clustersStore (and its scout client) via the gate.
vi.mock('@/composables/useClusterSubscriptionGate', async () => {
  const { ref } = await import('vue')
  return {
    useClusterSubscriptionGate: () => ({ status: ref(undefined), canSubscribe: ref(true) }),
  }
})

describe('buildReportPath', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  test('builds path with explicit clusterId', () => {
    const result = buildReportPath('cluster-dashboard', 'my-cluster')
    expect(result).toBe('/c/my-cluster/reports/cluster-dashboard')
  })

  test('builds path with different report paths', () => {
    expect(buildReportPath('namespace-overview', 'c1')).toBe('/c/c1/reports/namespace-overview')
    expect(buildReportPath('workload-status', 'c1')).toBe('/c/c1/reports/workload-status')
  })

  test('falls back to contextStore.cluster when no clusterId provided', () => {
    const contextStore = useContextStore()
    // Directly set cluster ref (bypass setCluster to avoid subscription side effects)
    contextStore.cluster = 'fallback-cluster'

    const result = buildReportPath('cluster-dashboard')
    expect(result).toBe('/c/fallback-cluster/reports/cluster-dashboard')
  })

  test('returns null when no clusterId and contextStore.cluster is null', () => {
    const result = buildReportPath('cluster-dashboard')
    expect(result).toBeNull()
  })

  test('returns null when clusterId is null and contextStore.cluster is null', () => {
    const result = buildReportPath('cluster-dashboard', null)
    expect(result).toBeNull()
  })

  test('uses explicit clusterId even when contextStore has a cluster', () => {
    const contextStore = useContextStore()
    contextStore.cluster = 'store-cluster'

    const result = buildReportPath('cluster-dashboard', 'explicit-cluster')
    expect(result).toBe('/c/explicit-cluster/reports/cluster-dashboard')
  })

  test('encodes ARN cluster name with special characters', () => {
    const result = buildReportPath('cluster-dashboard', 'arn:aws:eks:eu-west-1:123456789:cluster/my-app')
    expect(result).toBe('/c/arn%3Aaws%3Aeks%3Aeu-west-1%3A123456789%3Acluster%2Fmy-app/reports/cluster-dashboard')
  })

  test('encodes percent sign in cluster name', () => {
    const result = buildReportPath('cluster-dashboard', 'cluster%name')
    expect(result).toBe('/c/cluster%25name/reports/cluster-dashboard')
  })

  test('opens a namespaced report at the current namespace, the others at none', () => {
    const contextStore = useContextStore()
    contextStore.namespace = 'team a'
    expect(buildReportPath('helm-releases', 'c1')).toBe('/c/c1/reports/helm-releases?ns=team%20a')
    expect(buildReportPath('cluster-dashboard', 'c1')).toBe('/c/c1/reports/cluster-dashboard')
    contextStore.namespace = null
    expect(buildReportPath('helm-releases', 'c1')).toBe('/c/c1/reports/helm-releases')
  })

  test('encodes fallback contextStore.cluster with ARN', () => {
    const contextStore = useContextStore()
    contextStore.cluster = 'arn:aws:eks:us-east-1:999:cluster/prod'

    const result = buildReportPath('cluster-dashboard')
    expect(result).toBe('/c/arn%3Aaws%3Aeks%3Aus-east-1%3A999%3Acluster%2Fprod/reports/cluster-dashboard')
  })
})
