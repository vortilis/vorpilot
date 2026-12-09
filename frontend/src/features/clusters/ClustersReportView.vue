<script setup lang="ts">
/**
 * ClustersReportView — the Clusters report (Desktop, /clusters): every
 * cluster of the kubeconfig as a card, those with a problem first, with
 * search, an All / Problems / Reachable filter and grouping by provider or state (the
 * choice is kept in the browser, its groups fold). A card shows what the catalog and the
 * kubeconfig say at once and node facts read in the background for clusters
 * whose sign-in never asks (useClusterReportFacts); a click opens the cluster
 * page. Shown with no cluster selected: it lists the broken ones too.
 */
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import type { ClusterInfo } from '@/services/adapters/types'
import { RefreshCw, Search, FileX, ChevronDown, ChevronRight } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { CLUSTER_GROUP_BY_OPTIONS, groupRows, stateBucket, type ClusterGroupBy } from './lib/clusterGroups'
import ClusterProviderIcon from './components/ClusterProviderIcon.vue'
import ReportPageHeader from '@/features/reports/components/ReportPageHeader.vue'
import { useClustersStore } from '@/stores/clustersStore'
import { useKubeconfigView } from '@/features/kubeconfig/useKubeconfigView'
import { clusterLabel } from '@/lib/clusterDisplay'
import { contextsById, type ContextKubeconfig } from './lib/kubeconfigContexts'
import { diagnoseCluster, kubeconfigWarnings, signInKind } from './lib/clusterFixes'
import { currentPlatform, providerOf, useCommandContext } from './useClusterDiagnosis'
import { useClusterReportFacts } from './useClusterReportFacts'
import { useKubeconfigLoadProblem } from './useKubeconfigLoadProblem'
import ClusterCard from './components/ClusterCard.vue'

/** All; with a problem (or a kubeconfig warning); reachable (connected, degraded included). */
type Filter = 'all' | 'problems' | 'reachable'
const FILTERS: Filter[] = ['all', 'problems', 'reachable']
const FILTER_LABELS: Record<Filter, string> = { all: 'All', problems: 'Problems', reachable: 'Reachable' }

const router = useRouter()
const clustersStore = useClustersStore()
const { view, reload: reloadKubeconfig } = useKubeconfigView()
const { problem: loadProblem, noClusters } = useKubeconfigLoadProblem()
const commands = useCommandContext()
const platform = currentPlatform()

const query = ref('')
const filter = ref<Filter>('all')
const kubeById = computed(() => contextsById(view.value))

const GROUP_BY_KEY = 'vorp:clusters-group-by'
const GROUP_BY_LABELS: Record<ClusterGroupBy, string> = { none: 'None', provider: 'Provider', state: 'State' }
function savedGroupBy(): ClusterGroupBy {
  const saved = localStorage.getItem(GROUP_BY_KEY)
  return CLUSTER_GROUP_BY_OPTIONS.includes(saved as ClusterGroupBy) ? saved as ClusterGroupBy : 'none'
}
const groupBy = ref<ClusterGroupBy>(savedGroupBy())
/** Folded group keys; another grouping's keys mean nothing, so they go with it. */
const collapsed = ref(new Set<string>())
watch(groupBy, value => {
  localStorage.setItem(GROUP_BY_KEY, value)
  collapsed.value = new Set()
})
function toggleGroup(key: string): void {
  const next = new Set(collapsed.value)
  if (!next.delete(key)) next.add(key)
  collapsed.value = next
}

/** Dates expiries; moves once a minute, so rows are not rebuilt on every tick. */
const now = ref(Date.now())
let clock: ReturnType<typeof setInterval> | null = null
onMounted(() => { clock = setInterval(() => { now.value = Date.now() }, 60_000) })
onUnmounted(() => { if (clock) clearInterval(clock) })

function buildRow(cluster: ClusterInfo, kube: ContextKubeconfig | undefined, probing: boolean) {
  const provider = providerOf(cluster.context, cluster, kube)
  const problem = diagnoseCluster({
    cluster, probing, kube, provider, command: commands.value, platform, firstKubeconfigFile: commands.value.firstFile, now: now.value,
  })
  const warnings = kubeconfigWarnings(kube, now.value)
  const kind = signInKind(kube)
  return {
    cluster, kube, provider, problem, warnings, probing,
    bucket: stateBucket(cluster, problem),
    label: clusterLabel(cluster),
    // Until the model loads the kind is 'unknown': nothing is read in the background.
    asks: kind === 'interactive' || kind === 'unknown' || kind === 'auth-provider',
    hasProblem: (problem !== null && problem.kind !== 'checking') || warnings.length > 0,
  }
}
type Row = ReturnType<typeof buildRow>

// A WatchClusters event replaces one record: rows of the others are reused,
// so their cards do not render again. Keyed on the record object (WeakMap: a
// replaced record's row goes with it).
const rowCache = new WeakMap<ClusterInfo, { kube?: ContextKubeconfig; probing: boolean; key: unknown; now: number; row: Row }>()
const rows = computed(() => clustersStore.clusters.map(cluster => {
  const kube = kubeById.value.get(cluster.context)
  const probing = clustersStore.probing.has(cluster.context)
  const hit = rowCache.get(cluster)
  if (hit && hit.kube === kube && hit.probing === probing && hit.key === commands.value && hit.now === now.value) return hit.row
  const row = buildRow(cluster, kube, probing)
  rowCache.set(cluster, { kube, probing, key: commands.value, now: now.value, row })
  return row
}))

