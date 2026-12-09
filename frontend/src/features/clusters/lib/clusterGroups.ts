/**
 * clusterGroups.ts — how the Clusters report sorts and groups its cards: the
 * state bucket of a cluster (also the colour of its card), and the groups by
 * provider or by state. Rows keep the order they come in (problems first,
 * then by name) inside every group.
 */
import type { ClusterInfo } from '@/services/adapters/types'
import type { ClusterProblem } from './clusterFixes'
import type { ProviderInfo } from './clusterProvider'

export type ClusterGroupBy = 'none' | 'provider' | 'state'
export const CLUSTER_GROUP_BY_OPTIONS: ClusterGroupBy[] = ['none', 'provider', 'state']

/** What a card's colour and the state groups say. */
export type StateBucket = 'failing' | 'sign-in' | 'connected' | 'checking'

const BUCKET_LABELS: Record<StateBucket, string> = {
  failing: 'Unreachable',
  'sign-in': 'Sign-in needed',
  connected: 'Connected',
  checking: 'Checking',
}
const BUCKET_ORDER: StateBucket[] = ['failing', 'sign-in', 'connected', 'checking']

export function stateBucket(cluster: ClusterInfo, problem: ClusterProblem | null): StateBucket {
  if (cluster.status === 'CLUSTER_STATUS_HEALTHY' || cluster.status === 'CLUSTER_STATUS_DEGRADED') return 'connected'
  switch (problem?.kind) {
    case 'failed':
    case 'no-answer': return 'failing'
    case 'sign-in-needed':
    case 'sign-in-expired':
    case 'connecting': return 'sign-in'
    default: return 'checking'
  }
}

export interface GroupableRow {
  provider: ProviderInfo
  bucket: StateBucket
}

export interface ClusterGroup<T> {
  key: string
  label: string
  rows: T[]
  /** The provider of a provider group, for its icon. */
  provider?: ProviderInfo
}

/** Groups in display order; one unnamed group for 'none'. */
export function groupRows<T extends GroupableRow>(rows: readonly T[], by: ClusterGroupBy): ClusterGroup<T>[] {
  if (by === 'none') return [{ key: 'all', label: '', rows: [...rows] }]
  const groups = new Map<string, ClusterGroup<T>>()
  for (const row of rows) {
    const key = by === 'provider' ? row.provider.id : row.bucket
    let group = groups.get(key)
    if (!group) {
      group = by === 'provider'
        ? { key, label: row.provider.label, rows: [], provider: row.provider }
        : { key, label: BUCKET_LABELS[row.bucket], rows: [] }
      groups.set(key, group)
    }
    group.rows.push(row)
  }
  const list = [...groups.values()]
  if (by === 'state') return list.sort((a, b) => BUCKET_ORDER.indexOf(a.key as StateBucket) - BUCKET_ORDER.indexOf(b.key as StateBucket))
  // Providers by name; plain "Kubernetes" (nothing recognised) last.
  return list.sort((a, b) => Number(a.key === 'kubernetes') - Number(b.key === 'kubernetes') || a.label.localeCompare(b.label))
}
