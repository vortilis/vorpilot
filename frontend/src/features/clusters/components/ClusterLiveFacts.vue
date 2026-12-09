<script setup lang="ts">
/**
 * ClusterLiveFacts — what a HEALTHY cluster says about itself, read once by
 * useClusterPageFacts: nodes (Ready, architectures, systems, runtimes,
 * kubelet versions), where they run, the cluster's age and UID, add-ons and
 * metrics, namespaces and access. Each fact shows its own state: loading, no
 * access (no permission to read it), unavailable.
 */
import { computed } from 'vue'
import type { ClusterPageFacts } from '../useClusterPageFacts'
import type { FactState } from '../lib/factFetch'
import { SUPPORTED_KUBELET_SKEW, byFrequency, kubeletSkew } from '../lib/nodeFacts'

const props = defineProps<{
  facts: Pick<ClusterPageFacts, 'nodes' | 'kubeSystem' | 'apiGroups' | 'namespaces' | 'access'>
  version?: string
}>()

const nodes = computed(() => props.facts.nodes.value)
const kubeSystem = computed(() => props.facts.kubeSystem.value)
const apiGroups = computed(() => props.facts.apiGroups.value)
const namespaces = computed(() => props.facts.namespaces.value)
const access = computed(() => props.facts.access.value)

/** The words of a fact that is not ready, or '' when it is. */
function pending(fact: FactState<unknown> | undefined): string {
  switch (fact?.state) {
    case undefined: return '—'
    case 'loading': return 'Loading…'
    case 'no-access': return 'No access'
    case 'not-ready': return 'Cluster not ready'
    case 'unavailable': return 'Unavailable'
    default: return ''
  }
}

function list(map: Record<string, number>, max = 3): string {
  const keys = byFrequency(map)
  if (keys.length === 0) return '—'
  const shown = keys.slice(0, max).map(k => (keys.length > 1 ? `${k} (${map[k]})` : k)).join(', ')
  return keys.length > max ? `${shown}, +${keys.length - max} more` : shown
}

const skew = computed(() => (nodes.value?.state === 'ready' ? kubeletSkew(props.version, nodes.value.value) : undefined))

function age(created: string | undefined): string {
  if (!created) return '—'
  const days = Math.floor((Date.now() - Date.parse(created)) / 86_400_000)
  if (!Number.isFinite(days)) return '—'
  const since = `since ${created.slice(0, 10)}`
  if (days < 1) return `less than a day, ${since}`
  return days < 365 ? `${days} days, ${since}` : `${(days / 365).toFixed(1)} years, ${since}`
}
</script>

<template>
  <section class="grid gap-3 sm:grid-cols-2" data-testid="cluster-live-facts">
    <div class="rounded-md border p-3" data-testid="cluster-fact-nodes">
      <h3 class="mb-2 text-xs font-semibold uppercase tracking-wide text-muted-foreground">Nodes</h3>
      <p v-if="nodes?.state !== 'ready'" class="text-sm text-muted-foreground" :title="nodes?.state === 'unavailable' ? nodes.message : undefined">{{ pending(nodes) }}</p>
      <dl v-else class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-sm">
        <dt class="text-muted-foreground">Ready</dt>
        <dd>{{ nodes.value.ready }} of {{ nodes.value.total }}<span v-if="nodes.partial" class="text-muted-foreground"> (partial list)</span></dd>
        <dt class="text-muted-foreground">Architecture</dt>
        <dd>{{ list(nodes.value.architectures) }}</dd>
        <dt class="text-muted-foreground">System</dt>
        <dd>{{ list(nodes.value.operatingSystems, 2) }}</dd>
        <dt class="text-muted-foreground">Runtime</dt>
        <dd>{{ list(nodes.value.runtimes, 2) }}</dd>
        <dt class="text-muted-foreground">Kubelet</dt>
        <dd>
          {{ list(nodes.value.kubeletVersions) }}
          <span v-if="skew !== undefined && skew > SUPPORTED_KUBELET_SKEW" class="block text-xs text-status-warning" data-testid="cluster-fact-skew">
            {{ skew }} minor versions behind the API server: outside the supported skew
          </span>
        </dd>
      </dl>
    </div>

    <div class="rounded-md border p-3" data-testid="cluster-fact-location">
      <h3 class="mb-2 text-xs font-semibold uppercase tracking-wide text-muted-foreground">Where it runs</h3>
      <p v-if="nodes?.state !== 'ready'" class="text-sm text-muted-foreground">{{ pending(nodes) }}</p>
      <dl v-else class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-sm">
        <dt class="text-muted-foreground">Cloud</dt>
        <dd>{{ list(nodes.value.clouds) }}</dd>
        <dt class="text-muted-foreground">Region</dt>
        <dd>{{ list(nodes.value.regions) }}</dd>
        <dt class="text-muted-foreground">Zones</dt>
        <dd>{{ list(nodes.value.zones, 4) }}</dd>
      </dl>
      <dl class="mt-2 grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 border-t pt-2 text-sm">
        <dt class="text-muted-foreground">Age</dt>
        <dd>{{ kubeSystem?.state === 'ready' ? age(kubeSystem.value.createdAt) : pending(kubeSystem) }}</dd>
        <dt class="text-muted-foreground">Cluster UID</dt>
        <dd class="break-all font-mono text-xs">{{ kubeSystem?.state === 'ready' ? (kubeSystem.value.uid ?? '—') : pending(kubeSystem) }}</dd>
      </dl>
    </div>

    <div class="rounded-md border p-3" data-testid="cluster-fact-addons">
      <h3 class="mb-2 text-xs font-semibold uppercase tracking-wide text-muted-foreground">Add-ons</h3>
      <p v-if="apiGroups?.state !== 'ready'" class="text-sm text-muted-foreground">{{ pending(apiGroups) }}</p>
      <template v-else>
        <ul v-if="apiGroups.value.addons.length" class="mb-2 flex flex-wrap gap-1.5">
          <li v-for="addon in apiGroups.value.addons" :key="addon" class="rounded-md border px-1.5 py-0.5 text-xs">{{ addon }}</li>
        </ul>
        <p class="text-sm">Metrics API (metrics.k8s.io): {{ apiGroups.value.metricsServer ? 'served' : 'not served' }}</p>
        <p class="text-xs text-muted-foreground" :title="apiGroups.value.otherGroups.join('\n')">
          {{ apiGroups.value.groupCount }} API groups<template v-if="apiGroups.value.otherGroups.length">, {{ apiGroups.value.otherGroups.length }} of them from other add-ons</template>
        </p>
      </template>
    </div>

    <div class="rounded-md border p-3" data-testid="cluster-fact-access">
      <h3 class="mb-2 text-xs font-semibold uppercase tracking-wide text-muted-foreground">Your access</h3>
      <dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-sm">
        <dt class="text-muted-foreground">Permissions</dt>
        <dd>{{ access?.state === 'ready' ? (access.value.full ? 'Full access to the cluster' : 'Limited — see the Permissions report') : pending(access) }}</dd>
        <dt class="text-muted-foreground">Namespaces</dt>
        <dd>
          <template v-if="namespaces?.state === 'ready'">
            {{ namespaces.value.limited ? `${namespaces.value.count} you may work in` : `${namespaces.value.count}${namespaces.value.truncated ? '+' : ''} visible` }}
          </template>
          <template v-else>{{ pending(namespaces) }}</template>
        </dd>
      </dl>
    </div>
  </section>
</template>
