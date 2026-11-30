/**
 * Tests for resourceKey.ts - Cache key utilities
 *
 * Pure functions for building and parsing canonical cache keys.
 * Format: "{group}/{version}/{resource}/{scope}"
 */
import { describe, test, expect } from 'vitest'
import {
  buildSlotKey,
  buildSlotKeyFromGVR,
  parseSlotKey,
  isClusterScoped,
  isAllNamespaces,
  extractNamespace,
  extractResourceType,
  withNamespace,
  CORE_GROUP,
  CLUSTER_SCOPE,
  NS_PREFIX,
  ALL_NAMESPACES,
} from '../resourceKey'
import type { SlotKeyParts } from '../resourceKey'

// =============================================================================
// buildSlotKey()
// =============================================================================

describe('buildSlotKey', () => {
  test('builds key for core API with specific namespace', () => {
    const parts: SlotKeyParts = {
      group: '',
      version: 'v1',
      resource: 'pods',
      scope: { type: 'namespace', namespace: 'default' },
    }
    expect(buildSlotKey(parts)).toBe('core/v1/pods/ns:default')
  })

  test('builds key for non-core API with specific namespace', () => {
    const parts: SlotKeyParts = {
      group: 'apps',
      version: 'v1',
      resource: 'deployments',
      scope: { type: 'namespace', namespace: 'kube-system' },
    }
    expect(buildSlotKey(parts)).toBe('apps/v1/deployments/ns:kube-system')
  })

  test('builds key for all namespaces scope', () => {
    const parts: SlotKeyParts = {
      group: 'apps',
      version: 'v1',
      resource: 'deployments',
      scope: { type: 'allNamespaces' },
    }
    expect(buildSlotKey(parts)).toBe('apps/v1/deployments/ns:*')
  })

  test('builds key for cluster-scoped resource', () => {
    const parts: SlotKeyParts = {
      group: '',
      version: 'v1',
      resource: 'nodes',
      scope: { type: 'cluster' },
    }
    expect(buildSlotKey(parts)).toBe('core/v1/nodes/cluster')
  })

  test('builds key for nested API group', () => {
    const parts: SlotKeyParts = {
      group: 'rbac.authorization.k8s.io',
      version: 'v1',
      resource: 'clusterroles',
      scope: { type: 'cluster' },
    }
    expect(buildSlotKey(parts)).toBe('rbac.authorization.k8s.io/v1/clusterroles/cluster')
  })
})

// =============================================================================
// buildSlotKeyFromGVR()
// =============================================================================

describe('buildSlotKeyFromGVR', () => {
  test('builds key for namespaced resource with specific namespace', () => {
    const gvr = { group: '', version: 'v1', resource: 'pods' }
    expect(buildSlotKeyFromGVR(gvr, 'default', true)).toBe('core/v1/pods/ns:default')
  })

  test('builds key for namespaced resource with null namespace (all)', () => {
    const gvr = { group: 'apps', version: 'v1', resource: 'deployments' }
    expect(buildSlotKeyFromGVR(gvr, null, true)).toBe('apps/v1/deployments/ns:*')
  })

  test('builds key for cluster-scoped resource', () => {
    const gvr = { group: '', version: 'v1', resource: 'nodes' }
    expect(buildSlotKeyFromGVR(gvr, null, false)).toBe('core/v1/nodes/cluster')
  })

  test('ignores namespace for cluster-scoped resource', () => {
    const gvr = { group: '', version: 'v1', resource: 'namespaces' }
    // Even if namespace is passed, cluster-scoped wins
    expect(buildSlotKeyFromGVR(gvr, 'default', false)).toBe('core/v1/namespaces/cluster')
  })
})

// =============================================================================
// parseSlotKey()
// =============================================================================

