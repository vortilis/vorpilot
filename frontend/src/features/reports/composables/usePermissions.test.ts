/**
 * usePermissions.spec.ts - Unit tests for permission processing pure functions
 *
 * Tests verb classification, verb-set grouping, permission fingerprinting,
 * and namespace-by-fingerprint grouping logic used for the permissions report UI.
 */

import { describe, test, expect } from 'vitest'
import { classifyVerbs, groupByVerbSet, computePermissionFingerprint, groupNamespacesByFingerprint } from './usePermissions'
import type { PermissionSet } from '@/services/adapters/types'

function mockPermSet(
  rules: Array<{
    verbs: string[]
    resources: string[]
    apiGroups: string[]
    resourceNames?: string[]
  }>
): PermissionSet {
  return { resourceRules: rules.map(r => ({ ...r })), incomplete: false }
}

describe('classifyVerbs', () => {
  describe('full access', () => {
    test('returns "full" for wildcard', () => {
      expect(classifyVerbs(['*'])).toBe('full')
    })

    test('returns "full" for all 7 verbs', () => {
      expect(classifyVerbs(['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'])).toBe('full')
    })

    test('returns "full" regardless of verb order', () => {
      expect(classifyVerbs(['delete', 'create', 'get', 'patch', 'list', 'update', 'watch'])).toBe('full')
    })
  })

  describe('read only', () => {
    test('returns "readOnly" for get/list/watch', () => {
      expect(classifyVerbs(['get', 'list', 'watch'])).toBe('readOnly')
    })

    test('returns "readOnly" regardless of order', () => {
      expect(classifyVerbs(['watch', 'get', 'list'])).toBe('readOnly')
    })
  })

  describe('read + write (no delete)', () => {
    test('returns "readWrite" for read + create', () => {
      expect(classifyVerbs(['get', 'list', 'watch', 'create'])).toBe('readWrite')
    })

    test('returns "readWrite" for read + update', () => {
      expect(classifyVerbs(['get', 'list', 'watch', 'update'])).toBe('readWrite')
    })

    test('returns "readWrite" for read + patch', () => {
      expect(classifyVerbs(['get', 'list', 'watch', 'patch'])).toBe('readWrite')
    })

    test('returns "readWrite" for read + create/update/patch', () => {
      expect(classifyVerbs(['get', 'list', 'watch', 'create', 'update', 'patch'])).toBe('readWrite')
    })
  })

  describe('read + delete (no create/update)', () => {
    test('returns "readDelete" for read + delete', () => {
      expect(classifyVerbs(['get', 'list', 'watch', 'delete'])).toBe('readDelete')
    })
  })

  describe('write only (no read)', () => {
    test('returns "writeOnly" for create only', () => {
      expect(classifyVerbs(['create'])).toBe('writeOnly')
    })

    test('returns "writeOnly" for update only', () => {
      expect(classifyVerbs(['update'])).toBe('writeOnly')
    })

    test('returns "writeOnly" for patch only', () => {
      expect(classifyVerbs(['patch'])).toBe('writeOnly')
    })

    test('returns "writeOnly" for create + update + patch', () => {
      expect(classifyVerbs(['create', 'update', 'patch'])).toBe('writeOnly')
    })
  })

  describe('custom combinations', () => {
    test('returns "custom" for read + create + delete', () => {
      expect(classifyVerbs(['get', 'list', 'watch', 'create', 'delete'])).toBe('custom')
    })

    test('returns "custom" for read + update + delete', () => {
      expect(classifyVerbs(['get', 'list', 'watch', 'update', 'delete'])).toBe('custom')
    })

    test('returns "custom" for partial read (get only)', () => {
      expect(classifyVerbs(['get'])).toBe('custom')
    })

    test('returns "custom" for partial read (list only)', () => {
      expect(classifyVerbs(['list'])).toBe('custom')
    })

    test('returns "custom" for delete only', () => {
      expect(classifyVerbs(['delete'])).toBe('custom')
    })
  })

  describe('none', () => {
    test('returns "none" for empty array', () => {
      expect(classifyVerbs([])).toBe('none')
    })
  })

  describe('edge cases', () => {
    test('handles duplicate verbs', () => {
      expect(classifyVerbs(['get', 'get', 'list', 'watch'])).toBe('readOnly')
    })

    test('handles wildcard with other verbs', () => {
      expect(classifyVerbs(['*', 'get'])).toBe('full')
    })
  })
})

