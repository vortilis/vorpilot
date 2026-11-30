/**
 * useHelmReleases — the Helm releases table of one cluster, of one namespace
 * or of all ('' — the report's ?ns= names it): Scout lists and reads only that
 * namespace's releases, so a cluster of thousands narrows on the server, not in
 * the table. Loads on demand (open, Refresh, a cluster or namespace change)
 * and classifies a failure (access denied is its own state). The search and
 * status filter stay across a namespace change and are cleared for another
 * cluster. The data lives as long as the view: nothing goes to the cluster
 * cache. A late answer for a cluster or namespace the view has left, for a
 * load Refresh replaced or for a view gone is dropped, and nothing more is
 * asked for it.
 *
 * Two steps, so a namespace with many releases shows its table at once: the
 * list from the release Secrets' labels (name, namespace, revision, status,
 * time), then each latest revision read in full — chart, versions, description
 * — in chunks, the rows under the filter at that moment first, `filling` while
 * it lasts. A row a chunk could not read keeps its labels and counts as
 * unreadable. A Scout that answers the list in full (an earlier version: it
 * says so by not echoing labelsOnly) is not asked again; one without the
 * second call (an earlier replica met during an upgrade) gets one full list.
 * Refresh keeps the rows and `filling` as they are until its list arrives.
 * `listedAt` changes when a list lands (not on each chunk): the set of rows
 * changed.
 */
