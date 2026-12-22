/**
 * createTargets.test.ts — what is created where: which kinds people create by
 * hand (create and get, not one the cluster creates itself), the page each
 * kind gets (its own form under its stable version, the generic page
 * otherwise), the create page's address by the kind's key — the key spelled
 * as discovery spells it — and where the page leaves for.
 */
import { describe, expect, it } from 'vitest'
import { buildResourceKey } from '@/stores/discoveryStore'
import { createPageLocation, createTargetOf, isCreatable, leaveLocation, pageKindFor, resourceKeyOf } from '../createTargets'

describe('which kinds are created by hand', () => {
  it('takes create and get, and leaves out what the cluster creates itself', () => {
    expect(isCreatable({ group: '', name: 'resourcequotas', verbs: ['create', 'get', 'list'] })).toBe(true)
    expect(isCreatable({ group: 'example.com', name: 'widgets', verbs: ['create', 'get'] })).toBe(true)
    // Only ever created: the reviews, core bindings; and a kind people create but cannot read back.
    expect(isCreatable({ group: 'authentication.k8s.io', name: 'tokenreviews', verbs: ['create'] })).toBe(false)
    expect(isCreatable({ group: '', name: 'bindings', verbs: ['create'] })).toBe(false)
    expect(isCreatable({ group: 'project.openshift.io', name: 'projectrequests', verbs: ['create', 'list'] })).toBe(false)
    expect(isCreatable({ group: '', name: 'nodes', verbs: ['create', 'get', 'list'] })).toBe(false)
    expect(isCreatable({ group: 'events.k8s.io', name: 'events', verbs: ['create', 'get'] })).toBe(false)
    expect(isCreatable({ group: '', name: 'configmaps', verbs: ['get', 'list'] })).toBe(false)
  })

  it('builds the target from a discovered resource', () => {
    expect(createTargetOf({ group: 'apps', version: 'v1', kind: 'Deployment', namespaced: true, name: 'deployments' }))
      .toEqual({ group: 'apps', version: 'v1', kind: 'Deployment', namespaced: true, resource: 'deployments' })
  })
})

describe('the page a kind gets', () => {
  it('serves its own form under the stable versions; any other kind or version gets the generic page', () => {
    expect(pageKindFor({ group: 'apps', version: 'v1', kind: 'Deployment' })).toMatchObject({ family: 'workload' })
    expect(pageKindFor({ group: '', version: 'v1', kind: 'ConfigMap' })).toEqual({ family: 'data', name: 'ConfigMap' })
    expect(pageKindFor({ group: '', version: 'v1', kind: 'Secret' })).toEqual({ family: 'data', name: 'Secret' })
    expect(pageKindFor({ group: '', version: 'v1', kind: 'Service' })).toEqual({ family: 'network', name: 'Service' })
    expect(pageKindFor({ group: 'networking.k8s.io', version: 'v1', kind: 'Ingress' })).toEqual({ family: 'network', name: 'Ingress' })
    expect(pageKindFor({ group: '', version: 'v1', kind: 'PersistentVolumeClaim' })).toEqual({ family: 'storage', name: 'PersistentVolumeClaim' })
    expect(pageKindFor({ group: 'autoscaling', version: 'v2', kind: 'HorizontalPodAutoscaler' }))
      .toEqual({ family: 'scaling', name: 'HorizontalPodAutoscaler' })
    expect(pageKindFor({ group: 'networking.k8s.io', version: 'v1', kind: 'NetworkPolicy' })).toEqual({ family: 'network', name: 'NetworkPolicy' })
    expect(pageKindFor({ group: 'policy', version: 'v1', kind: 'PodDisruptionBudget' })).toEqual({ family: 'scaling', name: 'PodDisruptionBudget' })
    expect(pageKindFor({ group: 'rbac.authorization.k8s.io', version: 'v1', kind: 'Role' })).toEqual({ family: 'access', name: 'Role' })
    expect(pageKindFor({ group: 'rbac.authorization.k8s.io', version: 'v1', kind: 'ClusterRole' })).toEqual({ family: 'access', name: 'ClusterRole' })
    expect(pageKindFor({ group: 'rbac.authorization.k8s.io', version: 'v1', kind: 'RoleBinding' })).toEqual({ family: 'access', name: 'RoleBinding' })
    expect(pageKindFor({ group: 'rbac.authorization.k8s.io', version: 'v1', kind: 'ClusterRoleBinding' }))
      .toEqual({ family: 'access', name: 'ClusterRoleBinding' })
    expect(pageKindFor({ group: '', version: 'v1', kind: 'ServiceAccount' })).toEqual({ family: 'access', name: 'ServiceAccount' })
    expect(pageKindFor({ group: 'storage.k8s.io', version: 'v1', kind: 'StorageClass' })).toEqual({ family: 'storage', name: 'StorageClass' })
    for (const kind of ['Namespace', 'ResourceQuota', 'LimitRange']) {
      expect(pageKindFor({ group: '', version: 'v1', kind })).toEqual({ family: 'tenancy', name: kind })
    }

    const generic = { family: 'generic' }
    expect(pageKindFor({ group: '', version: 'v2', kind: 'ConfigMap' })).toEqual(generic)
    expect(pageKindFor({ group: 'example.com', version: 'v1', kind: 'Secret' })).toEqual(generic)
    expect(pageKindFor({ group: 'extensions', version: 'v1beta1', kind: 'Ingress' })).toEqual(generic)
    expect(pageKindFor({ group: 'autoscaling', version: 'v1', kind: 'HorizontalPodAutoscaler' })).toEqual(generic)
    expect(pageKindFor({ group: 'policy', version: 'v1beta1', kind: 'PodDisruptionBudget' })).toEqual(generic)
    expect(pageKindFor({ group: 'example.com', version: 'v1', kind: 'Role' })).toEqual(generic)
    expect(pageKindFor({ group: '', version: 'v1', kind: 'toString' })).toEqual(generic)
    expect(pageKindFor({ group: '', version: 'v1', kind: 'PodTemplate' })).toEqual(generic)
    expect(pageKindFor({ group: 'storage.k8s.io', version: 'v1beta1', kind: 'StorageClass' })).toEqual(generic)
    expect(pageKindFor({ group: 'apps', version: 'v1beta2', kind: 'Deployment' })).toEqual(generic)
  })
})

describe('the create page address', () => {
  it('spells the kind’s key as discovery and the tables do', () => {
    for (const [group, resource] of [['', 'pods'], ['apps', 'deployments'], ['cert-manager.io', 'certificates']]) {
      expect(resourceKeyOf({ group, resource })).toBe(buildResourceKey(group, resource))
    }
  })

  it('names the kind by its key and starts in a namespace when one is given', () => {
    expect(createPageLocation('my cluster', { group: 'apps', resource: 'deployments' }, 'team-a'))
      .toEqual({ path: '/c/my%20cluster/create/apps.deployments', query: { ns: 'team-a' } })
    expect(createPageLocation('prod', { group: '', resource: 'namespaces' }, null)).toEqual({ path: '/c/prod/create/namespaces' })
  })

  it('leaves for a list or, with none, the cluster’s start page, keeping the namespace', () => {
    expect(leaveLocation('prod', 'a.example.com.widgets', 'team-a'))
      .toEqual({ path: '/c/prod/a.example.com.widgets', query: { ns: 'team-a' } })
    expect(leaveLocation('prod', null, 'team-a')).toEqual({ path: '/c/prod', query: { ns: 'team-a' } })
    expect(leaveLocation('prod', 'namespaces', null)).toEqual({ path: '/c/prod/namespaces' })
  })
})
