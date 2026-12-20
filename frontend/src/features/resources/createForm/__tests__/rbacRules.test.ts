/**
 * rbacRules.test.ts — RBAC rules as the server reads them: names as path
 * segments and the "system:" hint, the authorizer's matching ("*", "*\/sub"),
 * what is served (discovery, the table of subresources and
 * virtual resources, a subresource the table lacks), the scope of each verb
 * in a namespace (the namespace itself, bind on ClusterRoles, impersonating a
 * ServiceAccount, SCC use, an unknown verb, "*" expanded), the verb and
 * "not served" warnings, URL warnings, resource names, the summary line.
 */
import { describe, it, expect } from 'vitest'
import { rbacNameError, rbacNameWarning } from '../rbacNames'
import {
  literalWarnings, namespaceGrants, namespaceScope, notGrantedText, resourceMatches, resourceNameNotes, ruleOf, ruleSummary,
  servedFrom, servedIn, unservedWarnings, urlWarnings, verbScope, verbWarnings, type Served,
} from '../rbacRules'

const DISCOVERY: Record<string, { namespaced: boolean; verbs: string[] }> = {
  '/pods': { namespaced: true, verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete', 'deletecollection'] },
  '/secrets': { namespaced: true, verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete', 'deletecollection'] },
  '/nodes': { namespaced: false, verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete', 'deletecollection'] },
  '/namespaces': { namespaced: false, verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'] },
  '/serviceaccounts': { namespaced: true, verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'] },
  'apps/deployments': { namespaced: true, verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'] },
  'rbac.authorization.k8s.io/clusterroles': { namespaced: false, verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'] },
  'example.com/widgets': { namespaced: false, verbs: ['get', 'list'] },
  'security.openshift.io/securitycontextconstraints': { namespaced: false, verbs: ['get', 'list'] },
}
const served: Served = (group, resource) => DISCOVERY[`${group}/${resource}`] ?? null

const rule = (fields: Record<string, string[]>) => ruleOf(fields)

describe('rbacNames', () => {
  it('takes path segments, colons and capitals included', () => {
    expect(rbacNameError('system:aggregate-to-view')).toBeNull()
    expect(rbacNameError('Admins')).toBeNull()
    expect(rbacNameError('a/b')).toBe('May not contain "/"')
    expect(rbacNameError('50%')).toBe('May not contain "%"')
    expect(rbacNameError('.')).toBe('May not be "." or ".."')
    expect(rbacNameError('..')).toBe('May not be "." or ".."')
  })

  it('says a system: name is reserved', () => {
    expect(rbacNameWarning('system:mine')).toBe('Reserved for Kubernetes components')
    expect(rbacNameWarning('mine')).toBeNull()
  })
})

describe('matching', () => {
  it('matches resources, "*" and "*/sub" as the authorizer', () => {
    expect(resourceMatches(rule({ resources: ['pods'] }), 'pods')).toBe(true)
    expect(resourceMatches(rule({ resources: ['pods'] }), 'pods/exec')).toBe(false)
    expect(resourceMatches(rule({ resources: ['*'] }), 'pods/exec')).toBe(true)
    expect(resourceMatches(rule({ resources: ['*/exec'] }), 'pods/exec')).toBe(true)
    expect(resourceMatches(rule({ resources: ['*/exec'] }), 'pods')).toBe(false)
  })
})

describe('servedFrom', () => {
  it('reads discovery’s map on every call: it is replaced on each snapshot', () => {
    let map = new Map([['pods', { namespaced: true, verbs: ['get'] }]])
    const lookup = servedFrom(() => map)
    expect(lookup('example.com', 'widgets')).toBeNull()
    map = new Map([['example.com.widgets', { namespaced: false, verbs: ['list'] }]])
    expect(lookup('example.com', 'widgets')).toEqual({ namespaced: false, verbs: ['list'] })
  })
})

describe('servedIn', () => {
  it('knows discovery, the table and a subresource by its parent', () => {
    expect(servedIn(served, '', 'pods')?.namespaced).toBe(true)
    expect(servedIn(served, '', 'pods/exec')?.verbs).toEqual(['create', 'get'])
    expect(servedIn(served, '', 'users')?.verbs).toEqual(['impersonate'])
    expect(servedIn(served, 'authentication.k8s.io', 'userextras/scopes')?.namespaced).toBe(false)
    expect(servedIn(served, '', 'pods/binding')).toEqual({ namespaced: true, verbs: [] })
    expect(servedIn(served, '', 'deployments')).toBeNull()
  })
})

describe('verbScope', () => {
  it('puts verbs on the namespace itself, bind on ClusterRoles, ServiceAccount impersonation and SCC use in the namespace', () => {
    expect(verbScope('', 'namespaces', 'patch', false)).toBe('this-namespace')
    expect(verbScope('', 'namespaces', 'create', false)).toBe('cluster')
    expect(verbScope('rbac.authorization.k8s.io', 'clusterroles', 'bind', false)).toBe('bind-here')
    expect(verbScope('rbac.authorization.k8s.io', 'clusterroles', 'escalate', false)).toBe('cluster')
    expect(verbScope('', 'serviceaccounts', 'impersonate', true)).toBe('namespace')
    expect(verbScope('authentication.k8s.io', 'serviceaccounts', 'impersonate:serviceaccount', true)).toBe('namespace')
    expect(verbScope('authentication.k8s.io', 'nodes', 'impersonate:arbitrary-node', false)).toBe('cluster')
    expect(verbScope('', 'users', 'impersonate', false)).toBe('cluster')
    expect(verbScope('certificates.k8s.io', 'signers', 'approve', false)).toBe('cluster')
    expect(verbScope('security.openshift.io', 'securitycontextconstraints', 'use', false)).toBe('pod-namespace')
    expect(verbScope('example.com', 'widgets', 'frobnicate', false)).toBe('unknown')
  })

  it('impersonate-on reaches as far as its own verb on the resource', () => {
    expect(verbScope('', 'pods', 'impersonate-on:user-info:list', true)).toBe('namespace')
    expect(verbScope('', 'nodes', 'impersonate-on:user-info:get', false)).toBe('cluster')
    expect(verbScope('', 'namespaces', 'impersonate-on:user-info:patch', false)).toBe('this-namespace')
  })
})

describe('namespaceGrants', () => {
  it('keeps what a namespace gets: namespaced resources, the namespace itself, bind; drops URLs and cluster-wide verbs', () => {
    expect(namespaceGrants(rule({ nonResourceURLs: ['/metrics'], verbs: ['get'] }), served)).toEqual([])
    expect(namespaceGrants(rule({ apiGroups: [''], resources: ['nodes'], verbs: ['get'] }), served)).toEqual([])
    const mixed = namespaceGrants(rule({ apiGroups: [''], resources: ['pods', 'namespaces'], verbs: ['get', 'list'] }), served)
    expect(mixed.map(r => [r.resources, r.verbs])).toEqual([[['namespaces'], ['get']], [['pods'], ['get', 'list']]])
    expect(namespaceGrants(rule({ apiGroups: ['rbac.authorization.k8s.io'], resources: ['clusterroles'], verbs: ['*'] }), served)[0].verbs)
      .toEqual(['bind'])
    expect(namespaceGrants(rule({ apiGroups: ['*'], resources: ['nodes'], verbs: ['get'] }), served)).toHaveLength(1)
  })
})

describe('namespaceScope', () => {
  it('a cluster-scoped resource is not granted in a namespace', () => {
    const scope = namespaceScope(rule({ apiGroups: [''], resources: ['nodes'], verbs: ['get'] }), served)
    expect(scope.notGranted).toEqual([{ group: '', resource: 'nodes', verbs: ['get'], all: true, inHint: false }])
    expect(notGrantedText(scope.notGranted[0], 'a Role')).toBe("nodes is cluster-wide: a Role can't grant it")
  })

  it('patch on namespaces applies to the namespace itself', () => {
    const scope = namespaceScope(rule({ apiGroups: [''], resources: ['namespaces'], verbs: ['patch'] }), served)
    expect(scope.notGranted).toEqual([])
    expect(scope.hints).toEqual(['Applies to this namespace itself (get, update, patch, delete)'])
  })

  it('a mixed rule names the verbs that are cluster-wide', () => {
    const scope = namespaceScope(rule({ apiGroups: [''], resources: ['namespaces'], verbs: ['get', 'list', 'watch', 'create'] }), served)
    expect(notGrantedText(scope.notGranted[0], 'a Role')).toBe('list, watch, create on namespaces are cluster-wide')
  })

  it('create on namespaces is cluster-wide', () => {
    const scope = namespaceScope(rule({ apiGroups: [''], resources: ['namespaces'], verbs: ['create'] }), served)
    expect(scope.notGranted[0].all).toBe(true)
  })

  it('bind on ClusterRoles applies in the namespace; get is cluster-wide', () => {
    const bind = namespaceScope(rule({
      apiGroups: ['rbac.authorization.k8s.io'], resources: ['clusterroles'], resourceNames: ['admin', 'edit', 'view'], verbs: ['bind'],
    }), served)
    expect(bind.notGranted).toEqual([])
    expect(bind.hints).toEqual(['Lets the holder bind these ClusterRoles in this namespace'])
    const get = namespaceScope(rule({ apiGroups: ['rbac.authorization.k8s.io'], resources: ['clusterroles'], verbs: ['get'] }), served)
    expect(get.notGranted[0].all).toBe(true)
  })

  it('"*" on ClusterRoles grants only bind, said by one hint', () => {
    const scope = namespaceScope(rule({ apiGroups: ['rbac.authorization.k8s.io'], resources: ['clusterroles'], verbs: ['*'] }), served)
    expect(scope.hints).toEqual(['bind on clusterroles applies here; the rest is cluster-wide'])
    expect(scope.notGranted[0]).toMatchObject({ resource: 'clusterroles', inHint: true, all: false })
  })

  it('SCC use is neither cluster-wide nor unknown, "*" included', () => {
    const scc = (verbs: string[]) => namespaceScope(rule({ apiGroups: ['security.openshift.io'], resources: ['securitycontextconstraints'], verbs }), served)
    expect(scc(['use'])).toEqual({ notGranted: [], hints: [] })
    expect(scc(['*']).notGranted[0]).toMatchObject({ resource: 'securitycontextconstraints', all: false })
  })

  it('keeps a resource of two groups apart', () => {
    const both: Served = (group, resource) => (resource === 'nodes' ? { namespaced: false, verbs: ['get'] } : served(group, resource))
    const scope = namespaceScope(rule({ apiGroups: ['', 'metrics.k8s.io'], resources: ['nodes'], verbs: ['get'] }), both)
    expect(scope.notGranted.map(n => n.group)).toEqual(['', 'metrics.k8s.io'])
  })

  it('a non-standard verb on an unknown cluster-scoped resource is not claimed either way', () => {
    const scope = namespaceScope(rule({ apiGroups: ['example.com'], resources: ['widgets'], verbs: ['frobnicate'] }), served)
    expect(scope.notGranted).toEqual([])
    expect(scope.hints[0]).toContain('frobnicate on widgets: checked by the component that uses this verb')
  })

  it('ServiceAccount impersonation is in the namespace; users are cluster-wide', () => {
    const sa = namespaceScope(rule({ apiGroups: [''], resources: ['serviceaccounts'], verbs: ['impersonate'] }), served)
    expect(sa.notGranted).toEqual([])
    const users = namespaceScope(rule({ apiGroups: [''], resources: ['users'], verbs: ['impersonate'] }), served)
    expect(users.notGranted[0]).toMatchObject({ resource: 'users', all: true })
  })
})

describe('warnings', () => {
  it('says a standard verb no known resource supports', () => {
    expect(verbWarnings(rule({ apiGroups: [''], resources: ['pods/log'], verbs: ['get', 'delete'] }), served))
      .toEqual(['pods/log does not support delete'])
  })

  it('keeps quiet about special verbs, "*", unknown resources and a subresource the table lacks', () => {
    expect(verbWarnings(rule({ apiGroups: [''], resources: ['pods'], verbs: ['escalate'] }), served)).toEqual([])
    expect(verbWarnings(rule({ apiGroups: [''], resources: ['*'], verbs: ['delete'] }), served)).toEqual([])
    expect(verbWarnings(rule({ apiGroups: ['example.org'], resources: ['things'], verbs: ['delete'] }), served)).toEqual([])
    expect(verbWarnings(rule({ apiGroups: [''], resources: ['pods/binding'], verbs: ['create'] }), served)).toEqual([])
  })

  it('takes get and create on pods/exec', () => {
    expect(verbWarnings(rule({ apiGroups: [''], resources: ['pods/exec'], verbs: ['get', 'create'] }), served)).toEqual([])
  })

  it('says what is not served in the chosen groups, but not a subresource of a served parent', () => {
    expect(unservedWarnings(rule({ apiGroups: [''], resources: ['deployments'], verbs: ['get'] }), served))
      .toEqual(['deployments is not served in core'])
    expect(unservedWarnings(rule({ apiGroups: [''], resources: ['pods/binding', 'nodes/configz'], verbs: ['get'] }), served)).toEqual([])
    expect(unservedWarnings(rule({ apiGroups: ['authentication.k8s.io'], resources: ['nodes', 'userextras/scopes'], verbs: ['impersonate:arbitrary-node'] }), served))
      .toEqual([])
    expect(unservedWarnings(rule({ apiGroups: ['*'], resources: ['anything'], verbs: ['get'] }), served)).toEqual([])
  })

  it('warns about resources that never match: "x/*" and a bare userextras', () => {
    expect(literalWarnings(rule({ apiGroups: [''], resources: ['pods/*', '*', '*/exec'], verbs: ['get'] })))
      .toEqual(['pods/*: * here is literal; use * or */exec'])
    expect(literalWarnings(rule({ apiGroups: ['authentication.k8s.io'], resources: ['userextras'], verbs: ['impersonate'] })))
      .toEqual(['userextras needs a key: userextras/<key>'])
    expect(literalWarnings(rule({ apiGroups: ['authentication.k8s.io'], resources: ['userextras/scopes'], verbs: ['impersonate'] }))).toEqual([])
  })

  it('warns about URLs without "/" and "*" in the middle; "*" alone is fine', () => {
    expect(urlWarnings(rule({ nonResourceURLs: ['*', 'metrics', '/a*b'], verbs: ['get'] }))).toEqual([
      'metrics: never matches, paths start with /', '/a*b: * works only at the end',
    ])
  })

  it('explains resource names, and that "*" there is literal', () => {
    expect(resourceNameNotes(rule({ resourceNames: [] })).hint).toBeNull()
    const notes = resourceNameNotes(rule({ resourceNames: ['*'] }))
    expect(notes.hint).toContain('never allows create or deletecollection')
    expect(notes.warnings).toEqual(['* here is a literal name, not a wildcard'])
  })
})

describe('ruleSummary', () => {
  it('reads a rule as a line', () => {
    expect(ruleSummary(rule({ apiGroups: [''], resources: ['pods', 'services'], verbs: ['get', 'list', 'watch'] })))
      .toBe('get, list, watch on pods, services (core)')
    expect(ruleSummary(rule({ apiGroups: ['*'], resources: ['*'], verbs: ['*'] }))).toBe('all verbs on all resources (all groups)')
    expect(ruleSummary(rule({ apiGroups: [''], resources: ['secrets'], resourceNames: ['a', 'b'], verbs: ['get'] })))
      .toBe('get on secrets (core) named a, b')
    expect(ruleSummary(rule({ nonResourceURLs: ['/metrics'], verbs: ['get'] }))).toBe('get on /metrics')
    expect(ruleSummary(rule({ verbs: [] }), true)).toBe('no verbs on no paths')
  })
})