import { computed, onScopeDispose, ref, shallowRef, watch, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import {
  helmErrorKind, helmErrorMessage, helmUnimplemented,
  type HelmErrorKind, type HelmReleaseList, type HelmReleaseSummary,
} from '@/services/adapters/types-helm'
import { distinctStatuses, filterReleases, type HelmFilter } from './helmView'

export interface HelmLoadError {
  kind: HelmErrorKind
  message: string
}

/** Releases per GetHelmReleaseSummaries call (the server takes at most 50). */
export const SUMMARY_CHUNK = 20
/**
 * Calls in flight at once. Scout reads a call's releases 8 at a time under
 * client-go's request rate limit, which starts afresh with every call: two
 * calls read about four times faster than one list did, the same GETs in all.
 */
export const SUMMARY_CONCURRENCY = 2

function releaseKey(row: { namespace: string; name: string }): string {
  return `${row.namespace}/${row.name}`
}

/** row with what a read of its record found; empty fields keep the labels' values. */
function merged(row: HelmReleaseSummary, read: HelmReleaseSummary): HelmReleaseSummary {
  return {
    ...row,
    status: read.status || row.status,
    updated: read.updated || row.updated,
    chart: read.chart,
    chartVersion: read.chartVersion,
    appVersion: read.appVersion,
    description: read.description,
    chartHome: read.chartHome,
    chartSources: read.chartSources,
  }
}

const emptyFilter = (): HelmFilter => ({ search: '', status: '' })

export function useHelmReleases(clusterId: Ref<string>, namespace: Ref<string> = ref('')) {
  const client = useScoutClient()
  const data = shallowRef<HelmReleaseList | null>(null)
  const loading = ref(false)
  const filling = ref(false)
  /** Bumped each time a list lands. */
  const listedAt = ref(0)
  /** Keys of the rows still waiting for their record. */
  const pending = shallowRef(new Set<string>())
  const error = ref<HelmLoadError | null>(null)
  const filter = ref<HelmFilter>(emptyFilter())
  let request = 0
  let inFlight: AbortController | null = null
  onScopeDispose(() => {
    request++ // a fill under way stops with the view (a Wails call ignores the signal)
    inFlight?.abort()
  })

  async function load(): Promise<void> {
    const cluster = clusterId.value
    if (!cluster || !client.listHelmReleases) return
    const mine = ++request
    inFlight?.abort()
    const controller = new AbortController()
    inFlight = controller
    loading.value = true
    error.value = null
    const ns = namespace.value
    try {
      const twoSteps = !!client.getHelmReleaseSummaries
      const result = await client.listHelmReleases(cluster, ns, twoSteps)
      if (mine !== request) return
      const toRead = twoSteps && result.labelsOnly ? result.releases : []
      // Before the rows: a watcher of the table sees them as still filling.
      pending.value = new Set()
      filling.value = toRead.length > 0
      data.value = result
      listedAt.value++
      if (toRead.length > 0) void fill(cluster, ns, toRead, mine, controller.signal)
    } catch (err) {
      if (mine !== request) return
      pending.value = new Set()
      filling.value = false
      data.value = null
      error.value = { kind: helmErrorKind(err), message: helmErrorMessage(err) }
    } finally {
      if (mine === request) loading.value = false
    }
  }

  /** Reads the records of rows, the ones the filter shows first, into the table. */
  async function fill(cluster: string, ns: string, rows: HelmReleaseSummary[], mine: number, signal: AbortSignal): Promise<void> {
    const shown = new Set(filterReleases(rows, filter.value).map(releaseKey))
    const ordered = [...rows.filter(row => shown.has(releaseKey(row))), ...rows.filter(row => !shown.has(releaseKey(row)))]
    pending.value = new Set(ordered.map(releaseKey))
    const chunks: HelmReleaseSummary[][] = []
    for (let i = 0; i < ordered.length; i += SUMMARY_CHUNK) chunks.push(ordered.slice(i, i + SUMMARY_CHUNK))
    let next = 0
    let fallback = false
    const current = () => mine === request && !signal.aborted

    const worker = async (): Promise<void> => {
      while (next < chunks.length && !fallback && current()) {
        const chunk = chunks[next++]
        let read: HelmReleaseSummary[] = []
        let unreadable = 0
        try {
          const resp = await client.getHelmReleaseSummaries!(cluster, chunk.map(row => ({
            namespace: row.namespace, name: row.name, revision: row.revision,
          })), signal)
          read = resp.releases
          unreadable = resp.unreadable
        } catch (err) {
          if (!current()) return
          if (helmUnimplemented(err)) {
            fallback = true
            return
          }
          read = []
          unreadable = 0 // every row of the chunk is missing below
        }
        if (!current()) return
        apply(chunk, read, unreadable)
      }
    }

    await Promise.all(Array.from({ length: Math.min(SUMMARY_CONCURRENCY, chunks.length) }, worker))
    if (!current()) return
    if (fallback) {
      await fullList(cluster, ns, mine)
      return
    }
    filling.value = false
  }

  /**
   * Puts one chunk's answer into the table: unreadable as Scout counted it,
   * plus any row the answer left out (they stay on their labels).
   */
  function apply(chunk: HelmReleaseSummary[], read: HelmReleaseSummary[], unreadable: number): void {
    const current = data.value
    if (!current) return
    const byKey = new Map(read.map(row => [releaseKey(row), row]))
    const done = new Set(chunk.map(releaseKey))
    const missing = chunk.filter(row => !byKey.has(releaseKey(row))).length
    data.value = {
      ...current,
      releases: current.releases.map(row => {
        const found = done.has(releaseKey(row)) ? byKey.get(releaseKey(row)) : undefined
        return found ? merged(row, found) : row
      }),
      unreadable: current.unreadable + unreadable + missing,
    }
    const left = new Set(pending.value)
    for (const key of done) left.delete(key)
    pending.value = left
  }

  /** One full list: Scout does not know the second step. */
  async function fullList(cluster: string, ns: string, mine: number): Promise<void> {
    try {
      const result = await client.listHelmReleases!(cluster, ns, false)
      if (mine !== request) return
      data.value = result
      listedAt.value++
    } catch {
      // The labels stay; the rows not read count as unreadable.
      if (mine !== request || !data.value) return
      data.value = { ...data.value, unreadable: data.value.unreadable + pending.value.size }
    } finally {
      if (mine === request) {
        pending.value = new Set()
        filling.value = false
      }
    }
  }

  // Another cluster starts with a clean filter; another namespace keeps the
  // search and the status. Either shows nothing of the previous list.
  watch([clusterId, namespace], ([cluster], [previousCluster]) => {
    data.value = null
    if (cluster !== previousCluster) filter.value = emptyFilter()
    void load()
  }, { immediate: true })

  const releases = computed(() => data.value?.releases ?? [])
  const rows = computed(() => filterReleases(releases.value, filter.value))
  const statuses = computed(() => distinctStatuses(releases.value))

  /** Whether row still waits for its record (its chart columns are not known yet). */
  function isPending(row: HelmReleaseSummary): boolean {
    return pending.value.has(releaseKey(row))
  }

  return { data, loading, filling, listedAt, error, filter, releases, rows, statuses, load, isPending }
}
