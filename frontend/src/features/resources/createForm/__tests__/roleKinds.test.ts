/**
 * roleKinds.test.ts — the Role and ClusterRole page's rules: a ClusterRole
 * never takes a namespace; a rule's kind read from the object or its shown
 * mark, a switch dropping the other kind's fields and verbs; the presets
 * keeping typed verbs (All covering them); the variant switch; "Also grant
 * to" through the Labels rows in both orders; the checks (verbs, groups,
 * resources, URLs only in a ClusterRole, a selector at least, its labels);
 * an empty aggregation kept; the notes under a rule (cluster-wide in a Role
 * only, the namespace itself, names, URLs).
 */
import { describe, it, expect } from 'vitest'
import { reactive } from 'vue'
import { createDoc, readRows, writeRows, type FormDoc } from '../formDoc'
import { pruneObject } from '../objectBuild'
import { ruleOf, type Served } from '../rbacRules'
import {
  applyPreset, grantsTo, initialRole, presetDropsAll, roleChecks, roleKeep, roleRuleRisks, roleVariantOf,
  ruleKindDropsInput, ruleKindOf, ruleNotes, setGrantTo, setRoleVariant, setRuleKind, toggleVerb, verbsAt,
} from '../roleKinds'

const newDoc = (kind: 'Role' | 'ClusterRole' = 'Role'): FormDoc => reactive(createDoc(initialRole(kind, 'team-a'))) as FormDoc
const served: Served = (group, resource) => ({
  '/pods': { namespaced: true, verbs: ['get', 'list', 'create'] },
  '/nodes': { namespaced: false, verbs: ['get', 'list'] },
  '/namespaces': { namespaced: false, verbs: ['get', 'list', 'patch'] },
} as Record<string, { namespaced: boolean; verbs: string[] }>)[`${group}/${resource}`] ?? null

