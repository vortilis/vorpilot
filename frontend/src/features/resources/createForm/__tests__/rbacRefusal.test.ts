/**
 * rbacRefusal.test.ts — RBAC refusals read into plain text: the escalation
 * message with Scout's prefix, the account from %q, groups and resolution
 * errors left out, CompactString lines with NonResourceURLs, ResourceNames,
 * the core group "" and escapes, the cap with "and N more", the binding
 * variant; the aggregation refusal; a missing role told from a missing
 * namespace; anything else as the server said it.
 */
import { describe, it, expect } from 'vitest'
import { MAX_MISSING, escalationText, isRoleNotFound, parseCompactRule, parseEscalation, roleRefusalText } from '../rbacRefusal'

const held = 'is attempting to grant RBAC permissions not currently held:'

describe('parseCompactRule', () => {
  it('reads keys in any combination, "" for core, escapes and "]" inside a value', () => {
    expect(parseCompactRule('{APIGroups:["" "apps"], Resources:["pods"], Verbs:["get" "list"]}')).toEqual({
      apiGroups: ['', 'apps'], resources: ['pods'], verbs: ['get', 'list'],
    })
    expect(parseCompactRule('{NonResourceURLs:["*"], Verbs:["*"]}')).toEqual({ nonResourceURLs: ['*'], verbs: ['*'] })
    expect(parseCompactRule('{APIGroups:[""], Resources:["secrets"], ResourceNames:["a\\"b" "c]d"], Verbs:["get"]}'))
      .toEqual({ apiGroups: [''], resources: ['secrets'], resourceNames: ['a"b', 'c]d'], verbs: ['get'] })
    expect(parseCompactRule('not a rule')).toBeNull()
  })
})

describe('parseEscalation', () => {
  const message = `failed to create resource: roles.rbac.authorization.k8s.io "r" is forbidden: user "nogroups@example.com" `
    + `(groups=["vorpilot:team" "system:authenticated"]) ${held}\n`
    + '{APIGroups:[""], Resources:["nodes"], Verbs:["get"]}\n'
    + '{NonResourceURLs:["/metrics"], Verbs:["get"]}; resolution errors: [boom]'

  it('takes the account and the missing rules, drops groups and resolution errors', () => {
    expect(parseEscalation(message)).toEqual({
      account: 'nogroups@example.com', missing: ['get on nodes (core)', 'get on /metrics'],
    })
  })

  it('writes the refusal as lines', () => {
    expect(roleRefusalText(message)).toBe([
      'Refused: nogroups@example.com can grant only permissions its RBAC roles give it. Missing:',
      '• get on nodes (core)',
      '• get on /metrics',
    ].join('\n'))
  })

  it('a binding may also be refused for want of bind', () => {
    expect(escalationText({ account: 'u', missing: [] }, true))
      .toBe('Refused: u can grant only permissions its RBAC roles give it, or it needs permission to bind this role.')
  })

  it('lists at most MAX_MISSING rules', () => {
    const missing = Array.from({ length: MAX_MISSING + 3 }, (_, i) => `get on r${i} (core)`)
    const lines = escalationText({ account: 'u', missing }, false).split('\n')
    expect(lines).toHaveLength(MAX_MISSING + 2)
    expect(lines[lines.length - 1]).toBe('and 3 more')
  })

  it('takes the account before the groups, not a "user" in the object’s name', () => {
    expect(parseEscalation(`roles.rbac.authorization.k8s.io "user \\"x\\"" is forbidden: user "jane" (groups=[]) ${held}\n`)?.account).toBe('jane')
  })

  it('keeps the server’s text when no missing rule can be read', () => {
    const drifted = `user "jane" (groups=[]) ${held}\nsomething new`
    expect(roleRefusalText(drifted)).toBe(`Refused: jane can grant only permissions its RBAC roles give it.\n${drifted}`)
  })

  it('reads a refusal as the API server wrote it (captured with kubectl --as on a k3s 1.35 cluster)', () => {
    const real = 'failed to create resource: rolebindings.rbac.authorization.k8s.io "by-binder-edit2" is forbidden: '
      + 'user "system:serviceaccount:c175r-a:binder" (groups=["system:serviceaccounts" "system:serviceaccounts:c175r-a" "system:authenticated"]) '
      + 'is attempting to grant RBAC permissions not currently held:\n'
      + '{APIGroups:[""], Resources:["bindings"], Verbs:["get" "list" "watch"]}\n'
      + '{APIGroups:[""], Resources:["configmaps"], Verbs:["create" "delete" "deletecollection" "patch" "update" "get" "list" "watch"]}\n'
      + '{APIGroups:["resource.k8s.io"], Resources:["resourceclaims/status"], Verbs:["get" "list" "watch"]}'
    expect(roleRefusalText(real, true).split('\n')).toEqual([
      'Refused: system:serviceaccount:c175r-a:binder can grant only permissions its RBAC roles give it, or it needs permission to bind this role. Missing:',
      '• get, list, watch on bindings (core)',
      '• create, delete, deletecollection, patch, update, get, list, watch on configmaps (core)',
      '• get, list, watch on resourceclaims/status (resource.k8s.io)',
    ])
  })

  it('names a ServiceAccount as the server does', () => {
    expect(parseEscalation(`user "system:serviceaccount:vp:scout" (groups=[]) ${held}\n{APIGroups:[""], Resources:["pods"], Verbs:["escalate"]}`))
      .toEqual({ account: 'system:serviceaccount:vp:scout', missing: ['escalate on pods (core)'] })
  })
})

describe('roleRefusalText', () => {
  it('says what aggregation needs', () => {
    expect(roleRefusalText('failed to create resource: clusterroles.rbac.authorization.k8s.io "x" is forbidden: must have cluster-admin privileges to use the aggregationRule'))
      .toBe('Refused: creating an aggregated ClusterRole needs full cluster admin permissions.')
  })

  it('tells a missing role from a missing namespace, as the server names it', () => {
    // As seen on k3s 1.35: the binding's resource, the role's name.
    expect(isRoleNotFound('failed to create resource: rolebindings.rbac.authorization.k8s.io "c175r-nope" not found', 'c175r-nope')).toBe(true)
    expect(isRoleNotFound('failed to create resource: clusterroles.rbac.authorization.k8s.io "nope" not found', 'nope')).toBe(true)
    expect(isRoleNotFound('roles.rbac.authorization.k8s.io "r" not found', 'r')).toBe(true)
    expect(isRoleNotFound('rolebindings.rbac.authorization.k8s.io "my-binding" not found', 'view')).toBe(false)
    expect(isRoleNotFound('failed to create resource: namespaces "gone" not found', 'gone')).toBe(false)
  })

  it('leaves other refusals as they are', () => {
    const webhook = 'admission webhook "policy.example.com" denied the request: no'
    expect(roleRefusalText(webhook)).toBe(webhook)
  })
})
