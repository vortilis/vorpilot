/**
 * clusterDisplay.test.ts — cluster labels and remote-cluster predicates.
 *
 * Fixtures deliberately give the direct cluster a kubeconfig `name` different
 * from its context: the label of a direct cluster must stay the context (the
 * display from before remote clusters), and only a remote cluster is labelled by `name`.
 */
import { describe, it, expect, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import type { ClusterInfo } from '@/services/adapters/types'

vi.mock('@/services/scoutClient', () => ({
  isWailsMode: false,
  useScoutClient: () => ({}),
}))

import {
  isRemoteCluster,
  clusterLabel,
  clusterDisplayName,
  isRemoteStatusUnknown,
  isRemoteDegraded,
  isRemoteHealthProblem,
  switchesWithoutProbe,
  switchableContextOptions,
  findTypedCluster,
  useClusterDisplayName,
} from '@/lib/clusterDisplay'
import { useClustersStore } from '@/stores/clustersStore'

const REMOTE_CTX = 'remote-0b6c1f5e-8a3d-4a52-9d2e-6f1e2c3b4a5d'

const DIRECT: ClusterInfo = {
  name: 'kind-cluster', server: 'https://prod:6443', context: 'prod',
  id: 'prod', provider: 'CLUSTER_PROVIDER_DIRECT', status: 'CLUSTER_STATUS_HEALTHY',
}
const LEGACY: ClusterInfo = {
  // older scout: no provider/id at all
  name: 'legacy-cluster', server: 'https://legacy:6443', context: 'legacy', status: 'CLUSTER_STATUS_UNKNOWN',
}
const REMOTE: ClusterInfo = {
  name: 'spoke-west', server: '', context: REMOTE_CTX, id: REMOTE_CTX,
  provider: 'CLUSTER_PROVIDER_REMOTE', phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_UNKNOWN',
}
const CATALOG = [DIRECT, LEGACY, REMOTE]

describe('clusterDisplay — labels',() => {
  it('isRemoteCluster reads only provider REMOTE; absent provider is DIRECT', () => {
    expect(isRemoteCluster(REMOTE)).toBe(true)
    expect(isRemoteCluster(DIRECT)).toBe(false)
    expect(isRemoteCluster(LEGACY)).toBe(false)
  })

  it('clusterLabel: remote → name, direct → context (not the kubeconfig name)', () => {
    expect(clusterLabel(REMOTE)).toBe('spoke-west')
    expect(clusterLabel(DIRECT)).toBe('prod')
    expect(clusterLabel(LEGACY)).toBe('legacy')
  })

  it('clusterLabel falls back to context for a remote cluster without a name', () => {
    expect(clusterLabel({ ...REMOTE, name: '' })).toBe(REMOTE_CTX)
  })

  it('clusterDisplayName: remote → name, direct → context, missing → context', () => {
    expect(clusterDisplayName(REMOTE_CTX, CATALOG)).toBe('spoke-west')
    expect(clusterDisplayName('prod', CATALOG)).toBe('prod')
    expect(clusterDisplayName('remote-gone', CATALOG)).toBe('remote-gone')
    expect(clusterDisplayName('prod', [])).toBe('prod')
  })

  it('useClusterDisplayName follows the clusters store', () => {
    setActivePinia(createPinia())
    const store = useClustersStore()
    const name = useClusterDisplayName()
    expect(name(REMOTE_CTX)).toBe(REMOTE_CTX)
    store.clusters = [...CATALOG]
    expect(name(REMOTE_CTX)).toBe('spoke-west')
    store.clusters = [{ ...REMOTE, name: 'spoke-renamed' }]
    expect(name(REMOTE_CTX)).toBe('spoke-renamed')
  })
})

describe('clusterDisplay — remote predicates',() => {
  it('isRemoteStatusUnknown only for a remote cluster in UNKNOWN', () => {
    expect(isRemoteStatusUnknown(REMOTE)).toBe(true)
    expect(isRemoteStatusUnknown(LEGACY)).toBe(false)
    expect(isRemoteStatusUnknown({ ...REMOTE, status: 'CLUSTER_STATUS_UNHEALTHY' })).toBe(false)
  })

  it('switchesWithoutProbe: HEALTHY or remote; direct non-HEALTHY still probes', () => {
    expect(switchesWithoutProbe(DIRECT)).toBe(true)
    expect(switchesWithoutProbe(REMOTE)).toBe(true)
    expect(switchesWithoutProbe(LEGACY)).toBe(false)
    for (const status of ['CLUSTER_STATUS_UNHEALTHY', 'CLUSTER_STATUS_UNVERIFIED'] as const) {
      expect(switchesWithoutProbe({ ...DIRECT, status })).toBe(false)
    }
    expect(switchesWithoutProbe({ ...REMOTE, status: 'CLUSTER_STATUS_DEGRADED' })).toBe(true)
  })
})

describe('clusterDisplay — remote health',() => {
  const degraded: ClusterInfo = { ...REMOTE, status: 'CLUSTER_STATUS_DEGRADED', reason: 'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE' }
  const unhealthy: ClusterInfo = { ...REMOTE, status: 'CLUSTER_STATUS_UNHEALTHY', reason: 'CLUSTER_STATUS_REASON_ACCESS_REVOKED' }

  it('isRemoteDegraded / isRemoteHealthProblem only for remote clusters', () => {
    expect(isRemoteDegraded(degraded)).toBe(true)
    expect(isRemoteDegraded(unhealthy)).toBe(false)
    expect(isRemoteHealthProblem(degraded)).toBe(true)
    expect(isRemoteHealthProblem(unhealthy)).toBe(true)
    expect(isRemoteHealthProblem(REMOTE)).toBe(false)
    expect(isRemoteHealthProblem({ ...REMOTE, status: 'CLUSTER_STATUS_HEALTHY' })).toBe(false)
    expect(isRemoteHealthProblem({ ...DIRECT, status: 'CLUSTER_STATUS_UNHEALTHY' })).toBe(false)
  })
  // Reason labels are pinned once, in remoteClusterStatus.test.ts.
})

describe('clusterDisplay — palette helpers',() => {
  it('switchableContextOptions keeps HEALTHY, UNVERIFIED and remote clusters', () => {
    const unverified: ClusterInfo = { ...DIRECT, context: 'locked', status: 'CLUSTER_STATUS_UNVERIFIED' }
    const broken: ClusterInfo = { ...DIRECT, context: 'broken', status: 'CLUSTER_STATUS_UNHEALTHY' }
    expect(switchableContextOptions([DIRECT, unverified, broken, LEGACY, REMOTE])).toEqual([
      { context: 'prod', label: 'prod' },
      { context: 'locked', label: 'locked' },
      { context: REMOTE_CTX, label: 'spoke-west' },
    ])
  })

  it('findTypedCluster: exact context first', () => {
    expect(findTypedCluster('prod', CATALOG)).toBe(DIRECT)
    expect(findTypedCluster(REMOTE_CTX, CATALOG)).toBe(REMOTE)
  })

  it('findTypedCluster: remote display name, case-insensitively', () => {
    expect(findTypedCluster('spoke-west', CATALOG)).toBe(REMOTE)
    expect(findTypedCluster('SPOKE-West', CATALOG)).toBe(REMOTE)
  })

  it('findTypedCluster does not resolve direct clusters by kubeconfig name', () => {
    expect(findTypedCluster('kind-cluster', CATALOG)).toBeUndefined()
  })

  it('findTypedCluster: an ambiguous display name resolves to nothing', () => {
    const twin: ClusterInfo = { ...REMOTE, context: 'remote-other', id: 'remote-other', name: 'SPOKE-WEST' }
    expect(findTypedCluster('spoke-west', [...CATALOG, twin])).toBeUndefined()
    // an exact context still wins over the ambiguity
    expect(findTypedCluster('remote-other', [...CATALOG, twin])).toBe(twin)
  })

  it('findTypedCluster: unknown argument → undefined', () => {
    expect(findTypedCluster('nope', CATALOG)).toBeUndefined()
  })
})
