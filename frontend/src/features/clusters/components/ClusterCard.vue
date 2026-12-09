<script setup lang="ts">
/**
 * ClusterCard — one cluster in the Clusters report: provider, name and
 * state (also its frame's colour); version, API server and sign-in from the
 * catalog and the kubeconfig; the problem (an unrecognised error as it is)
 * or the kubeconfig's warnings; and node facts read in the
 * background (useClusterReportFacts) for a cluster whose sign-in never asks.
 * Registers its element for the report's visibility queue; a click opens the
 * cluster page.
 *
 * The card is min-w-0 and overflow-hidden: a grid item is as wide as its
 * content by default, and a long context name would push it past its column.
 * The name ends with an ellipsis and the state sits on its own line under it,
 * so neither is cut by the frame. A div with the button role, not a <button>:
 * WebKit (the Desktop's webview) does not shrink a button's flex content.
 */
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { AlertTriangle } from 'lucide-vue-next'
import type { ClusterInfo } from '@/services/adapters/types'
import { authSummary, serverHost } from '@/features/kubeconfig/kubeconfigLabels'
import type { ClusterProblem } from '../lib/clusterFixes'
import type { StateBucket } from '../lib/clusterGroups'
import type { ContextKubeconfig } from '../lib/kubeconfigContexts'
import type { ProviderInfo } from '../lib/clusterProvider'
import type { FactState } from '../lib/factFetch'
import { byFrequency, type NodeFacts } from '../lib/nodeFacts'
import ClusterProviderIcon from './ClusterProviderIcon.vue'
import ClusterStatusBadge from './ClusterStatusBadge.vue'

const props = defineProps<{
  cluster: ClusterInfo
  label: string
  kube?: ContextKubeconfig
  provider: ProviderInfo
  problem: ClusterProblem | null
  /** The state the frame's colour says (lib/clusterGroups.ts). */
  bucket: StateBucket
  warnings: string[]
  probing: boolean
  /** Background node facts; undefined when not read (yet). */
  nodes?: FactState<NodeFacts>
  /** The cluster's sign-in may ask: its facts are read on its page only. */
  asks: boolean
  observe: (element: Element, context: string) => () => void
}>()

const emit = defineEmits<{ open: [context: string] }>()

function open(): void {
  emit('open', props.cluster.context)
}

const root = ref<HTMLElement | null>(null)
let unobserve: (() => void) | null = null
onMounted(() => { if (root.value) unobserve = props.observe(root.value, props.cluster.context) })
onUnmounted(() => unobserve?.())

const healthy = computed(() => props.cluster.status === 'CLUSTER_STATUS_HEALTHY')

/**
 * The card's frame by state: connected green (amber when degraded), a failure
 * red; a sign-in waiting for the user stays calm, as in the switcher.
 */
const frame = computed(() => {
  if (props.cluster.status === 'CLUSTER_STATUS_DEGRADED') return 'border-status-warning/60'
  switch (props.bucket) {
    case 'connected': return 'border-status-success/50'
    case 'failing': return 'border-status-error/50'
    default: return ''
  }
})

/**
 * The problem in one or two lines. An error no pattern recognised is shown
 * as it is: on the card there is no full error below to point to.
 */
const reason = computed(() => {
  const problem = props.problem
  if (!problem || problem.kind === 'checking') return ''
  if (problem.classified?.id === 'unknown' && props.cluster.errorMessage) return props.cluster.errorMessage
  return problem.cause
})

const details = computed(() => [
  props.cluster.version,
  serverHost(props.kube?.cluster?.server || props.cluster.server),
  props.kube?.user ? authSummary(props.kube.user) : undefined,
].filter(Boolean).join(' · '))

const nodeLine = computed(() => {
  if (!healthy.value) return ''
  if (props.asks) return 'Open for details'
  const nodes = props.nodes
  if (!nodes || nodes.state === 'not-ready') return ''
  if (nodes.state === 'loading') return 'Reading nodes…'
  if (nodes.state === 'no-access') return 'No access to nodes'
  if (nodes.state === 'unavailable') return 'Nodes unavailable'
  const facts = nodes.value
  const where = [byFrequency(facts.regions)[0], byFrequency(facts.clouds)[0]].filter(Boolean).join(' · ')
  return `${facts.ready}/${facts.total} nodes ready${nodes.partial ? ' (partial)' : ''}${where ? ` · ${where}` : ''}`
})
</script>

<template>
  <div
    ref="root"
    role="button"
    tabindex="0"
    class="flex w-full min-w-0 cursor-pointer flex-col gap-2 overflow-hidden rounded-lg border bg-card p-3 text-left transition-colors hover:bg-accent/50 focus-visible:outline-2 focus-visible:outline-ring"
    :class="frame"
    :data-testid="`cluster-card-${cluster.context}`"
    @click="open"
    @keydown.enter.prevent="open"
    @keydown.space.prevent="open"
  >
    <div class="flex min-w-0 items-start gap-2">
      <ClusterProviderIcon :provider="provider" size="sm" />
      <div class="min-w-0 flex-1">
        <p class="truncate text-sm font-medium" :title="label" data-testid="cluster-card-name">{{ label }}</p>
        <ClusterStatusBadge :cluster="cluster" :probing="probing" class="whitespace-nowrap" />
      </div>
    </div>
    <p v-if="details" class="truncate text-xs text-muted-foreground" :title="details">{{ details }}</p>
    <p v-if="reason" class="line-clamp-2 break-words text-xs" :title="reason" data-testid="cluster-card-problem">{{ reason }}</p>
    <ul v-if="warnings.length" class="space-y-0.5 text-xs text-status-warning">
      <li v-for="warning in warnings.slice(0, 2)" :key="warning" class="flex min-w-0 items-start gap-1">
        <AlertTriangle class="mt-px size-3 shrink-0" />
        <span class="truncate">{{ warning }}</span>
      </li>
    </ul>
    <p v-if="nodeLine" class="text-xs text-muted-foreground" data-testid="cluster-card-nodes">{{ nodeLine }}</p>
  </div>
</template>