describe('groupByVerbSet', () => {
  test('groups resources with same verbs into one VerbSetGroup', () => {
    const ps = mockPermSet([
      { verbs: ['get', 'list', 'watch'], resources: ['pods', 'services'], apiGroups: [''] },
    ])
    const result = groupByVerbSet(ps)
    expect(result).toHaveLength(1)
    expect(result[0].verbGroup).toBe('readOnly')
    expect(result[0].resources).toHaveLength(2)
  })

  test('separates resources with different verbs even within same VerbGroup', () => {
    const ps = mockPermSet([
      { verbs: ['get', 'list', 'watch', 'create'], resources: ['pods'], apiGroups: [''] },
      { verbs: ['get', 'list', 'watch', 'patch'], resources: ['services'], apiGroups: [''] },
    ])
    const result = groupByVerbSet(ps)
    // Both are 'readWrite' but different exact verb sets → separate groups
    expect(result).toHaveLength(2)
    expect(result[0].verbGroup).toBe('readWrite')
    expect(result[1].verbGroup).toBe('readWrite')
  })

  test('sorts by VerbGroup priority (full first, custom last)', () => {
    const ps = mockPermSet([
      { verbs: ['get'], resources: ['secrets'], apiGroups: [''] },       // custom
      { verbs: ['get', 'list', 'watch'], resources: ['pods'], apiGroups: [''] }, // readOnly
      { verbs: ['*'], resources: ['nodes'], apiGroups: [''] },           // full
    ])
    const result = groupByVerbSet(ps)
    expect(result[0].verbGroup).toBe('full')
    expect(result[1].verbGroup).toBe('readOnly')
    expect(result[2].verbGroup).toBe('custom')
  })

  test('within same VerbGroup, sorts by resources.length desc', () => {
    const ps = mockPermSet([
      { verbs: ['get', 'list', 'watch'], resources: ['pods'], apiGroups: [''] },
      { verbs: ['get', 'list', 'watch', 'create'], resources: ['services'], apiGroups: [''] },
      { verbs: ['get', 'list', 'watch', 'patch'], resources: ['deployments', 'statefulsets', 'daemonsets'], apiGroups: ['apps'] },
    ])
    const result = groupByVerbSet(ps)
    // readWrite groups: patch has 3 resources, create has 1
    const readWriteGroups = result.filter(g => g.verbGroup === 'readWrite')
    expect(readWriteGroups).toHaveLength(2)
    expect(readWriteGroups[0].resources.length).toBeGreaterThanOrEqual(readWriteGroups[1].resources.length)
  })

  test('excludes rules with empty verb arrays', () => {
    const ps = mockPermSet([
      { verbs: [], resources: ['secrets'], apiGroups: [''] },
      { verbs: ['get', 'list', 'watch'], resources: ['pods'], apiGroups: [''] },
    ])
    const result = groupByVerbSet(ps)
    expect(result).toHaveLength(1)
    expect(result[0].verbGroup).toBe('readOnly')
  })

  test('handles wildcard * verb', () => {
    const ps = mockPermSet([
      { verbs: ['*'], resources: ['pods', 'deployments'], apiGroups: ['', 'apps'] },
    ])
    const result = groupByVerbSet(ps)
    expect(result).toHaveLength(1)
    expect(result[0].verbGroup).toBe('full')
    expect(result[0].verbs).toEqual(['*'])
    // 2 resources × 2 apiGroups = 4 GroupedResource entries
    expect(result[0].resources).toHaveLength(4)
  })

  test('single resource produces single group', () => {
    const ps = mockPermSet([
      { verbs: ['get', 'list', 'watch', 'delete'], resources: ['pods'], apiGroups: [''] },
    ])
    const result = groupByVerbSet(ps)
    expect(result).toHaveLength(1)
    expect(result[0].verbGroup).toBe('readDelete')
    expect(result[0].label).toBe('Read + Delete')
    expect(result[0].resources[0].resource).toBe('pods')
  })

  test('preserves resourceNames restrictions', () => {
    const ps = mockPermSet([
      { verbs: ['get', 'list', 'watch'], resources: ['secrets'], apiGroups: [''], resourceNames: ['my-secret', 'other-secret'] },
    ])
    const result = groupByVerbSet(ps)
    expect(result[0].resources[0].resourceNames).toEqual(['my-secret', 'other-secret'])
  })
})