const byContext = computed(() => new Map(rows.value.map(row => [row.cluster.context, row])))
const { facts, observe, refresh: refreshFacts } = useClusterReportFacts(context => {
  const row = byContext.value.get(context)
  return !!row && view.value !== null && row.cluster.status === 'CLUSTER_STATUS_HEALTHY' && !row.asks
})

function passes(row: Row, which: Filter): boolean {
  if (which === 'problems') return row.hasProblem
  if (which === 'reachable') return row.bucket === 'connected'
  return true
}
const counts = computed(() => Object.fromEntries(FILTERS.map(f => [f, rows.value.filter(r => passes(r, f)).length])) as Record<Filter, number>)

const shown = computed(() => {
  const q = query.value.trim().toLowerCase()
  return rows.value
    .filter(r => passes(r, filter.value))
    .filter(r => !q || [r.label, r.cluster.context, r.cluster.server].some(v => v.toLowerCase().includes(q)))
    .sort((a, b) => Number(b.hasProblem) - Number(a.hasProblem) || a.label.localeCompare(b.label))
})

const groups = computed(() => groupRows(shown.value, groupBy.value))

function openPage(context: string): void {
  void router.push({ name: 'cluster-page', params: { context } })
}

function refresh(): void {
  refreshFacts()
  void reloadKubeconfig()
}
</script>

<template>
  <div class="flex h-full flex-col" data-testid="clusters-report">
    <ReportPageHeader title="Clusters" :subtitle="rows.length ? `${rows.length}` : undefined" :fallback-route="() => '/'">
      <template #actions>
        <Button size="sm" variant="ghost" data-testid="clusters-refresh" @click="refresh">
          <RefreshCw class="size-4" />
          Refresh
        </Button>
      </template>
    </ReportPageHeader>

    <div v-if="loadProblem && noClusters" class="mx-auto max-w-lg space-y-3 px-6 py-10 text-center" data-testid="clusters-load-problem">
      <FileX class="mx-auto size-10 text-status-warning" />
      <p class="text-base font-medium">The kubeconfig does not load</p>
      <p class="break-words font-mono text-xs text-muted-foreground">{{ loadProblem }}</p>
      <Button size="sm" variant="outline" @click="router.push('/kubeconfig')">Open the Kubeconfig page</Button>
    </div>
    <p v-else-if="rows.length === 0 && !clustersStore.isLive" class="px-6 py-6 text-sm text-muted-foreground">Loading clusters…</p>
    <div v-else-if="rows.length === 0" class="space-y-2 px-6 py-6" data-testid="clusters-empty">
      <p class="text-sm">No clusters in your kubeconfig.</p>
      <Button size="sm" variant="outline" @click="router.push('/kubeconfig')">Open the Kubeconfig page</Button>
    </div>

    <template v-else>
      <div class="flex flex-wrap items-center gap-3 border-b px-4 py-2">
        <div class="relative w-64">
          <Search class="pointer-events-none absolute left-2 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input v-model="query" class="h-8 pl-8" placeholder="Search clusters" data-testid="clusters-search" />
        </div>
        <div class="inline-flex rounded-md border p-0.5" role="group" aria-label="Show">
          <button
            v-for="option in FILTERS"
            :key="option"
            type="button"
            class="rounded-sm px-2.5 py-1 text-xs"
            :class="filter === option ? 'bg-accent font-medium' : 'text-muted-foreground hover:text-foreground'"
            :aria-pressed="filter === option"
            :data-testid="`clusters-filter-${option}`"
            @click="filter = option"
          >
            {{ FILTER_LABELS[option] }} {{ counts[option] }}
          </button>
        </div>
        <DropdownMenu>
          <DropdownMenuTrigger as-child>
            <Button variant="outline" size="sm" class="ml-auto" data-testid="clusters-group-by">
              Group by: {{ GROUP_BY_LABELS[groupBy] }}
              <ChevronDown class="ml-1 size-3.5" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuRadioGroup v-model="groupBy">
              <DropdownMenuRadioItem v-for="option in CLUSTER_GROUP_BY_OPTIONS" :key="option" :value="option">
                {{ GROUP_BY_LABELS[option] }}
              </DropdownMenuRadioItem>
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      <div class="flex-1 overflow-auto p-4">
        <p v-if="shown.length === 0" class="text-sm text-muted-foreground">No cluster matches.</p>
        <section v-for="group in groups" v-else :key="group.key" class="mb-5 last:mb-0" :data-testid="`clusters-group-${group.key}`">
          <button
            v-if="group.label"
            type="button"
            class="mb-2 flex items-center gap-2 text-sm font-medium"
            :aria-expanded="!collapsed.has(group.key)"
            @click="toggleGroup(group.key)"
          >
            <component :is="collapsed.has(group.key) ? ChevronRight : ChevronDown" class="size-4 text-muted-foreground" />
            <ClusterProviderIcon v-if="group.provider" :provider="group.provider" size="sm" />
            {{ group.label }}
            <span class="text-xs font-normal text-muted-foreground">{{ group.rows.length }}</span>
          </button>
          <div v-if="!collapsed.has(group.key)" class="grid gap-3 [grid-template-columns:repeat(auto-fill,minmax(24rem,1fr))]">
            <ClusterCard
              v-for="row in group.rows"
              :key="row.cluster.context"
              :cluster="row.cluster"
              :label="row.label"
              :kube="row.kube"
              :provider="row.provider"
              :problem="row.problem"
              :bucket="row.bucket"
              :warnings="row.warnings"
              :probing="row.probing"
              :asks="row.asks"
              :nodes="facts.get(row.cluster.context)"
              :observe="observe"
              @open="openPage"
            />
          </div>
        </section>
      </div>
    </template>
  </div>
</template>