describe('parseSlotKey', () => {
  test('parses core API key with specific namespace', () => {
    const result = parseSlotKey('core/v1/pods/ns:default')
    expect(result).toEqual({
      group: '',
      version: 'v1',
      resource: 'pods',
      scope: { type: 'namespace', namespace: 'default' },
    })
  })

  test('parses non-core API key', () => {
    const result = parseSlotKey('apps/v1/deployments/ns:kube-system')
    expect(result).toEqual({
      group: 'apps',
      version: 'v1',
      resource: 'deployments',
      scope: { type: 'namespace', namespace: 'kube-system' },
    })
  })

  test('parses all namespaces scope', () => {
    const result = parseSlotKey('apps/v1/deployments/ns:*')
    expect(result).toEqual({
      group: 'apps',
      version: 'v1',
      resource: 'deployments',
      scope: { type: 'allNamespaces' },
    })
  })

  test('parses cluster-scoped key', () => {
    const result = parseSlotKey('core/v1/nodes/cluster')
    expect(result).toEqual({
      group: '',
      version: 'v1',
      resource: 'nodes',
      scope: { type: 'cluster' },
    })
  })

  test('returns null for invalid key (wrong number of parts)', () => {
    expect(parseSlotKey('core/v1/pods')).toBeNull()
    expect(parseSlotKey('core/v1')).toBeNull()
    expect(parseSlotKey('pods')).toBeNull()
    expect(parseSlotKey('')).toBeNull()
  })

  test('returns null for invalid scope', () => {
    expect(parseSlotKey('core/v1/pods/invalid')).toBeNull()
    expect(parseSlotKey('core/v1/pods/ns:')).toBeNull()
  })

  test('returns null for empty parts', () => {
    expect(parseSlotKey('core//pods/ns:default')).toBeNull()
    expect(parseSlotKey('core/v1//ns:default')).toBeNull()
  })

  test('round-trips correctly', () => {
    const original: SlotKeyParts = {
      group: 'apps',
      version: 'v1',
      resource: 'deployments',
      scope: { type: 'namespace', namespace: 'production' },
    }
    const key = buildSlotKey(original)
    const parsed = parseSlotKey(key)
    expect(parsed).toEqual(original)
    expect(buildSlotKey(parsed!)).toBe(key)
  })
})

// =============================================================================
// isClusterScoped()
// =============================================================================

describe('isClusterScoped', () => {
  test('returns true for cluster-scoped key', () => {
    expect(isClusterScoped('core/v1/nodes/cluster')).toBe(true)
    expect(isClusterScoped('rbac.authorization.k8s.io/v1/clusterroles/cluster')).toBe(true)
  })

  test('returns false for namespace-scoped key', () => {
    expect(isClusterScoped('core/v1/pods/ns:default')).toBe(false)
    expect(isClusterScoped('apps/v1/deployments/ns:*')).toBe(false)
  })
})

// =============================================================================
// isAllNamespaces()
// =============================================================================

describe('isAllNamespaces', () => {
  test('returns true for all namespaces key', () => {
    expect(isAllNamespaces('core/v1/pods/ns:*')).toBe(true)
    expect(isAllNamespaces('apps/v1/deployments/ns:*')).toBe(true)
  })

  test('returns false for specific namespace', () => {
    expect(isAllNamespaces('core/v1/pods/ns:default')).toBe(false)
  })

  test('returns false for cluster-scoped', () => {
    expect(isAllNamespaces('core/v1/nodes/cluster')).toBe(false)
  })
})

// =============================================================================
// extractNamespace()
// =============================================================================

describe('extractNamespace', () => {
  test('extracts namespace from specific namespace key', () => {
    expect(extractNamespace('core/v1/pods/ns:default')).toBe('default')
    expect(extractNamespace('apps/v1/deployments/ns:kube-system')).toBe('kube-system')
  })

  test('returns null for all namespaces key', () => {
    expect(extractNamespace('core/v1/pods/ns:*')).toBeNull()
  })

  test('returns null for cluster-scoped key', () => {
    expect(extractNamespace('core/v1/nodes/cluster')).toBeNull()
  })

  test('returns null for invalid key', () => {
    expect(extractNamespace('invalid')).toBeNull()
    expect(extractNamespace('')).toBeNull()
  })
})

