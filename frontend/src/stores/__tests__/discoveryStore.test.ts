/**
 * Tests for discoveryStore pure functions
 *
 * Only testing exported pure functions (buildResourceKey, parseResourceKey),
 * not the Pinia store itself which requires ScoutClient mocking.
 */
import { describe, test, expect } from 'vitest'
import { buildResourceKey, parseResourceKey } from '../discoveryStore'

// =============================================================================
// buildResourceKey()
// =============================================================================

describe('buildResourceKey', () => {
  test('returns just name for core API (empty group)', () => {
    expect(buildResourceKey('', 'pods')).toBe('pods')
    expect(buildResourceKey('', 'services')).toBe('services')
    expect(buildResourceKey('', 'configmaps')).toBe('configmaps')
  })

  test('returns group.name for non-core API', () => {
    expect(buildResourceKey('apps', 'deployments')).toBe('apps.deployments')
    expect(buildResourceKey('batch', 'jobs')).toBe('batch.jobs')
    expect(buildResourceKey('batch', 'cronjobs')).toBe('batch.cronjobs')
  })

  test('handles nested API groups', () => {
    expect(buildResourceKey('cert-manager.io', 'certificates'))
      .toBe('cert-manager.io.certificates')
    expect(buildResourceKey('networking.k8s.io', 'ingresses'))
      .toBe('networking.k8s.io.ingresses')
    expect(buildResourceKey('rbac.authorization.k8s.io', 'clusterroles'))
      .toBe('rbac.authorization.k8s.io.clusterroles')
  })
})

// =============================================================================
// parseResourceKey()
// =============================================================================

describe('parseResourceKey', () => {
  test('parses core API key (no dot)', () => {
    expect(parseResourceKey('pods')).toEqual({ group: '', name: 'pods' })
    expect(parseResourceKey('services')).toEqual({ group: '', name: 'services' })
    expect(parseResourceKey('configmaps')).toEqual({ group: '', name: 'configmaps' })
  })

  test('parses simple non-core API key', () => {
    expect(parseResourceKey('apps.deployments'))
      .toEqual({ group: 'apps', name: 'deployments' })
    expect(parseResourceKey('batch.jobs'))
      .toEqual({ group: 'batch', name: 'jobs' })
  })

  test('parses nested API group (uses lastIndexOf)', () => {
    expect(parseResourceKey('cert-manager.io.certificates'))
      .toEqual({ group: 'cert-manager.io', name: 'certificates' })
    expect(parseResourceKey('networking.k8s.io.ingresses'))
      .toEqual({ group: 'networking.k8s.io', name: 'ingresses' })
    expect(parseResourceKey('rbac.authorization.k8s.io.clusterroles'))
      .toEqual({ group: 'rbac.authorization.k8s.io', name: 'clusterroles' })
  })

  test('handles deeply nested groups', () => {
    expect(parseResourceKey('a.b.c.d.resource'))
      .toEqual({ group: 'a.b.c.d', name: 'resource' })
  })
})

// =============================================================================
// Round-trip invariant
// =============================================================================

describe('round-trip', () => {
  test('buildResourceKey → parseResourceKey → buildResourceKey', () => {
    const testCases = [
      { group: '', name: 'pods' },
      { group: 'apps', name: 'deployments' },
      { group: 'cert-manager.io', name: 'certificates' },
      { group: 'rbac.authorization.k8s.io', name: 'clusterroles' },
    ]

    for (const { group, name } of testCases) {
      const key = buildResourceKey(group, name)
      const parsed = parseResourceKey(key)
      expect(parsed).toEqual({ group, name })
      expect(buildResourceKey(parsed.group, parsed.name)).toBe(key)
    }
  })
})
