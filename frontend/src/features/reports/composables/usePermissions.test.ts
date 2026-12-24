/**
 * usePermissions.test.ts - Unit tests for the permissions report
 *
 * Pure functions: verb classification, verb-set grouping, permission
 * fingerprinting, namespace-by-fingerprint grouping, the report's shape. The
 * composable: which answer lands in the report when the cluster changes, on a
 * refresh, and when only the unchecked namespaces are asked about again.
 */

import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { effectScope, nextTick, ref, type EffectScope } from 'vue'
import { flushPromises } from '@vue/test-utils'
import {
  buildReport, classifyVerbs, groupByVerbSet, computePermissionFingerprint, groupNamespacesByFingerprint, usePermissions,
} from './usePermissions'
import type { AllPermissionsResponse, PermissionSet } from '@/services/adapters/types'

const cluster = ref<string | null>('a')
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => ({ cluster }) }))
vi.mock('pinia', async original => ({ ...(await original<object>()), storeToRefs: (store: unknown) => store }))
const getAllPermissions = vi.fn()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ getAllPermissions }) }))

const nodes = { verbs: ['get'], resources: ['nodes'], apiGroups: [''] }
const pods = { verbs: ['list'], resources: ['pods'], apiGroups: [''] }

function answer(overrides: Partial<AllPermissionsResponse> = {}): AllPermissionsResponse {
  return {
    clusterScope: mockPermSet([nodes]),
    namespaces: {},
    namespaceCount: 0,
    uncheckedNamespaces: [],
    namespacesLimited: false,
    namespacesTruncated: false,
    namespacesProblem: '',
    ...overrides,
  }
}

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

describe('buildReport', () => {
  test('namespaces with nothing beyond the cluster-wide permissions stand apart from those with more', () => {
    const report = buildReport(answer({
      namespaces: {
        'team-b': mockPermSet([nodes, pods]),
        // The same rules in another order are the same permissions.
        'team-a': mockPermSet([pods, nodes]),
        plain: mockPermSet([nodes]),
        bare: mockPermSet([nodes]),
      },
      namespaceCount: 5,
      uncheckedNamespaces: ['slow'],
    }))
    expect(report.clusterWide.flatMap(g => g.resources.map(r => r.resource))).toEqual(['nodes'])
    expect(report.withoutOwn).toEqual(['bare', 'plain'])
    expect(report.groups.map(g => g.namespaces)).toEqual([['team-a', 'team-b']])
    expect(report.unchecked).toEqual(['slow'])
    expect(report.namespaceCount).toBe(5)
  })

  test('a role on one object is a permission of the namespace, with the name kept', () => {
    const named = { verbs: ['get'], resources: ['secrets'], apiGroups: [''], resourceNames: ['db'] }
    const report = buildReport(answer({ namespaces: { 'team-a': mockPermSet([nodes, named]) } }))
    expect(report.withoutOwn).toEqual([])
    expect(report.groups[0].verbSets[0].resources.map(r => [r.resource, r.resourceNames])).toEqual([['nodes', undefined], ['secrets', ['db']]])
  })

  test.each([
    ['full access', ['*'], ['*'], ['*'], undefined, []],
    ['read over everything, less than the role', ['get', 'list'], ['*'], ['*'], undefined, ['team-a']],
    ['the group, all of it', ['*'], ['apps'], ['*'], undefined, []],
    ['the resource in every group', ['get', 'list', 'patch'], ['*'], ['deployments'], undefined, []],
    ['the same, but only for one object', ['*'], ['*'], ['*'], ['x'], ['team-a']],
  ])('a role that only repeats a cluster-wide wildcard adds nothing: %s', (_name, verbs, apiGroups, resources, resourceNames, own) => {
    const role = { verbs: ['get', 'list', 'patch'], resources: ['deployments'], apiGroups: ['apps'] }
    const wide = { verbs, apiGroups, resources, resourceNames }
    const report = buildReport(answer({
      clusterScope: mockPermSet([wide]),
      namespaces: { 'team-a': mockPermSet([wide, role]), 'team-b': mockPermSet([wide]) },
    }))
    expect(report.groups.flatMap(g => g.namespaces)).toEqual(own)
    expect(report.withoutOwn).toEqual(['team-a', 'team-b'].filter(ns => !own.includes(ns)))
  })

  test('the same named objects cluster-wide and in the namespace add nothing, other ones do', () => {
    const named = (...resourceNames: string[]) => ({ verbs: ['get'], resources: ['secrets'], apiGroups: [''], resourceNames })
    const report = buildReport(answer({
      clusterScope: mockPermSet([named('a', 'b')]),
      namespaces: { same: mockPermSet([named('b', 'a')]), other: mockPermSet([named('a', 'b'), named('c')]) },
    }))
    expect(report.withoutOwn).toEqual(['same'])
    expect(report.groups.map(g => g.namespaces)).toEqual([['other']])
  })

  test('says that rules are missing, wherever they are', () => {
    expect(buildReport(answer()).incomplete).toBe(false)
    expect(buildReport(answer({ clusterScope: { resourceRules: [], incomplete: true } })).incomplete).toBe(true)
    expect(buildReport(answer({ namespaces: { x: { resourceRules: [], incomplete: true } } })).incomplete).toBe(true)
  })

  test.each([
    ['a complete list: nothing to say', {}, []],
    ['only known namespaces', { namespacesLimited: true }, ['only the ones VorPilot knows']],
    ["Scout's reason instead of ours", { namespacesLimited: true, namespacesProblem: 'Refresh in a moment.' }, ['Refresh in a moment.']],
    ['some of them cut off', { namespacesLimited: true, namespacesTruncated: true }, ['only the ones VorPilot knows', 'some are missing']],
  ])('%s', (_name, fields, says) => {
    const { notices } = buildReport(answer(fields))
    expect(notices).toHaveLength(says.length)
    says.forEach((text, i) => expect(notices[i]).toContain(text))
  })
})

