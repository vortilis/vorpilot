/**
 * useHelmNamespaces — the namespace picker of the Helm releases report: "All
 * namespaces", the namespaces that hold releases with how many, and the chosen
 * one (any namespace is reached through the sidebar's searchable selector,
 * which sets the same ?ns=). The counts come from the table when it lists
 * every namespace; with one namespace chosen, from one labels-only list of the
 * whole cluster (no record is read), asked once per cluster — after the
 * namespace's own list, and only of a Scout that answers labels-only lists
 * (an earlier one would read every record to answer) — and the chosen
 * namespace's own count from its table. A user who may read Secrets in only
 * some namespaces is counted in those alone. Counts are taken when a list
 * lands, not on each chunk the table fills in.
 */
import { computed, onScopeDispose, shallowRef, watch, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import type { HelmReleaseList, HelmReleaseSummary } from '@/services/adapters/types-helm'
import type { HelmPickerOption } from './HelmPicker.vue'

function countOf(rows: HelmReleaseSummary[]): Map<string, number> {
  const counts = new Map<string, number>()
  for (const row of rows) counts.set(row.namespace, (counts.get(row.namespace) ?? 0) + 1)
  return counts
}

export function useHelmNamespaces(
  clusterId: Ref<string>, namespace: Ref<string>, data: Ref<HelmReleaseList | null>, listedAt: Ref<number>,
) {
  const client = useScoutClient()
  /** Releases per namespace across the cluster, for the cluster they were counted in. */
  const counted = shallowRef<{ cluster: string; counts: Map<string, number> } | null>(null)
  /** The chosen namespace's count from its own table. */
  const own = shallowRef<{ cluster: string; namespace: string; count: number } | null>(null)
  /** The clusters a count list was asked of: once each, answered or not. */
  const asked = new Set<string>()
  let alive = true
  onScopeDispose(() => { alive = false })

  async function countCluster(cluster: string): Promise<void> {
    asked.add(cluster)
    try {
      const all = await client.listHelmReleases!(cluster, '', true)
      // Dropped for a cluster the view has left, and under the fresher counts a
      // table of every namespace may have taken meanwhile.
      if (!alive || cluster !== clusterId.value || counted.value?.cluster === cluster) return
      counted.value = { cluster, counts: countOf(all.releases) }
    } catch {
      // The picker still lists the chosen namespace and "All namespaces".
    }
  }

  watch(listedAt, () => {
    const list = data.value
    const cluster = clusterId.value
    if (!list || !cluster) return
    if (!namespace.value) {
      counted.value = { cluster, counts: countOf(list.releases) }
      return
    }
    own.value = { cluster, namespace: namespace.value, count: list.releases.length }
    if (counted.value?.cluster !== cluster && !asked.has(cluster) && list.labelsOnly && client.listHelmReleases) {
      void countCluster(cluster)
    }
  })

  const options = computed<HelmPickerOption[]>(() => {
    const cluster = clusterId.value
    const counts = new Map(counted.value?.cluster === cluster ? counted.value.counts : [])
    if (own.value?.cluster === cluster) counts.set(own.value.namespace, own.value.count)
    if (namespace.value && !counts.has(namespace.value)) counts.set(namespace.value, 0)
    return [
      { value: '', label: 'All namespaces' },
      ...[...counts.entries()]
        .filter(([name, count]) => count > 0 || name === namespace.value)
        .sort(([a], [b]) => a.localeCompare(b))
        .map(([name, count]) => ({ value: name, label: name, hint: count ? String(count) : '' })),
    ]
  })

  return { options }
}
