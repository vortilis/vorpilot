/**
 * bindingKinds.test.ts — the RoleBinding and ClusterRoleBinding page's rules:
 * the new object (no namespace for a ClusterRoleBinding, explicit apiGroup),
 * the role kind switch dropping the name, the binding's name from the role
 * ("system:" dropped), a subject kind switch keeping the element with the
 * other kind's fields gone, the checks (roleRef, names, a ServiceAccount's
 * DNS name and namespace), the subject risks and the other-namespace note,
 * and the bound role: its risks in a RoleBinding (only what the namespace
 * gets, cluster-admin named for the namespace), what it does not grant (the
 * namespace itself and bind on ClusterRoles excepted), an aggregated role.
 */
import { describe, it, expect } from 'vitest'
import { reactive } from 'vue'
import { createDoc, type FormDoc } from '../formDoc'
import { itemId } from '../itemIds'
import { ruleOf, type Served } from '../rbacRules'
import {
  bindingChecks, bindingName, boundRoleRisks, initialBinding, isAnonymousSubject, namespaceHints, notGrantedInNamespace,
  roleFacts, setRoleRefKind, setSubjectKind, subjectNote, subjectRisk, subjectsOf, type RoleFacts,
} from '../bindingKinds'

const newDoc = (kind: 'RoleBinding' | 'ClusterRoleBinding' = 'RoleBinding'): FormDoc =>
  reactive(createDoc(initialBinding(kind, 'team-a'))) as FormDoc
const served: Served = (group, resource) => ({
  '/pods': { namespaced: true, verbs: ['get', 'list'] },
  '/nodes': { namespaced: false, verbs: ['get', 'list'] },
  '/namespaces': { namespaced: false, verbs: ['get', 'list', 'patch'] },
  'rbac.authorization.k8s.io/clusterroles': { namespaced: false, verbs: ['get', 'list'] },
} as Record<string, { namespaced: boolean; verbs: string[] }>)[`${group}/${resource}`] ?? null

const facts = (rules: Record<string, string[]>[], aggregated = false): RoleFacts => ({ rules: rules.map(ruleOf), aggregated })
const CLUSTER_ADMIN = facts([{ apiGroups: ['*'], resources: ['*'], verbs: ['*'] }, { nonResourceURLs: ['*'], verbs: ['*'] }])