describe('computePermissionFingerprint', () => {
  test('returns same fingerprint for identical rules in different order', () => {
    const ps1 = mockPermSet([
      { verbs: ['get', 'list'], resources: ['pods'], apiGroups: [''] },
      { verbs: ['*'], resources: ['secrets'], apiGroups: [''] },
    ])
    const ps2 = mockPermSet([
      { verbs: ['*'], resources: ['secrets'], apiGroups: [''] },
      { verbs: ['list', 'get'], resources: ['pods'], apiGroups: [''] },
    ])
    expect(computePermissionFingerprint(ps1)).toBe(computePermissionFingerprint(ps2))
  })

  test('returns different fingerprints for different rules', () => {
    const ps1 = mockPermSet([
      { verbs: ['get', 'list', 'watch'], resources: ['pods'], apiGroups: [''] },
    ])
    const ps2 = mockPermSet([
      { verbs: ['get', 'list', 'watch'], resources: ['services'], apiGroups: [''] },
    ])
    expect(computePermissionFingerprint(ps1)).not.toBe(computePermissionFingerprint(ps2))
  })

  test('returns empty string for empty resourceRules', () => {
    const ps = mockPermSet([])
    expect(computePermissionFingerprint(ps)).toBe('')
  })

  test('includes resourceNames in fingerprint', () => {
    const ps1 = mockPermSet([
      { verbs: ['get'], resources: ['secrets'], apiGroups: [''], resourceNames: ['my-secret'] },
    ])
    const ps2 = mockPermSet([
      { verbs: ['get'], resources: ['secrets'], apiGroups: [''] },
    ])
    expect(computePermissionFingerprint(ps1)).not.toBe(computePermissionFingerprint(ps2))
  })

  test('differentiates same verbs with different resources', () => {
    const ps1 = mockPermSet([
      { verbs: ['get', 'list'], resources: ['pods'], apiGroups: [''] },
    ])
    const ps2 = mockPermSet([
      { verbs: ['get', 'list'], resources: ['deployments'], apiGroups: ['apps'] },
    ])
    expect(computePermissionFingerprint(ps1)).not.toBe(computePermissionFingerprint(ps2))
  })

  test('incomplete flag does NOT affect fingerprint', () => {
    const ps1: PermissionSet = {
      resourceRules: [{ verbs: ['get'], resources: ['pods'], apiGroups: [''] }],
      incomplete: false,
    }
    const ps2: PermissionSet = {
      resourceRules: [{ verbs: ['get'], resources: ['pods'], apiGroups: [''] }],
      incomplete: true,
    }
    expect(computePermissionFingerprint(ps1)).toBe(computePermissionFingerprint(ps2))
  })
})