describe('usePermissions', () => {
  let scope: EffectScope
  let api: ReturnType<typeof usePermissions>
  /** The calls in flight, answered by hand. */
  let calls: { args: unknown[]; resolve: (value: AllPermissionsResponse) => void; reject: (err: Error) => void }[]

  beforeEach(() => {
    cluster.value = 'a'
    calls = []
    getAllPermissions.mockReset().mockImplementation((...args: unknown[]) =>
      new Promise((resolve, reject) => { calls.push({ args, resolve, reject }) }))
    scope = effectScope()
    scope.run(() => { api = usePermissions() })
  })
  afterEach(() => scope.stop())

  /** The first report: team-a answered, slow did not. */
  async function firstReport(): Promise<void> {
    calls[0].resolve(answer({
      namespaces: { 'team-a': mockPermSet([nodes, pods]) }, namespaceCount: 2, uncheckedNamespaces: ['slow'],
    }))
    await flushPromises()
  }

  test('loads on its own; a refresh keeps the report until the new one is here', async () => {
    expect(calls.map(c => c.args)).toEqual([['a']])
    expect(api.loading.value).toBe(true)
    await firstReport()
    expect(api.loading.value).toBe(false)
    expect(api.report.value?.groups).toHaveLength(1)

    void api.refresh()
    expect(api.loading.value).toBe(true)
    expect(api.report.value?.groups).toHaveLength(1)
    calls[1].reject(new Error('no contact'))
    await flushPromises()
    expect(api.error.value).toBe('no contact')
    expect(api.report.value?.groups).toHaveLength(1)
  })

  test("another cluster's report never shows, also after a → b → a", async () => {
    cluster.value = 'b'
    await nextTick()
    cluster.value = 'a'
    await nextTick()
    expect(calls.map(c => c.args)).toEqual([['a'], ['b'], ['a']])
    calls[1].resolve(answer({ namespaceCount: 20 }))
    calls[0].resolve(answer({ namespaceCount: 10 }))
    await flushPromises()
    expect(api.report.value).toBeNull()
    expect(api.loading.value).toBe(true)
    calls[2].resolve(answer({ namespaceCount: 30 }))
    await flushPromises()
    expect(api.report.value?.namespaceCount).toBe(30)

    cluster.value = null
    await nextTick()
    expect(api.report.value).toBeNull()
    expect(api.loading.value).toBe(false)
  })

  test('checks the rest: only those namespaces, added to the report', async () => {
    await firstReport()
    void api.checkRest()
    void api.checkRest() // a second click while the first runs
    expect(calls).toHaveLength(2)
    expect(calls[1].args).toEqual(['a', ['slow']])
    expect(api.checkingRest.value).toBe(true)
    calls[1].resolve(answer({ namespaces: { slow: mockPermSet([nodes]) }, namespaceCount: 1 }))
    await flushPromises()
    expect(api.checkingRest.value).toBe(false)
    expect(api.report.value).toMatchObject({ namespaceCount: 2, unchecked: [], withoutOwn: ['slow'] })
    expect(api.report.value?.groups.map(g => g.namespaces)).toEqual([['team-a']])

    // Nothing is left: an empty list would ask about every namespace.
    void api.checkRest()
    expect(calls).toHaveLength(2)
  })

  test('a failure to check the rest leaves the report as it is', async () => {
    await firstReport()
    void api.checkRest()
    calls[1].reject(new Error('no contact'))
    await flushPromises()
    expect(api.restError.value).toBe('no contact')
    expect(api.error.value).toBeNull()
    expect(api.report.value).toMatchObject({ unchecked: ['slow'] })
  })

  test('cluster-wide permissions changed meanwhile: the whole report is read again', async () => {
    await firstReport()
    void api.checkRest()
    calls[1].resolve(answer({ clusterScope: mockPermSet([nodes, pods]), namespaces: { slow: mockPermSet([nodes, pods]) } }))
    await flushPromises()
    expect(calls[2].args).toEqual(['a'])
    expect(api.loading.value).toBe(true)
    expect(api.report.value).toMatchObject({ unchecked: ['slow'] })
  })

  test('the rest of an earlier report is not added to a newer one', async () => {
    await firstReport()
    void api.checkRest()
    void api.refresh()
    expect(api.checkingRest.value).toBe(false)
    calls[2].resolve(answer({ namespaceCount: 1 }))
    calls[1].resolve(answer({ namespaces: { slow: mockPermSet([nodes, pods]) } }))
    await flushPromises()
    expect(api.report.value).toMatchObject({ namespaceCount: 1, groups: [], withoutOwn: [] })
  })
})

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