describe('bindingKinds', () => {
  it('starts a RoleBinding in its namespace and a ClusterRoleBinding without one', () => {
    expect(initialBinding('RoleBinding', 'team-a')).toMatchObject({
      metadata: { namespace: 'team-a' }, roleRef: { apiGroup: 'rbac.authorization.k8s.io', kind: 'ClusterRole' },
      subjects: [{ kind: 'ServiceAccount', namespace: 'team-a' }],
    })
    expect(initialBinding('ClusterRoleBinding', '').metadata).toEqual({})
    expect(initialBinding('ClusterRoleBinding', '').subjects).toEqual([{ kind: 'ServiceAccount' }])
  })

  it('drops the role name when its kind changes', () => {
    const doc = newDoc()
    ;(doc.object.roleRef as Record<string, unknown>).name = 'view'
    setRoleRefKind(doc, 'Role')
    expect(doc.object.roleRef).toEqual({ apiGroup: 'rbac.authorization.k8s.io', kind: 'Role' })
  })

  it('names the binding after its role, without "system:"', () => {
    expect(bindingName('view')).toBe('view-binding')
    expect(bindingName('system:aggregate-to-view')).toBe('aggregate-to-view-binding')
  })

  it('switches a subject’s kind in place, the other kind’s fields gone', () => {
    const doc = newDoc()
    const element = (doc.object.subjects as object[])[0]
    const id = itemId(element)
    ;(element as Record<string, unknown>).name = 'robot'
    setSubjectKind(doc, 0, 'Group', 'team-a')
    expect(doc.object.subjects).toEqual([{ kind: 'Group', apiGroup: 'rbac.authorization.k8s.io' }])
    expect(itemId((doc.object.subjects as object[])[0])).toBe(id)
    setSubjectKind(doc, 0, 'ServiceAccount', 'team-b')
    expect(doc.object.subjects).toEqual([{ kind: 'ServiceAccount', namespace: 'team-b' }])
  })

  it('checks the role, the names, a ServiceAccount’s name and its namespace in a ClusterRoleBinding', () => {
    const doc = newDoc('ClusterRoleBinding')
    doc.object.subjects = [{ kind: 'ServiceAccount', name: 'Robot' }, { kind: 'User', apiGroup: 'rbac.authorization.k8s.io' }]
    expect(bindingChecks(doc, 'ClusterRoleBinding')).toEqual({
      'roleRef.name': 'Required',
      'subjects[0].name': expect.stringContaining('Lowercase'),
      'subjects[0].namespace': 'Required',
      'subjects[1].name': 'Required',
    })
    const rb = newDoc()
    ;(rb.object.roleRef as Record<string, unknown>).name = 'system:view'
    rb.object.subjects = [{ kind: 'ServiceAccount', name: 'robot' }, { kind: 'User', name: 'Jane Doe' }]
    expect(bindingChecks(rb, 'RoleBinding')).toEqual({})
  })

  it('says whom wide subjects stand for, and which need no sign-in', () => {
    const subjects = subjectsOf({ subjects: [
      { kind: 'Group', name: 'system:authenticated' }, { kind: 'Group', name: 'system:unauthenticated' },
      { kind: 'User', name: 'system:anonymous' }, { kind: 'Group', name: 'system:serviceaccounts' },
      { kind: 'Group', name: 'system:serviceaccounts:team-a' }, { kind: 'User', name: 'jane' },
    ] })
    expect(subjects.map(subjectRisk).map(risk => risk?.text ?? null)).toEqual([
      'Everyone who can sign in, every ServiceAccount included', 'Anyone who can reach the API server',
      'Anyone who can reach the API server', 'Every ServiceAccount, so every pod', 'Every ServiceAccount of team-a, so every pod there',
      null,
    ])
    expect(subjects.map(isAnonymousSubject)).toEqual([false, true, true, false, false, false])
  })

  it('notes a ServiceAccount of another namespace in a RoleBinding', () => {
    const [subject] = subjectsOf({ subjects: [{ kind: 'ServiceAccount', name: 'robot', namespace: 'ci' }] })
    expect(subjectNote(subject, 'RoleBinding', 'team-a')).toBe('ci/robot gets these permissions in team-a')
    expect(subjectNote(subject, 'ClusterRoleBinding', '')).toBeNull()
    expect(subjectNote(subject, 'RoleBinding', 'ci')).toBeNull()
  })

  it('reads a role’s rules and whether it is aggregated', () => {
    expect(roleFacts({ rules: [{ verbs: ['get'] }], aggregationRule: { clusterRoleSelectors: [] } }))
      .toEqual({ rules: [ruleOf({ verbs: ['get'] })], aggregated: true })
  })

  it('counts in a RoleBinding only what the namespace gets; cluster-admin is full control of it', () => {
    expect(boundRoleRisks(CLUSTER_ADMIN, 'RoleBinding', served)[0]).toEqual({ severity: 1, text: 'Full control of this namespace, its permissions included' })
    expect(boundRoleRisks(CLUSTER_ADMIN, 'ClusterRoleBinding', served)[0]).toEqual({ severity: 1, text: 'Full control of these resources' })
    // Everything of one group is not the namespace's full control.
    const apps = facts([{ apiGroups: ['apps'], resources: ['*'], verbs: ['*'] }])
    expect(boundRoleRisks(apps, 'RoleBinding', served)[0]).toEqual({ severity: 1, text: 'Full control of these resources' })
    const impersonate = facts([{ apiGroups: [''], resources: ['users'], verbs: ['impersonate'] }])
    expect(boundRoleRisks(impersonate, 'RoleBinding', served)).toEqual([])
    expect(boundRoleRisks(impersonate, 'ClusterRoleBinding', served).map(r => r.text)).toEqual(['Lets the holder raise their own permissions'])
    expect(boundRoleRisks(facts([], true), 'ClusterRoleBinding', served)).toEqual([{ severity: 3, text: 'Grows when other ClusterRoles join it' }])
  })

  it('lists what a RoleBinding does not grant of a ClusterRole; namespaces and bind are not in it', () => {
    const view = facts([
      { apiGroups: [''], resources: ['pods', 'nodes', 'namespaces'], verbs: ['get', 'list'] },
      { apiGroups: ['rbac.authorization.k8s.io'], resources: ['clusterroles'], verbs: ['bind'] },
      { nonResourceURLs: ['/metrics', '/healthz'], verbs: ['get'] },
    ])
    expect(notGrantedInNamespace(view, served)).toEqual([
      "nodes is cluster-wide: a RoleBinding can't grant it",
      'list on namespaces is cluster-wide',
      'Non-resource URLs (/metrics, /healthz) are not granted by a RoleBinding',
    ])
    expect(namespaceHints(view, served)).toEqual([
      'Applies to this namespace itself (get, update, patch, delete)', 'Lets the holder bind these ClusterRoles in this namespace',
    ])
  })
})