describe('groupNamespacesByFingerprint', () => {
  test('groups namespaces with identical permissions into one group', () => {
    const rules = [{ verbs: ['get', 'list', 'watch'], resources: ['pods'], apiGroups: [''] }]
    const namespaces: Record<string, PermissionSet> = {
      'default': mockPermSet(rules),
      'kube-system': mockPermSet(rules),
      'monitoring': mockPermSet(rules),
    }
    const result = groupNamespacesByFingerprint(namespaces)
    expect(result).toHaveLength(1)
    expect(result[0].namespaces).toEqual(['default', 'kube-system', 'monitoring'])
    expect(result[0].verbSets).toHaveLength(1)
    expect(result[0].verbSets[0].verbGroup).toBe('readOnly')
  })

  test('separates namespaces with different permissions', () => {
    const namespaces: Record<string, PermissionSet> = {
      'default': mockPermSet([{ verbs: ['get', 'list', 'watch'], resources: ['pods'], apiGroups: [''] }]),
      'admin': mockPermSet([{ verbs: ['*'], resources: ['*'], apiGroups: [''] }]),
    }
    const result = groupNamespacesByFingerprint(namespaces)
    expect(result).toHaveLength(2)
  })

  test('sorts groups by namespace count descending', () => {
    const readRules = [{ verbs: ['get', 'list', 'watch'], resources: ['pods'], apiGroups: [''] }]
    const fullRules = [{ verbs: ['*'], resources: ['*'], apiGroups: [''] }]
    const namespaces: Record<string, PermissionSet> = {
      'ns1': mockPermSet(readRules),
      'ns2': mockPermSet(readRules),
      'ns3': mockPermSet(readRules),
      'admin': mockPermSet(fullRules),
    }
    const result = groupNamespacesByFingerprint(namespaces)
    expect(result).toHaveLength(2)
    expect(result[0].namespaces).toHaveLength(3) // readRules group first (most common)
    expect(result[1].namespaces).toHaveLength(1) // fullRules group second
  })

  test('sorts namespaces within group alphabetically', () => {
    const rules = [{ verbs: ['get'], resources: ['pods'], apiGroups: [''] }]
    const namespaces: Record<string, PermissionSet> = {
      'zebra': mockPermSet(rules),
      'alpha': mockPermSet(rules),
      'middle': mockPermSet(rules),
    }
    const result = groupNamespacesByFingerprint(namespaces)
    expect(result[0].namespaces).toEqual(['alpha', 'middle', 'zebra'])
  })

  test('returns empty array for empty namespaces map', () => {
    const result = groupNamespacesByFingerprint({})
    expect(result).toEqual([])
  })

  test('creates single group for single namespace', () => {
    const namespaces: Record<string, PermissionSet> = {
      'default': mockPermSet([{ verbs: ['get', 'list', 'watch'], resources: ['pods'], apiGroups: [''] }]),
    }
    const result = groupNamespacesByFingerprint(namespaces)
    expect(result).toHaveLength(1)
    expect(result[0].namespaces).toEqual(['default'])
  })

  test('groups namespaces with empty rules together', () => {
    const namespaces: Record<string, PermissionSet> = {
      'ns1': mockPermSet([]),
      'ns2': mockPermSet([]),
    }
    const result = groupNamespacesByFingerprint(namespaces)
    expect(result).toHaveLength(1)
    expect(result[0].namespaces).toEqual(['ns1', 'ns2'])
    expect(result[0].verbSets).toEqual([])
  })

  test('groups namespaces with same rules but different incomplete flag', () => {
    const rules = [{ verbs: ['get'], resources: ['pods'], apiGroups: [''] }]
    const namespaces: Record<string, PermissionSet> = {
      'ns1': { resourceRules: rules.map(r => ({ ...r })), incomplete: false },
      'ns2': { resourceRules: rules.map(r => ({ ...r })), incomplete: true },
    }
    const result = groupNamespacesByFingerprint(namespaces)
    expect(result).toHaveLength(1)
    expect(result[0].namespaces).toEqual(['ns1', 'ns2'])
  })
})
