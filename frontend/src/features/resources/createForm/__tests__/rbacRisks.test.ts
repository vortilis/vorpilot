/**
 * rbacRisks.test.ts — the risk lines of RBAC rules: each row of the table by
 * the authorizer's matching ("*", "*\/sub", the API group), resource names
 * holding back create, both impersonation modes, the severity order and the
 * collapsed summary, and what labels and aggregation add (built-in view,
 * aggregating roles found on, transitively, a list not read or cut).
 */
import { describe, it, expect } from 'vitest'
import { ruleOf } from '../rbacRules'
import {
  aggregationRisks, clusterRoleFacts, collapsedRisks, joinedAggregators, ruleRisks, selectedRoles, type ClusterRoleFacts,
} from '../rbacRisks'

const rule = (fields: Record<string, string[]>) => ruleOf(fields)
const texts = (fields: Record<string, string[]>[]) => ruleRisks(fields.map(rule)).map(risk => risk.text)

describe('ruleRisks', () => {
  it('full control and the wildcards', () => {
    expect(texts([{ apiGroups: ['*'], resources: ['*'], verbs: ['*'] }])).toEqual(expect.arrayContaining([
      'Full control of these resources', 'Includes API groups added later', 'Includes every subresource (exec, token, proxy)',
      'Can read every Secret value', 'Lets the holder raise their own permissions',
    ]))
    expect(ruleRisks([rule({ apiGroups: ['*'], resources: ['*'], verbs: ['*'] })])[0]).toEqual({ severity: 1, text: 'Full control of these resources' })
  })

  it('escalate and bind on roles; impersonate in both modes; impersonate-on is not a risk', () => {
    const raise = 'Lets the holder raise their own permissions'
    expect(texts([{ apiGroups: ['rbac.authorization.k8s.io'], resources: ['clusterroles'], verbs: ['bind'] }])).toEqual([raise])
    expect(texts([{ apiGroups: [''], resources: ['users'], verbs: ['impersonate'] }])).toEqual([raise])
    expect(texts([{ apiGroups: ['authentication.k8s.io'], resources: ['userextras/scopes'], verbs: ['impersonate'] }])).toEqual([raise])
    expect(texts([{ apiGroups: ['authentication.k8s.io'], resources: ['nodes'], verbs: ['impersonate:arbitrary-node'] }])).toEqual([raise])
    expect(texts([{ apiGroups: ['authentication.k8s.io'], resources: ['nodes'], verbs: ['impersonate-on:arbitrary-node:get'] }])).toEqual([])
    // Legacy impersonate of users is in core, not authentication.k8s.io.
    expect(texts([{ apiGroups: ['authentication.k8s.io'], resources: ['users'], verbs: ['impersonate'] }])).toEqual([])
  })

  it('certificates: approval and signers, not a bare create of a request', () => {
    const issue = 'Can issue certificates for any identity'
    expect(texts([{ apiGroups: ['certificates.k8s.io'], resources: ['certificatesigningrequests/approval'], verbs: ['update'] }])).toEqual([issue])
    expect(texts([{ apiGroups: ['certificates.k8s.io'], resources: ['signers'], verbs: ['approve'] }])).toEqual([issue])
    expect(texts([{ apiGroups: ['certificates.k8s.io'], resources: ['certificatesigningrequests'], verbs: ['create'] }])).toEqual([])
  })

  it('webhooks and mutating policies, tokens, volumes, SCC', () => {
    expect(texts([{ apiGroups: ['admissionregistration.k8s.io'], resources: ['mutatingadmissionpolicies'], verbs: ['create'] }]))
      .toEqual(['Can intercept or change every request'])
    expect(texts([{ apiGroups: ['admissionregistration.k8s.io'], resources: ['validatingadmissionpolicies'], verbs: ['create'] }])).toEqual([])
    expect(texts([{ apiGroups: [''], resources: ['serviceaccounts/token'], verbs: ['create'] }])).toEqual(['Can mint tokens for ServiceAccounts'])
    expect(texts([{ apiGroups: [''], resources: ['persistentvolumes'], verbs: ['create'] }])).toEqual(['Can mount any host path'])
    expect(texts([{ apiGroups: ['security.openshift.io'], resources: ['securitycontextconstraints'], verbs: ['use'] }]))
      .toEqual(['Lets pods here use these SecurityContextConstraints'])
  })

  it('pods, controllers, exec, ports, debug containers, node proxy', () => {
    expect(texts([{ apiGroups: [''], resources: ['pods'], verbs: ['create'] }])).toEqual(['Can run pods as any ServiceAccount here'])
    expect(texts([{ apiGroups: ['apps'], resources: ['deployments'], verbs: ['patch'] }])).toEqual(['Can run pods as any ServiceAccount here'])
    expect(texts([{ apiGroups: [''], resources: ['pods'], verbs: ['update'] }])).toEqual(['Can change what pods run'])
    expect(texts([{ apiGroups: [''], resources: ['pods/exec'], verbs: ['get'] }])).toEqual(['Can run commands in pods'])
    expect(texts([{ apiGroups: [''], resources: ['services/proxy'], verbs: ['get'] }])).toEqual(['Can connect to pod ports'])
    expect(texts([{ apiGroups: [''], resources: ['pods/ephemeralcontainers'], verbs: ['patch'] }])).toEqual(['Can add debug containers to pods'])
    expect(texts([{ apiGroups: [''], resources: ['nodes/proxy'], verbs: ['get'] }])).toEqual(['Can run commands in any pod on these nodes'])
  })

  it('every row by each of its resources', () => {
    const raise = 'Lets the holder raise their own permissions'
    const one = (group: string, resource: string, verb: string) => texts([{ apiGroups: [group], resources: [resource], verbs: [verb] }])
    expect(one('', 'pods/attach', 'create')).toEqual(['Can run commands in pods'])
    expect(one('', 'pods/portforward', 'create')).toEqual(['Can connect to pod ports'])
    expect(one('', 'pods/proxy', 'get')).toEqual(['Can connect to pod ports'])
    for (const resource of ['validatingwebhookconfigurations', 'mutatingwebhookconfigurations', 'mutatingadmissionpolicybindings']) {
      expect(one('admissionregistration.k8s.io', resource, 'patch')).toEqual(['Can intercept or change every request'])
    }
    for (const resource of ['groups', 'serviceaccounts']) expect(one('', resource, 'impersonate')).toEqual([raise])
    expect(one('authentication.k8s.io', 'uids', 'impersonate')).toEqual([raise])
    for (const resource of ['users', 'groups', 'uids', 'serviceaccounts', 'userextras/scopes']) {
      expect(one('authentication.k8s.io', resource, 'impersonate:user-info')).toEqual([raise])
    }
    expect(one('rbac.authorization.k8s.io', 'clusterroles', '*')).toContain(raise)
  })

  it('"*" resources reach nodes/proxy; "*/ephemeralcontainers" reaches debug containers', () => {
    expect(texts([{ apiGroups: [''], resources: ['*'], verbs: ['get'] }])).toContain('Can run commands in any pod on these nodes')
    expect(texts([{ apiGroups: [''], resources: ['*/ephemeralcontainers'], verbs: ['patch'] }])).toEqual(['Can add debug containers to pods'])
  })

  it('"*/exec" and "*" reach subresources; another group does not', () => {
    expect(texts([{ apiGroups: [''], resources: ['*/exec'], verbs: ['create'] }])).toEqual(['Can run commands in pods'])
    expect(texts([{ apiGroups: ['metrics.k8s.io'], resources: ['pods'], verbs: ['create'] }])).toEqual([])
  })

  it('names: no create risk, "these Secrets"', () => {
    expect(texts([{ apiGroups: [''], resources: ['pods'], resourceNames: ['web'], verbs: ['create'] }])).toEqual([])
    expect(texts([{ apiGroups: [''], resources: ['secrets'], resourceNames: ['tls'], verbs: ['get'] }])).toEqual(['Can read these Secrets'])
    expect(texts([{ apiGroups: [''], resources: ['pods/exec'], resourceNames: ['web'], verbs: ['create'] }])).toEqual(['Can run commands in pods'])
  })

  it('namespaces: patch relaxes Pod Security', () => {
    expect(ruleRisks([rule({ apiGroups: [''], resources: ['namespaces'], verbs: ['patch'] })]))
      .toEqual([{ severity: 5, text: 'Can relax Pod Security of a namespace' }])
  })

  it('sorts by severity and collapses to one line per group', () => {
    const risks = ruleRisks([
      rule({ apiGroups: [''], resources: ['namespaces'], verbs: ['patch'] }),
      rule({ apiGroups: [''], resources: ['secrets'], verbs: ['get'] }),
      rule({ apiGroups: [''], resources: ['pods/exec'], verbs: ['create'] }),
      rule({ apiGroups: ['rbac.authorization.k8s.io'], resources: ['roles'], verbs: ['escalate'] }),
    ])
    expect(risks.map(r => r.severity)).toEqual([2, 4, 4, 5])
    expect(collapsedRisks(risks).map(r => r.text)).toEqual([
      'Lets the holder raise their own permissions', 'Can read every Secret value', 'Can relax Pod Security of a namespace',
    ])
  })
})

