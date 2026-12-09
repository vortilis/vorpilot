/**
 * clusterGroups.test.ts — the Clusters report's state buckets and groups:
 * a bucket per cluster state, groups by provider (by name, plain Kubernetes
 * last) and by state (failing first), rows keeping their order inside.
 */
import { describe, expect, it } from 'vitest'
import type { ClusterInfo } from '@/services/adapters/types'
import { groupRows, stateBucket, type StateBucket } from '../lib/clusterGroups'
import { detectProvider } from '../lib/clusterProvider'

const cluster = (status: ClusterInfo['status']): ClusterInfo => ({ name: 'c', context: 'c', server: '', status })
const problem = (kind: 'failed' | 'no-answer' | 'sign-in-needed' | 'sign-in-expired' | 'connecting' | 'checking') =>
  ({ kind, title: '', cause: '', steps: [], signIn: false })

describe('stateBucket', () => {
  it('reads the state of a cluster', () => {
    expect(stateBucket(cluster('CLUSTER_STATUS_HEALTHY'), null)).toBe('connected')
    expect(stateBucket(cluster('CLUSTER_STATUS_DEGRADED'), null)).toBe('connected')
    expect(stateBucket(cluster('CLUSTER_STATUS_UNHEALTHY'), problem('failed'))).toBe('failing')
    expect(stateBucket(cluster('CLUSTER_STATUS_UNHEALTHY'), problem('no-answer'))).toBe('failing')
    expect(stateBucket(cluster('CLUSTER_STATUS_UNHEALTHY'), problem('sign-in-expired'))).toBe('sign-in')
    expect(stateBucket(cluster('CLUSTER_STATUS_UNVERIFIED'), problem('connecting'))).toBe('sign-in')
    expect(stateBucket(cluster('CLUSTER_STATUS_UNKNOWN'), problem('checking'))).toBe('checking')
  })
})

describe('groupRows', () => {
  const row = (context: string, bucket: StateBucket) => ({ context, bucket, provider: detectProvider({ context }) })
  const rows = [row('gke_p_l_a', 'failing'), row('lab', 'connected'), row('k3d-dev', 'connected'), row('gke_p_l_b', 'connected'), row('kind-x', 'sign-in')]

  it('keeps one unnamed group without grouping', () => {
    expect(groupRows(rows, 'none')).toEqual([{ key: 'all', label: '', rows }])
  })

  it('groups by provider by name, plain Kubernetes last, rows in their order', () => {
    const groups = groupRows(rows, 'provider')
    expect(groups.map(g => g.label)).toEqual(['Google Kubernetes Engine', 'k3d', 'kind', 'Kubernetes'])
    expect(groups[0].rows.map(r => r.context)).toEqual(['gke_p_l_a', 'gke_p_l_b'])
    expect(groups[0].provider?.id).toBe('gke')
  })

  it('groups by state, failing first', () => {
    expect(groupRows(rows, 'state').map(g => [g.label, g.rows.length])).toEqual([
      ['Unreachable', 1], ['Sign-in needed', 1], ['Connected', 3],
    ])
  })
})
