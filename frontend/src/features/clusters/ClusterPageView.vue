<script setup lang="ts">
/**
 * ClusterPageView — the page of one cluster (Desktop, /clusters/:context):
 * what the kubeconfig says of it (identity, connection, sign-in), what is
 * wrong and how to fix it when it does not serve (with a sign-in through the
 * cloud's CLI when it can, ClusterCloudSignIn), what it says of itself when
 * it does (nodes, location, age, add-ons, access — unary reads), and its
 * reports.
 *
 * The page does not select the cluster: its parameter is `context`, not
 * `cluster`, so the router's context sync, the cluster banners and the
 * cluster keys leave it alone, and nothing subscribes. The catalog rule
 * (useCatalogMembership) knows this route: a cluster that leaves the
 * catalog leaves its page after the grace; meanwhile the page says it is
 * not in the kubeconfig. "Last check" is a unary ListClusters read — a
 * streamed record carries the time of its last change instead.
 */
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { RefreshCw, ExternalLink, Shield, Package, Activity, Cable } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import ReportPageHeader from '@/features/reports/components/ReportPageHeader.vue'
import { useClustersStore } from '@/stores/clustersStore'
import { buildClusterPath } from '@/stores/contextStore'
import { useScoutClient } from '@/services/scoutClient'
import { useOpenCluster } from '@/composables/useOpenCluster'
import { useAppEdition } from '@/composables/useAppEdition'
import { useKubeconfigView } from '@/features/kubeconfig/useKubeconfigView'
import { clusterLabel } from '@/lib/clusterDisplay'
import { contextsById } from './lib/kubeconfigContexts'
import { useClusterDiagnosis } from './useClusterDiagnosis'
import { useClusterPageFacts } from './useClusterPageFacts'
import { refreshCloudIdentity, useCloudSignInState } from './useCloudContextSignIn'
import ClusterCloudSignIn from './components/ClusterCloudSignIn.vue'
import ClusterProblemBlock from './components/ClusterProblemBlock.vue'
import ClusterIdentityBlock from './components/ClusterIdentityBlock.vue'
import ClusterLiveFacts from './components/ClusterLiveFacts.vue'
import ClusterProviderIcon from './components/ClusterProviderIcon.vue'
import ClusterStatusBadge from './components/ClusterStatusBadge.vue'

const route = useRoute()
const router = useRouter()
const client = useScoutClient()
const clustersStore = useClustersStore()
const { openCluster } = useOpenCluster()
const { portForwardAvailable } = useAppEdition()
const { view, reload: reloadKubeconfig } = useKubeconfigView()

const context = computed(() => (route.params.context as string | undefined) ?? '')
const kubeById = computed(() => contextsById(view.value))
const { cluster, kube, provider, probing, problem, warnings } = useClusterDiagnosis(() => context.value, () => kubeById.value)
const { cloudSignIn, cloudSignInHint, signInBusy, signInError } = useCloudSignInState(() => context.value, problem)
const healthy = computed(() => cluster.value?.status === 'CLUSTER_STATUS_HEALTHY')
const facts = useClusterPageFacts(() => context.value, () => healthy.value)
const title = computed(() => (cluster.value ? clusterLabel(cluster.value) : context.value))

/** The last check from a unary read; dropped when a newer read or context overtakes it. */
const lastCheck = ref<number | undefined>()
let lastCheckRequest = 0
async function readLastCheck(): Promise<void> {
  const id = ++lastCheckRequest
  try {
    const list = await client.listClusters()
    if (id === lastCheckRequest) lastCheck.value = list.find(c => c.context === context.value)?.lastCheck
  } catch {
    if (id === lastCheckRequest) lastCheck.value = undefined
  }
}
watch([context, () => cluster.value?.status], () => { void readLastCheck() }, { immediate: true })

function retry(): void {
  refreshCloudIdentity(context.value)
  void clustersStore.probeCluster(context.value)
}

function refresh(): void {
  void facts.refresh()
  void readLastCheck()
  void reloadKubeconfig()
}

function open(): void {
  if (cluster.value) void openCluster(cluster.value, ctx => router.push(buildClusterPath(ctx)))
}