// =============================================================================
// extractResourceType()
// =============================================================================

describe('extractResourceType', () => {
  test('extracts resource type from key', () => {
    expect(extractResourceType('core/v1/pods/ns:default')).toBe('pods')
    expect(extractResourceType('apps/v1/deployments/ns:*')).toBe('deployments')
    expect(extractResourceType('core/v1/nodes/cluster')).toBe('nodes')
  })

  test('returns null for invalid key', () => {
    expect(extractResourceType('invalid')).toBeNull()
    expect(extractResourceType('')).toBeNull()
  })

  test('extracts resource type from embedded jobs key (CronJob sub-table)', () => {
    // Real format from buildEmbeddedSlotKey('jobs', 'default.my-cron')
    expect(extractResourceType('_embedded/batch/v1/jobs/default.my-cron')).toBe('jobs')
  })

  test('extracts resource type from embedded pods key (workload mode)', () => {
    // Real format from buildEmbeddedSlotKey('pods', 'default.my-deploy')
    expect(extractResourceType('_embedded/core/v1/pods/default.my-deploy')).toBe('pods')
  })

  test('extracts resource type from embedded pods key (node mode)', () => {
    // Real format from buildEmbeddedSlotKey('pods', '_node.my-node-001')
    expect(extractResourceType('_embedded/core/v1/pods/_node.my-node-001')).toBe('pods')
  })

  test('extracts resource type from embedded pods key (namespace mode)', () => {
    // Real format from buildEmbeddedSlotKey('pods', '_ns.kube-system')
    expect(extractResourceType('_embedded/core/v1/pods/_ns.kube-system')).toBe('pods')
  })

  test('returns null for malformed embedded key (too few segments after strip)', () => {
    expect(extractResourceType('_embedded/batch/v1')).toBeNull()
    expect(extractResourceType('_embedded/')).toBeNull()
    expect(extractResourceType('_embedded')).toBeNull()
  })

  test('returns null for malformed embedded key (too many segments)', () => {
    expect(extractResourceType('_embedded/batch/v1/jobs/scope/extra')).toBeNull()
  })

  test('does not treat non-embedded 5-segment keys as embedded', () => {
    // A key that happens to have 5 segments but no _embedded prefix
    expect(extractResourceType('some/extra/v1/pods/ns:default')).toBeNull()
  })

  test('returns null for embedded key with empty resource segment', () => {
    expect(extractResourceType('_embedded/batch/v1//default.my-cron')).toBeNull()
  })
})

// =============================================================================
// withNamespace()
// =============================================================================

describe('withNamespace', () => {
  test('changes to specific namespace', () => {
    const key = 'core/v1/pods/ns:default'
    expect(withNamespace(key, 'production')).toBe('core/v1/pods/ns:production')
  })

  test('changes to all namespaces', () => {
    const key = 'core/v1/pods/ns:default'
    expect(withNamespace(key, null)).toBe('core/v1/pods/ns:*')
  })

  test('changes from all namespaces to specific', () => {
    const key = 'apps/v1/deployments/ns:*'
    expect(withNamespace(key, 'staging')).toBe('apps/v1/deployments/ns:staging')
  })

  test('returns unchanged for cluster-scoped resource', () => {
    const key = 'core/v1/nodes/cluster'
    expect(withNamespace(key, 'default')).toBe(key)
    expect(withNamespace(key, null)).toBe(key)
  })

  test('returns null for invalid key', () => {
    expect(withNamespace('invalid', 'default')).toBeNull()
  })
})

// =============================================================================
// Constants
// =============================================================================

describe('constants', () => {
  test('exports correct values', () => {
    expect(CORE_GROUP).toBe('core')
    expect(CLUSTER_SCOPE).toBe('cluster')
    expect(NS_PREFIX).toBe('ns:')
    expect(ALL_NAMESPACES).toBe('*')
  })
})
