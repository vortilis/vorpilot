<script setup lang="ts">
/**
 * ClusterUnavailableBody — what a cluster-scoped view shows in place of its
 * content while its cluster does not serve and the view has nothing to show
 * (lib/unavailableBody.ts decides): what is wrong, Retry or Sign in (through
 * the cloud's CLI when it can sign the cluster in, ClusterCloudSignIn), How
 * to fix with commands to copy, and what the kubeconfig says of the cluster.
 * Back leaves for the previous page unless it was this cluster's (then for the
 * Clusters report); Cluster details opens the cluster page.
 *
 * Registers itself as shown (unavailableBodyPresence.ts) so the layout holds
 * back the sign-in banner and the dimming while it is on screen.
 */
import { computed, onActivated, onDeactivated, ref } from 'vue'
import { useRouter } from 'vue-router'
import { RefreshCw, ArrowLeft, Info } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { useClustersStore } from '@/stores/clustersStore'
import { useKubeconfigView } from '@/features/kubeconfig/useKubeconfigView'
import { contextsById } from './lib/kubeconfigContexts'
import { useClusterDiagnosis } from './useClusterDiagnosis'
import { useUnavailableBodyPresence } from './unavailableBodyPresence'
import { refreshCloudIdentity, useCloudSignInState } from './useCloudContextSignIn'
import ClusterCloudSignIn from './components/ClusterCloudSignIn.vue'
import ClusterProblemBlock from './components/ClusterProblemBlock.vue'
import ClusterIdentityBlock from './components/ClusterIdentityBlock.vue'
import ClusterProviderIcon from './components/ClusterProviderIcon.vue'
import ClusterStatusBadge from './components/ClusterStatusBadge.vue'

const props = defineProps<{ context: string }>()

useUnavailableBodyPresence()

const router = useRouter()
const clustersStore = useClustersStore()
// Off screen inside a cached view (KeepAlive): the model is not reloaded.
const onScreen = ref(true)
onActivated(() => { onScreen.value = true })
onDeactivated(() => { onScreen.value = false })
const { view } = useKubeconfigView(onScreen)
const kubeById = computed(() => contextsById(view.value))
const { cluster, kube, provider, probing, problem, warnings } = useClusterDiagnosis(() => props.context, () => kubeById.value)
const { cloudSignIn, cloudSignInHint, signInBusy, signInError } = useCloudSignInState(() => props.context, problem)

function retry(): void {
  refreshCloudIdentity(props.context)
  void clustersStore.probeCluster(props.context)
}

/**
 * Back to the previous page only when it was not this cluster's (another
 * view of it would show this body again); otherwise to the Clusters report.
 */
function back(): void {
  const previous = window.history.state?.back
  const match = typeof previous === 'string' ? /^\/c\/([^/?#]+)/.exec(previous) : null
  const previousCluster = match ? decodeURIComponent(match[1]) : undefined
  if (typeof previous === 'string' && previousCluster !== props.context) router.back()
  else void router.push('/clusters')
}

function details(): void {
  void router.push({ name: 'cluster-page', params: { context: props.context } })
}
</script>

<template>
  <div class="flex h-full justify-center overflow-auto" data-testid="cluster-unavailable-body">
    <div v-if="cluster && problem" class="w-full max-w-2xl space-y-6 px-6 py-10">
      <header class="flex items-start gap-3">
        <ClusterProviderIcon :provider="provider" />
        <div class="min-w-0 flex-1 space-y-1">
          <h1 class="break-all text-lg font-semibold" data-testid="cluster-problem-title">{{ problem.title }}</h1>
          <p
            class="text-sm"
            :class="problem.refused ? 'font-medium text-status-error' : 'text-muted-foreground'"
            data-testid="cluster-problem-cause"
          >
            {{ problem.cause }}
          </p>
          <ClusterStatusBadge :cluster="cluster" :probing="probing" :refused="problem.refused" />
        </div>
      </header>

      <div class="flex flex-wrap items-center gap-2">
        <ClusterCloudSignIn v-if="cloudSignIn" :key="context" :context="context" :probing="probing" />
        <Button
          size="sm"
          :variant="cloudSignIn ? 'outline' : 'default'"
          :disabled="probing || signInBusy"
          data-testid="cluster-retry"
          @click="retry"
        >
          <RefreshCw class="size-4" :class="{ 'animate-spin': probing }" />
          {{ problem.signIn && !cloudSignIn ? 'Sign in' : 'Retry' }}
        </Button>
        <Button variant="outline" size="sm" data-testid="cluster-back" @click="back">
          <ArrowLeft class="size-4" />
          Back
        </Button>
        <Button variant="ghost" size="sm" data-testid="cluster-details" @click="details">
          <Info class="size-4" />
          Cluster details
        </Button>
        <span v-if="problem.signIn && !cloudSignIn && !probing" class="text-xs text-muted-foreground">A browser may open to sign in.</span>
        <span v-else-if="cloudSignIn" class="text-xs text-muted-foreground" data-testid="cluster-cloud-sign-in-hint">{{ cloudSignInHint }}</span>
      </div>
      <p v-if="cloudSignIn && signInError" class="text-sm text-status-error" data-testid="cluster-cloud-sign-in-error">{{ signInError }}</p>

      <ClusterProblemBlock :problem="problem" :raw-error="cluster.errorMessage" />
      <ClusterIdentityBlock :context="context" :cluster="cluster" :kube="kube" :provider="provider" :warnings="warnings" compact />
    </div>
  </div>
</template>