const reports = computed(() => [
  { id: 'permissions', label: 'Permissions', icon: Shield },
  { id: 'helm-releases', label: 'Helm releases', icon: Package },
  { id: 'cluster-health', label: 'Cluster health', icon: Activity },
  ...(portForwardAvailable.value ? [{ id: 'port-forwards', label: 'Port forwards', icon: Cable }] : []),
])

// Not buildReportPath: it adds the namespace of the selected cluster, which
// means nothing in this one.
function openReport(id: string): void {
  void router.push(`/c/${encodeURIComponent(context.value)}/reports/${id}`)
}
</script>

<template>
  <div class="flex h-full flex-col" data-testid="cluster-page">
    <ReportPageHeader :title="title" :fallback-route="() => '/clusters'">
      <template #icon>
        <ClusterProviderIcon :provider="provider" size="sm" />
      </template>
      <template #actions>
        <ClusterStatusBadge v-if="cluster" :cluster="cluster" :probing="probing" :refused="problem?.refused" class="mr-2" />
        <ClusterCloudSignIn v-if="cloudSignIn" :key="context" :context="context" :probing="probing" />
        <Button v-if="problem" size="sm" variant="outline" :disabled="probing || signInBusy" data-testid="cluster-retry" @click="retry">
          <RefreshCw class="size-4" :class="{ 'animate-spin': probing }" />
          {{ problem.signIn && !cloudSignIn ? 'Sign in' : 'Retry' }}
        </Button>
        <Button v-if="cluster" size="sm" variant="outline" data-testid="cluster-open" @click="open">
          <ExternalLink class="size-4" />
          Open cluster
        </Button>
        <Button size="sm" variant="ghost" data-testid="cluster-refresh" @click="refresh">
          <RefreshCw class="size-4" />
          Refresh
        </Button>
      </template>
    </ReportPageHeader>

    <div class="flex-1 overflow-auto">
      <div class="mx-auto max-w-4xl space-y-6 px-6 py-6">
        <p v-if="!cluster && !clustersStore.isLive" class="text-sm text-muted-foreground">Loading…</p>
        <div v-else-if="!cluster" class="space-y-2" data-testid="cluster-page-absent">
          <p class="text-sm font-medium">{{ context }} is not in your kubeconfig</p>
          <p class="text-sm text-muted-foreground">It was removed from the files, or the files VorPilot reads have changed.</p>
          <Button size="sm" variant="outline" @click="router.push('/kubeconfig')">Open the Kubeconfig page</Button>
        </div>

        <template v-else>
          <section v-if="problem" class="space-y-3" data-testid="cluster-page-problem">
            <div class="space-y-1">
              <h2 class="text-base font-semibold">{{ problem.title }}</h2>
              <p
                class="text-sm"
                :class="problem.refused ? 'font-medium text-status-error' : 'text-muted-foreground'"
                data-testid="cluster-page-cause"
              >
                {{ problem.cause }}
              </p>
              <p v-if="problem.signIn && !cloudSignIn && !probing" class="text-xs text-muted-foreground">Sign in may open a browser.</p>
              <p v-else-if="cloudSignIn" class="text-xs text-muted-foreground" data-testid="cluster-cloud-sign-in-hint">{{ cloudSignInHint }}</p>
              <p v-if="cloudSignIn && signInError" class="text-sm text-status-error" data-testid="cluster-cloud-sign-in-error">{{ signInError }}</p>
            </div>
            <ClusterProblemBlock :problem="problem" :raw-error="cluster.errorMessage" />
          </section>

          <ClusterIdentityBlock
            :context="context" :cluster="cluster" :kube="kube" :provider="provider" :warnings="warnings"
            :last-check="lastCheck" :status-since="cluster.lastCheck"
          />

          <ClusterLiveFacts v-if="healthy" :facts="facts" :version="cluster.version" />

          <section class="space-y-2" data-testid="cluster-page-reports">
            <h2 class="text-sm font-semibold">Reports</h2>
            <div class="flex flex-wrap gap-2">
              <Button v-for="report in reports" :key="report.id" size="sm" variant="outline" :data-testid="`cluster-report-${report.id}`" @click="openReport(report.id)">
                <component :is="report.icon" class="size-4" />
                {{ report.label }}
              </Button>
            </div>
            <p class="text-xs text-muted-foreground">A report opens the cluster.</p>
          </section>
        </template>
      </div>
    </div>
  </div>
</template>
