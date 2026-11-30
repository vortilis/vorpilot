/**
 * useHelmUpdates — which releases of the table have a newer chart version in
 * the configured sources. Asks once per loaded table, about each distinct
 * chart, version and project (the server caches indexes and tag lists, and failures
 * for a while); nothing is asked when the deployment has no sources (a server
 * without the administrator's list makes no outbound request). A table
 * replaced or a view gone stops the call (gRPC-Web; a Wails call runs to its
 * end) and its late answer is dropped. While the table still fills its rows
 * in (`filling`), nothing is asked: the charts are known once it is done; the
 * last answer stays meanwhile, rows finding theirs by chart and version.
 */
import { computed, onScopeDispose, ref, shallowRef, watch, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import type { HelmChartRef, HelmChartUpdate, HelmReleaseSummary } from '@/services/adapters/types-helm'

/** The server's bound on charts per call. */
const MAX_CHARTS = 200

/**
 * One question per chart, version and project: two releases of a chart of the
 * same name and version may come from different projects (home, sources), and
 * the answer for one is not the other's.
 */
export function updateKey(chart: string, version: string, home = '', sources: string[] = []): string {
  return [`${chart}@${version}`, home, ...sources].join('\n')
}

function rowKey(row: HelmReleaseSummary): string {
  return updateKey(row.chart, row.chartVersion, row.chartHome ?? '', row.chartSources ?? [])
}

export function useHelmUpdates(releases: Ref<HelmReleaseSummary[]>, filling: Ref<boolean> = ref(false)) {
  const client = useScoutClient()
  const enabled = ref(false)
  const updates = shallowRef(new Map<string, HelmChartUpdate>())
  const errors = ref<string[]>([])
  const loading = ref(false)
  let request = 0
  let inFlight: AbortController | null = null
  onScopeDispose(() => inFlight?.abort())

  async function load(rows: HelmReleaseSummary[]) {
    if (!client.listHelmSources || !client.getHelmChartUpdates) return
    const mine = ++request
    inFlight?.abort()
    const controller = new AbortController()
    inFlight = controller
    const refs = new Map<string, HelmChartRef>()
    for (const row of rows) {
      if (row.chart && row.chartVersion) {
        refs.set(rowKey(row), {
          name: row.chart, version: row.chartVersion, home: row.chartHome ?? '', sources: row.chartSources ?? [],
        })
      }
    }
    try {
      const sources = await client.listHelmSources()
      if (mine !== request) return
      enabled.value = sources.outboundEnabled && sources.sources.length > 0
      if (!enabled.value || refs.size === 0) {
        updates.value = new Map()
        errors.value = []
        return
      }
      loading.value = true
      const asked = [...refs.entries()].slice(0, MAX_CHARTS)
      const result = await client.getHelmChartUpdates(asked.map(([, ref]) => ref), controller.signal)
      if (mine !== request) return
      // The answer keeps the order of the question.
      updates.value = new Map(result.updates.map((u, i) => [asked[i]?.[0] ?? updateKey(u.name, u.version), u]))
      errors.value = result.errors
    } catch (err) {
      if (mine !== request) return
      updates.value = new Map()
      errors.value = [String((err as Error)?.message ?? err)]
    } finally {
      if (mine === request) loading.value = false
    }
  }

  // The last answer stays until the next one: a chart and version are the
  // key, so a refreshed table's rows keep their update (and "Updates only"
  // its rows) while it fills in and while it is asked again.
  watch([releases, filling], ([rows, unfinished]) => {
    if (unfinished) {
      // An earlier table's question is moot; this one asks when it is done.
      request++
      inFlight?.abort()
      loading.value = false
      return
    }
    void load(rows)
  }, { immediate: true })

  function updateOf(row: HelmReleaseSummary): HelmChartUpdate | undefined {
    return updates.value.get(rowKey(row))
  }

  const outdatedCount = computed(() => [...updates.value.values()].filter(u => u.latest).length)

  return { enabled, loading, errors, updateOf, outdatedCount }
}
