<!--
  KubeconfigDetails — the card of the row selected on the kubeconfig page: its
  file, its edit actions (KubeconfigActions), its problems, and what the model tells of it — a
  context's cluster, user, namespace and app state (with Open, through the
  shared cluster-opening rule); a cluster's server and TLS; a user's way of
  signing in, certificate, token claims, exec plugin, auth-provider and
  impersonation. No value shown here is a secret: the model holds none.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { AlertCircle, AlertTriangle, ExternalLink, Info, Loader2, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import type { backend } from '../../../wailsjs/go/models'
import { tlsLabel, type ContextState } from './kubeconfigLabels'
import KubeconfigUserDetails from './KubeconfigUserDetails.vue'
import KubeconfigActions from './KubeconfigActions.vue'
import type { KubeconfigEdit } from './useKubeconfigEdit'

const props = defineProps<{
  view: backend.KubeconfigView
  id: string
  state?: ContextState
  /** The context can be opened: the app's catalog lists it */
  canOpen: boolean
  /** Open's sign-in (the probe of a cluster needing one) is running */
  signingIn: boolean
  /** The page's edits (KubeconfigActions) */
  edit: KubeconfigEdit
}>()

const emit = defineEmits<{
  close: []
  open: [context: string]
  select: [id: string]
}>()

const context = computed(() => props.view.contexts.find(c => c.id === props.id))
const cluster = computed(() => props.view.clusters.find(c => c.id === props.id))
const user = computed(() => props.view.users.find(u => u.id === props.id))
const entity = computed(() => context.value ?? cluster.value ?? user.value)

/** A placeholder's kind and name: missing:<kind>:<name> */
const missing = computed(() => {
  const match = /^missing:(user|cluster):(.*)$/s.exec(props.id)
  return match ? { kind: match[1], name: match[2] } : null
})

const kindLabel = computed(() => {
  if (context.value) return 'Context'
  if (cluster.value) return 'Cluster'
  if (user.value) return 'User'
  return missing.value?.kind === 'user' ? 'User' : 'Cluster'
})

const file = computed(() => props.view.files.find(f => f.path === entity.value?.file))
const overriddenBy = computed(() => props.view.files.find(f => f.path === entity.value?.shadowedBy))
const problems = computed(() => props.view.problems.filter(p => p.entityId === props.id))

/** Contexts that use a placeholder's name. */
const usedBy = computed(() => {
  const m = missing.value
  if (!m) return []
  return props.view.contexts.filter(c => !c.shadowedBy && (m.kind === 'user' ? c.user : c.cluster) === m.name)
})

/** A date from RFC3339, as the messages write it. */
function day(value: string): string {
  return value.slice(0, 10)
}
</script>

<template>
  <aside class="flex w-80 shrink-0 flex-col border-l bg-background" data-testid="kubeconfig-details">
    <div class="flex items-center gap-2 border-b px-4 py-3">
      <div class="min-w-0 flex-1">
        <p class="text-xs text-muted-foreground">{{ kindLabel }}</p>
        <h2 class="truncate font-medium" :title="entity?.name ?? missing?.name">{{ entity?.name ?? missing?.name }}</h2>
      </div>
      <button type="button" class="text-muted-foreground hover:text-foreground" title="Close" @click="emit('close')">
        <X class="size-4" />
      </button>
    </div>

    <div class="flex-1 space-y-4 overflow-auto px-4 py-3 text-sm">
      <p v-if="missing" class="text-status-error">
        No file defines this {{ missing.kind }}.
        <template v-if="usedBy.length">Used by {{ usedBy.map(c => c.name).join(', ') }}.</template>
      </p>

      <div v-if="file" class="space-y-1">
        <p class="text-xs text-muted-foreground">File #{{ file.order }}</p>
        <p class="truncate font-mono text-xs" :title="file.path">{{ file.path }}</p>
        <p v-if="overriddenBy" class="text-xs text-status-warning">
          Overridden by the definition in {{ overriddenBy.label }}: the app does not use this one.
        </p>
      </div>

      <KubeconfigActions :view="view" :id="id" :edit="edit" />

      <ul v-if="problems.length" class="space-y-1.5" data-testid="kubeconfig-details-problems">
        <li v-for="(problem, i) in problems" :key="i" class="flex gap-1.5 text-xs">
          <AlertCircle v-if="problem.severity === 'error'" class="mt-0.5 size-3.5 shrink-0 text-status-error" />
          <AlertTriangle v-else-if="problem.severity === 'warning'" class="mt-0.5 size-3.5 shrink-0 text-status-warning" />
          <Info v-else class="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />
          <span>{{ problem.message }}</span>
        </li>
      </ul>

      <dl v-if="context" class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5">
        <dt class="text-muted-foreground">Cluster</dt>
        <dd class="truncate">
          <button v-if="context.clusterId" type="button" class="hover:underline" @click="emit('select', context.clusterId)">{{ context.cluster }}</button>
          <span v-else>{{ context.cluster || '—' }}</span>
        </dd>
        <dt class="text-muted-foreground">User</dt>
        <dd class="truncate">
          <button v-if="context.userId" type="button" class="hover:underline" @click="emit('select', context.userId)">{{ context.user }}</button>
          <span v-else>{{ context.user || '—' }}</span>
        </dd>
        <dt class="text-muted-foreground">Namespace</dt>
        <dd class="truncate">{{ context.namespace || 'default' }}</dd>
        <template v-if="!context.shadowedBy">
          <dt class="text-muted-foreground">In the app</dt>
          <dd>{{ state?.label ?? '—' }}</dd>
          <dt v-if="context.current" class="text-muted-foreground">kubectl</dt>
          <dd v-if="context.current">Current context</dd>
        </template>
      </dl>
      <Button
        v-if="context && !context.shadowedBy"
        size="sm"
        :disabled="!canOpen || signingIn"
        data-testid="kubeconfig-open-cluster"
        @click="emit('open', context.name)"
      >
        <Loader2 v-if="signingIn" class="mr-2 size-4 animate-spin" />
        <ExternalLink v-else class="mr-2 size-4" />
        {{ signingIn ? 'Signing in…' : 'Open' }}
      </Button>

      <dl v-if="cluster" class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5">
        <dt class="text-muted-foreground">Server</dt>
        <dd class="break-all font-mono text-xs">{{ cluster.server || '—' }}</dd>
        <dt class="text-muted-foreground">TLS</dt>
        <dd>{{ tlsLabel(cluster.tls) }}</dd>
        <template v-if="cluster.caFile">
          <dt class="text-muted-foreground">CA file</dt>
          <dd class="break-all font-mono text-xs">{{ cluster.caFile }}</dd>
        </template>
        <template v-if="cluster.ca">
          <dt class="text-muted-foreground">CA</dt>
          <dd>{{ cluster.ca.commonName || '—' }}<template v-if="cluster.ca.count > 1"> (+{{ cluster.ca.count - 1 }})</template></dd>
          <dt class="text-muted-foreground">CA expires</dt>
          <dd>{{ day(cluster.ca.notAfter) }}</dd>
        </template>
        <template v-if="cluster.tlsServerName">
          <dt class="text-muted-foreground">TLS name</dt>
          <dd class="truncate">{{ cluster.tlsServerName }}</dd>
        </template>
        <template v-if="cluster.proxyUrl">
          <dt class="text-muted-foreground">Proxy</dt>
          <dd class="break-all font-mono text-xs">{{ cluster.proxyUrl }}</dd>
        </template>
      </dl>

      <KubeconfigUserDetails v-if="user" :user="user" />
    </div>
  </aside>
</template>
