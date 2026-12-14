/**
 * yamlDelete.test.ts — extractResourceRefs' binding subjects: the
 * delete core keeps what a surviving binding names, so the subjects must come
 * out right for RoleBinding and ClusterRoleBinding alike.
 */
import { describe, it, expect } from 'vitest'
import { extractResourceRefs } from '../yamlDelete'

const isNamespaced = (rt: string) => !['namespaces', 'clusterrolebindings'].includes(rt)

describe('extractResourceRefs — bindingSubjects', () => {
  it('reads the subjects of a ClusterRoleBinding as written', () => {
    const yaml = `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: ops-bind
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin }
subjects:
  - kind: ServiceAccount
    name: sa
    namespace: tools
  - kind: Group
    name: ops
    apiGroup: rbac.authorization.k8s.io
`
    const { resources, bindingSubjects } = extractResourceRefs(yaml, 'c1', null, isNamespaced)
    expect(resources.map((r) => r.resourceType)).toEqual(['clusterrolebindings'])
    expect(bindingSubjects).toHaveLength(1)
    expect(bindingSubjects[0].ref.name).toBe('ops-bind')
    expect(bindingSubjects[0].subjects).toEqual([
      { kind: 'ServiceAccount', name: 'sa', namespace: 'tools' },
      { kind: 'Group', name: 'ops', namespace: undefined },
    ])
  })

  it('gives a RoleBinding\'s ServiceAccount subject without a namespace the binding\'s namespace', () => {
    const yaml = `apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: shell
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: edit }
subjects:
  - kind: ServiceAccount
    name: shell
`
    const { bindingSubjects } = extractResourceRefs(yaml, 'c1', 'team-a', isNamespaced)
    expect(bindingSubjects[0].ref.namespace).toBe('team-a')
    expect(bindingSubjects[0].subjects).toEqual([{ kind: 'ServiceAccount', name: 'shell', namespace: 'team-a' }])
  })

  it('yields no subjects for a malformed list and none for other kinds', () => {
    const yaml = `apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: broken
  namespace: ns
subjects: not-a-list
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: cm
  namespace: ns
`
    const { resources, bindingSubjects } = extractResourceRefs(yaml, 'c1', null, isNamespaced)
    expect(resources).toHaveLength(2)
    expect(bindingSubjects).toEqual([{ ref: resources[0], subjects: [] }])
  })
})

describe('extractResourceRefs — lists', () => {
  it('a List and a JSON array delete their items, the namespace injected as on deploy', () => {
    const yaml = [
      'apiVersion: v1',
      'kind: List',
      'items:',
      '- {apiVersion: v1, kind: ConfigMap, metadata: {name: a}}',
      '- {apiVersion: v1, kind: Namespace, metadata: {name: team-x}}',
      '---',
      '[{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"b","namespace":"other"}}]',
    ].join('\n')
    const { resources, invalidDocuments } = extractResourceRefs(yaml, 'c1', 'team-a', isNamespaced)
    expect(invalidDocuments).toEqual([])
    expect(resources.map((r) => `${r.resourceType}/${r.namespace ?? ''}/${r.name}`)).toEqual([
      'configmaps/team-a/a',
      'namespaces//team-x',
      'configmaps/other/b',
    ])
  })
})
