/**
 * clusterLibs.test.ts — the small pure parts of the Clusters report: node
 * facts folded page by page, add-ons from API groups, the unavailable-body
 * rule, and the kubeconfig model seen per context.
 */
import { describe, expect, it } from 'vitest'
import type { ClusterInfo } from '@/services/adapters/types'
import { addNodes, byFrequency, emptyNodeFacts, kubeletSkew, minorOf } from '../lib/nodeFacts'
import { apiGroupFacts } from '../lib/addonGroups'
import { showsUnavailableBody } from '../lib/unavailableBody'
import { contextsById } from '../lib/kubeconfigContexts'
import { kubeconfigFixture } from '../../kubeconfig/__tests__/kubeconfigFixture'

function node(name: string, ready: boolean, fields: { arch?: string; region?: string; zone?: string; kubelet?: string; providerID?: string } = {}) {
  return {
    metadata: { name, labels: { 'topology.kubernetes.io/region': fields.region, 'topology.kubernetes.io/zone': fields.zone } },
    spec: { providerID: fields.providerID },
    status: {
      conditions: [{ type: 'Ready', status: ready ? 'True' : 'False' }],
      nodeInfo: { architecture: fields.arch ?? 'amd64', osImage: 'Ubuntu 24.04', containerRuntimeVersion: 'containerd://1.7.13-k3s1', kubeletVersion: fields.kubelet ?? 'v1.31.2' },
    },
  }
}

describe('nodeFacts', () => {
  it('folds pages into counters', () => {
    const facts = emptyNodeFacts()
    addNodes(facts, [node('a', true, { region: 'eu', zone: 'eu-a', providerID: 'gce://p/eu-a/a' }), node('b', false, { arch: 'arm64', region: 'eu', zone: 'eu-b' })])
    addNodes(facts, [node('c', true, { region: 'eu', zone: 'eu-a', kubelet: 'v1.27.9', providerID: 'aws:///eu-a/i-1' }), 'junk', null])
    expect(facts.total).toBe(3)
    expect(facts.ready).toBe(2)
    expect(facts.architectures).toEqual({ amd64: 2, arm64: 1 })
    expect(facts.runtimes).toEqual({ 'containerd 1.7.13': 3 })
    expect(byFrequency(facts.zones)).toEqual(['eu-a', 'eu-b'])
    expect(facts.clouds).toEqual({ 'Google Cloud': 1, AWS: 1 })
  })

  it('measures the kubelet skew in minor versions', () => {
    const facts = emptyNodeFacts()
    addNodes(facts, [node('a', true, { kubelet: 'v1.27.9' }), node('b', true, { kubelet: 'v1.31.2' })])
    expect(kubeletSkew('v1.31.4-gke.100', facts)).toBe(4)
    expect(kubeletSkew(undefined, facts)).toBeUndefined()
    expect(minorOf('v1.30.1+k3s1')).toBe(30)
  })
})

describe('apiGroupFacts', () => {
  it('recognises add-ons by exact group and by suffix, and lists the rest', () => {
    const groups = ['', 'apps', 'metrics.k8s.io', 'cert-manager.io', 'acme.cert-manager.io', 'source.toolkit.fluxcd.io',
      'networking.istio.io', 'gateway.networking.k8s.io', 'example.com'].map(name => ({ name, version: 'v1', resourceCount: 1 }))
    expect(apiGroupFacts(groups)).toEqual({
      addons: ['cert-manager', 'Flux', 'Gateway API', 'Istio'],
      metricsServer: true,
      otherGroups: ['example.com'],
    })
    expect(apiGroupFacts([]).metricsServer).toBe(false)
  })
})

describe('showsUnavailableBody', () => {
  const unhealthy: ClusterInfo = { name: 'c', context: 'c', server: '', status: 'CLUSTER_STATUS_UNHEALTHY', provider: 'CLUSTER_PROVIDER_DIRECT' }
  const base = { desktop: true, catalogLive: true, cluster: unhealthy, synced: false }

  it('shows for UNHEALTHY and UNVERIFIED with nothing synced', () => {
    expect(showsUnavailableBody(base)).toBe(true)
    expect(showsUnavailableBody({ ...base, cluster: { ...unhealthy, status: 'CLUSTER_STATUS_UNVERIFIED' } })).toBe(true)
  })

  it('does not show with frozen data, on the Server, before the catalog is live, for UNKNOWN or absent clusters', () => {
    expect(showsUnavailableBody({ ...base, synced: true })).toBe(false)
    expect(showsUnavailableBody({ ...base, desktop: false })).toBe(false)
    expect(showsUnavailableBody({ ...base, catalogLive: false })).toBe(false)
    expect(showsUnavailableBody({ ...base, cluster: { ...unhealthy, status: 'CLUSTER_STATUS_UNKNOWN' } })).toBe(false)
    expect(showsUnavailableBody({ ...base, cluster: undefined })).toBe(false)
    expect(showsUnavailableBody({ ...base, cluster: { ...unhealthy, provider: 'CLUSTER_PROVIDER_REMOTE' } })).toBe(false)
  })
})

describe('contextsById', () => {
  it('maps contexts in effect to their cluster, user and problems', () => {
    const byId = contextsById(kubeconfigFixture())
    expect([...byId.keys()].sort()).toEqual(['anon', 'prod', 'stage', 'twice'])
    expect(byId.get('twice')?.context.file).toBe('/home/u/.kube/config')
    expect(byId.get('prod')?.user?.exec?.interaction).toBe('interactive')
    expect(byId.get('prod')?.cluster?.id).toBe('cluster:1:prod')
    expect(byId.get('stage')?.user).toBeUndefined()
    expect(byId.get('stage')?.problems.map(p => p.code)).toEqual(['context-missing-user'])
    expect(contextsById(null).size).toBe(0)
  })
})