const role = (name: string, labels: Record<string, string>, selectors: unknown[] | null = null): ClusterRoleFacts =>
  ({ name, labels, selectors, fullControl: false })

describe('aggregation', () => {
  const VIEW = 'rbac.authorization.k8s.io/aggregate-to-view'
  const EDIT = 'rbac.authorization.k8s.io/aggregate-to-edit'
  const roles = [
    role('view', { [EDIT]: 'true' }, [{ matchLabels: { [VIEW]: 'true' } }]),
    role('edit', {}, [{ matchLabels: { [EDIT]: 'true' } }]),
    role('team-reader', { 'example.com/agg': 'x' }, [{ matchLabels: { 'example.com/team': 'a' } }]),
    role('org-reader', {}, [{ matchLabels: { 'example.com/agg': 'x' } }]),
  ]

  it('reads a ClusterRole into facts', () => {
    expect(clusterRoleFacts({
      metadata: { name: 'cluster-admin', labels: { a: 'b' } }, rules: [{ apiGroups: ['*'], resources: ['*'], verbs: ['*'] }],
    })).toEqual({ name: 'cluster-admin', labels: { a: 'b' }, selectors: null, fullControl: true })
    expect(clusterRoleFacts({ metadata: {} })).toBeNull()
  })

  it('finds the aggregators a label joins, on through a chain', () => {
    expect(joinedAggregators({ [VIEW]: 'true' }, roles)).toEqual(['view', 'edit'])
    expect(joinedAggregators({ 'example.com/team': 'a' }, roles)).toEqual(['team-reader', 'org-reader'])
    expect(joinedAggregators({ other: 'x' }, roles)).toEqual([])
  })

  it('selects roles by any selector, not itself', () => {
    expect(selectedRoles([{ matchLabels: { [EDIT]: 'true' } }], roles, 'edit').map(r => r.name)).toEqual(['view'])
  })

  const base = { labels: {}, name: 'mine', rules: [], selectors: null, roles, truncated: false }

  it('view: every viewer can change these, can read Secret values', () => {
    const risks = aggregationRisks({
      ...base, labels: { [VIEW]: 'true' },
      rules: [rule({ apiGroups: [''], resources: ['secrets'], verbs: ['get', 'patch'] })],
    }).map(r => r.text)
    expect(risks).toEqual(['These labels add the rules to: view, edit', 'Every viewer can change these', 'Every viewer can read Secret values'])
  })

  it('an aggregating role with a view label: viewers get what it collects; group 1 when its selector is empty', () => {
    expect(aggregationRisks({ ...base, labels: { [VIEW]: 'true' }, rules: null, selectors: [{ matchLabels: { a: 'b' } }] }))
      .toContainEqual({ severity: 3, text: 'Every viewer gets whatever this role collects' })
    const empty = aggregationRisks({ ...base, labels: { [VIEW]: 'true' }, rules: null, selectors: [{}] })
    expect(empty.slice(0, 2)).toEqual([
      { severity: 1, text: 'Collects every ClusterRole, cluster-admin included' },
      { severity: 1, text: 'Every viewer gets whatever this role collects' },
    ])
  })

  it('a list not read, or cut short, says it cannot check', () => {
    const cant = "Can't check which aggregating ClusterRoles these labels join"
    expect(aggregationRisks({ ...base, labels: { a: 'b' }, roles: null }).map(r => r.text)).toEqual([cant])
    expect(aggregationRisks({ ...base, labels: { a: 'b' }, truncated: true }).map(r => r.text)).toEqual([cant])
    expect(aggregationRisks({ ...base, labels: { 'example.com/team': 'a' }, truncated: true }).map(r => r.text))
      .toEqual(['These labels add the rules to at least: team-reader, org-reader'])
    expect(aggregationRisks({ ...base, roles: null })).toEqual([])
  })

  it('a role without labels is still taken in by a selector that only excludes', () => {
    const excluding = [role('all-but-system', {}, [{ matchExpressions: [{ key: 'system', operator: 'DoesNotExist' }] }])]
    expect(aggregationRisks({ ...base, roles: excluding }).map(r => r.text)).toEqual(['Its rules are added to: all-but-system'])
  })
})
