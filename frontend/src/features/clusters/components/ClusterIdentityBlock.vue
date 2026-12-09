<script setup lang="ts">
/**
 * ClusterIdentityBlock — what is known of a cluster without asking it: the
 * context, provider, API server, proxy and TLS, the kubeconfig file, who
 * signs in and how (and whether the sign-in program is found), the context's
 * namespace, the last known Kubernetes version, the last check, and the
 * kubeconfig's warnings (an expiry ahead, a missing program, problems of the
 * context). Read from the catalog and the Desktop kubeconfig model.
 */
import { computed } from 'vue'
import { AlertTriangle } from 'lucide-vue-next'
import type { ClusterInfo } from '@/services/adapters/types'
import { formatRelativeTime } from '@/utils/formatRelativeTime'
import { authSummary, interactionLabel, tlsLabel } from '@/features/kubeconfig/kubeconfigLabels'
import type { ContextKubeconfig } from '../lib/kubeconfigContexts'
import type { ProviderInfo } from '../lib/clusterProvider'

const props = defineProps<{
  context: string
  cluster?: ClusterInfo
  kube?: ContextKubeconfig
  provider: ProviderInfo
  warnings: string[]
  /** Unix ms of the last check from a unary read; undefined while unknown. */
  lastCheck?: number
  /**
   * The streamed record's lastCheck: the time of its last change, shown as
   * "Status since" until the unary read answers.
   */
  statusSince?: number
  /** Fewer rows: the unavailable body shows only what helps to fix it. */
  compact?: boolean
}>()

const rows = computed(() => {
  const { cluster, kube } = props
  const user = kube?.user
  const exec = user?.exec
  const healthy = cluster?.status === 'CLUSTER_STATUS_HEALTHY'
  const list: { label: string; value: string; testid: string }[] = []
  const add = (label: string, value: string | undefined, testid: string) => { if (value) list.push({ label, value, testid }) }

  add('Context', props.context, 'context')
  add('Provider', props.provider.label, 'provider')
  add('API server', kube?.cluster?.server || cluster?.server, 'server')
  add('Proxy', kube?.cluster?.proxyUrl, 'proxy')
  if (kube?.cluster && !props.compact) {
    const until = kube.cluster.ca?.notAfter ? ` · valid until ${kube.cluster.ca.notAfter.slice(0, 10)}` : ''
    add('TLS', tlsLabel(kube.cluster.tls) + until, 'tls')
  }
  add('Kubeconfig file', kube?.context.file, 'file')
  if (user) {
    add('Signs in as', user.name, 'user')
    const parts = [authSummary(user)]
    if (exec) parts.push(interactionLabel(exec.interaction), exec.path ? `found at ${exec.path}` : 'not found on PATH')
    if (user.certificate?.notAfter) parts.push(`certificate valid until ${user.certificate.notAfter.slice(0, 10)}`)
    if (user.token?.expires) parts.push(`token valid until ${user.token.expires.slice(0, 10)}`)
    add('Sign-in', parts.join(' · '), 'sign-in')
  } else if (kube) {
    add('Sign-in', 'No user with credentials', 'sign-in')
  }
  if (!props.compact) add('Namespace', kube?.context.namespace || cluster?.namespace || 'default', 'namespace')
  if (cluster?.version) add('Kubernetes', healthy ? cluster.version : `${cluster.version} (last known)`, 'version')
  if (props.lastCheck) add('Last check', formatRelativeTime(new Date(props.lastCheck)), 'last-check')
  else if (props.statusSince) add('Status since', formatRelativeTime(new Date(props.statusSince)), 'status-since')
  return list
})

const problems = computed(() => (props.kube?.problems ?? []).filter(p => p.severity !== 'info').map(p => p.message))
</script>

<template>
  <section class="space-y-3" data-testid="cluster-identity">
    <dl class="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1.5 text-sm">
      <template v-for="row in rows" :key="row.label">
        <dt class="text-muted-foreground">{{ row.label }}</dt>
        <dd class="min-w-0 break-all" :data-testid="`cluster-identity-${row.testid}`">{{ row.value }}</dd>
      </template>
    </dl>
    <ul v-if="warnings.length || problems.length" class="space-y-1 text-xs" data-testid="cluster-warnings">
      <li v-for="warning in [...warnings, ...problems]" :key="warning" class="flex items-start gap-1.5 text-status-warning">
        <AlertTriangle class="mt-px size-3.5 shrink-0" />
        <span>{{ warning }}</span>
      </li>
    </ul>
  </section>
</template>