describe('roleKinds', () => {
  it('starts a Role in its namespace with one core rule, a ClusterRole without a namespace', () => {
    expect(initialRole('Role', 'team-a')).toMatchObject({ metadata: { namespace: 'team-a' }, rules: [{ apiGroups: [''] }] })
    expect(initialRole('ClusterRole', 'team-a').metadata).toEqual({})
  })

  it('reads a rule switched to URLs from its mark, and drops the other kind’s fields and verbs', () => {
    const doc = newDoc('ClusterRole')
    doc.object.rules = [{ apiGroups: [''], resources: ['pods'], verbs: ['get', 'list', 'post'] }]
    setRuleKind(doc, 0, 'urls')
    expect(ruleKindOf(doc, 0)).toBe('urls')
    expect((doc.object.rules as object[])[0]).toEqual({ verbs: ['get', 'post'] })
    setRuleKind(doc, 0, 'resources')
    expect(ruleKindOf(doc, 0)).toBe('resources')
    expect((doc.object.rules as object[])[0]).toEqual({ verbs: ['get'], apiGroups: [''] })
  })

  it('presets keep typed verbs; All covers them; a preset over "*" is flagged', () => {
    const doc = newDoc()
    toggleVerb(doc, 0, 'escalate', true)
    applyPreset(doc, 0, 'read')
    expect(verbsAt(doc, 0)).toEqual(['get', 'list', 'watch', 'escalate'])
    applyPreset(doc, 0, 'all')
    expect(verbsAt(doc, 0)).toEqual(['*'])
    expect(presetDropsAll(doc, 0, 'edit')).toBe(true)
    applyPreset(doc, 0, 'edit')
    expect(verbsAt(doc, 0)).toContain('deletecollection')
    toggleVerb(doc, 0, 'get', false)
    expect(verbsAt(doc, 0)).not.toContain('get')
  })

  it('switches a ClusterRole between its own rules and aggregation; an empty aggregation stays', () => {
    const doc = newDoc('ClusterRole')
    setRoleVariant(doc, 'aggregated')
    expect(roleVariantOf(doc)).toBe('aggregated')
    expect(doc.object.rules).toBeUndefined()
    expect(pruneObject(doc.object, roleKeep).aggregationRule).toEqual({ clusterRoleSelectors: [] })
    ;(doc.object.aggregationRule as { clusterRoleSelectors: unknown[] }).clusterRoleSelectors.push({})
    expect(pruneObject(doc.object, roleKeep).aggregationRule).toEqual({ clusterRoleSelectors: [{}] })
    setRoleVariant(doc, 'own')
    expect(doc.object.aggregationRule).toBeUndefined()
    expect(doc.object.rules).toEqual([{ apiGroups: [''] }])
  })

  it('writes "Also grant to" through the Labels rows, whichever is edited first', () => {
    const doc = newDoc('ClusterRole')
    writeRows(doc, ['metadata', 'labels'], [{ id: 1, key: 'team', value: 'a' }])
    setGrantTo(doc, 'view', true)
    expect(grantsTo(doc, 'view')).toBe(true)
    expect(readRows(doc, ['metadata', 'labels']).map(row => row.key)).toEqual(['team', 'rbac.authorization.k8s.io/aggregate-to-view'])
    setGrantTo(doc, 'view', false)
    expect((doc.object.metadata as { labels: object }).labels).toEqual({ team: 'a' })
    const typed = newDoc('ClusterRole')
    setGrantTo(typed, 'edit', true)
    writeRows(typed, ['metadata', 'labels'], [...readRows(typed, ['metadata', 'labels']), { id: 9, key: 'x', value: 'y' }])
    expect(grantsTo(typed, 'edit')).toBe(true)
  })

  it('checks verbs, groups and resources; URLs only in a ClusterRole', () => {
    const doc = newDoc()
    doc.object.rules = [{ apiGroups: [], resources: [] }, { nonResourceURLs: ['/metrics'], verbs: ['get'] }]
    expect(roleChecks(doc, 'Role')).toEqual({
      'rules[0].verbs': 'Required', 'rules[0].apiGroups': 'Required', 'rules[0].resources': 'Required',
      'rules[1].nonResourceURLs': 'Only a ClusterRole takes non-resource URLs',
    })
    expect(roleChecks(doc, 'ClusterRole')).not.toHaveProperty('rules[1].nonResourceURLs')
  })

  it('needs a selector in an aggregated ClusterRole, and checks its labels', () => {
    const doc = newDoc('ClusterRole')
    setRoleVariant(doc, 'aggregated')
    expect(roleChecks(doc, 'ClusterRole')).toEqual({ 'aggregationRule.clusterRoleSelectors': 'Add at least one selector' })
    ;(doc.object.aggregationRule as { clusterRoleSelectors: unknown[] }).clusterRoleSelectors.push({ matchLabels: { 'bad key!': 'x' } })
    expect(Object.keys(roleChecks(doc, 'ClusterRole'))).toEqual(['aggregationRule.clusterRoleSelectors[0].matchLabels'])
  })

  it('says cluster-wide resources in a Role only, and the namespace itself', () => {
    const nodes = ruleOf({ apiGroups: [''], resources: ['nodes'], verbs: ['get'] })
    expect(ruleNotes(nodes, 'resources', 'Role', served).warnings).toEqual(["nodes is cluster-wide: a Role can't grant it"])
    expect(ruleNotes(nodes, 'resources', 'ClusterRole', served).warnings).toEqual([])
    const ns = ruleOf({ apiGroups: [''], resources: ['namespaces'], verbs: ['patch'] })
    expect(ruleNotes(ns, 'resources', 'Role', served)).toEqual({
      hints: ['Applies to this namespace itself (get, update, patch, delete)'], warnings: [],
    })
  })

  it('counts in a Role only the risks its namespace gets', () => {
    const impersonate = [ruleOf({ apiGroups: [''], resources: ['users'], verbs: ['impersonate'] })]
    expect(roleRuleRisks(impersonate, 'Role', served)).toEqual([])
    expect(roleRuleRisks(impersonate, 'ClusterRole', served).map(r => r.text)).toEqual(['Lets the holder raise their own permissions'])
  })

  it('asks before a rule-kind switch drops what was entered, not the starting core group', () => {
    const doc = newDoc('ClusterRole')
    expect(ruleKindDropsInput(doc, 0, 'urls')).toBe(false)
    doc.object.rules = [{ apiGroups: [''], resources: ['pods'] }]
    expect(ruleKindDropsInput(doc, 0, 'urls')).toBe(true)
    setRuleKind(doc, 0, 'urls')
    expect(ruleKindDropsInput(doc, 0, 'resources')).toBe(false)
    ;(doc.object.rules as Record<string, unknown>[])[0].nonResourceURLs = ['/metrics']
    expect(ruleKindDropsInput(doc, 0, 'resources')).toBe(true)
  })

  it('notes resource names and URLs', () => {
    const named = ruleOf({ apiGroups: [''], resources: ['pods'], resourceNames: ['*'], verbs: ['get'] })
    const notes = ruleNotes(named, 'resources', 'Role', served)
    expect(notes.hints[0]).toContain('never allows create')
    expect(notes.warnings).toEqual(['* here is a literal name, not a wildcard'])
    expect(ruleNotes(ruleOf({ nonResourceURLs: ['metrics'], verbs: ['get'] }), 'urls', 'ClusterRole', served).warnings)
      .toEqual(['metrics: never matches, paths start with /'])
  })
})
